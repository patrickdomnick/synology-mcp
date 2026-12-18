package dsm

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patrickdomnick/synology-mcp/internal/config"
)

func newWriteTestClient(t *testing.T, m *mockDSM, allowWrites bool) *Client {
	t.Helper()
	u, err := url.Parse(m.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Token:       config.Secret("mcp-token-secret-0123456789abcdef012345"),
		AllowWrites: allowWrites,
		UpstreamURL: u,
		UpstreamSecrets: map[string]config.Secret{
			"synology_username": "service-user",
			"synology_password": "service-password-xyz",
		},
		UpstreamCA: m.caPEM,
	}
	c, err := NewClient(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWritesDisabledByDefault(t *testing.T) {
	m := newMockDSM(t)
	c := newWriteTestClient(t, m, false)

	if c.WritesEnabled() {
		t.Fatal("expected WritesEnabled() == false")
	}
	if _, err := c.PlanWrite(t.Context(), "SYNO.Docker.Container", 1, "start", map[string]any{"name": "app"}); !errors.Is(err, ErrWritesDisabled) {
		t.Errorf("expected ErrWritesDisabled from PlanWrite, got %v", err)
	}
	if _, err := c.ApplyWrite(t.Context(), "any-id"); !errors.Is(err, ErrWritesDisabled) {
		t.Errorf("expected ErrWritesDisabled from ApplyWrite, got %v", err)
	}
	if m.loginCalls.Load() != 0 {
		t.Errorf("expected 0 login calls, got %d", m.loginCalls.Load())
	}
}

func TestCallRejectsWriteEvenWhenEnabled(t *testing.T) {
	m := newMockDSM(t)
	c := newWriteTestClient(t, m, true)

	if _, err := c.Call(t.Context(), "SYNO.Docker.Container", 1, "start", map[string]any{"name": "app"}); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("expected Call to refuse write endpoint with ErrNotAllowed, got %v", err)
	}
	if m.loginCalls.Load() != 0 {
		t.Errorf("expected 0 login calls, got %d", m.loginCalls.Load())
	}
}

func TestPlanWriteAndApplyWriteLifecycle(t *testing.T) {
	m := newMockDSM(t)
	var writeCalls atomic.Int32
	m.handler = func(api, method string, form url.Values, _ *http.Request) (int, any) {
		if api == "SYNO.Docker.Project" && method == "restart" {
			writeCalls.Add(1)
			if form.Get("id") != `"52e22a96-a2e7-43a5-a057-c381ac0e8d94"` {
				t.Errorf("expected JSON-quoted id param, got %q", form.Get("id"))
			}
			return 0, map[string]any{"status": "ok", "secret_token": "leak-me-not"}
		}
		return 103, nil
	}

	c := newWriteTestClient(t, m, true)

	// PlanWrite validates locally with 0 HTTP requests.
	wp, err := c.PlanWrite(t.Context(), "SYNO.Docker.Project", 0, "restart", map[string]any{
		"id": "52e22a96-a2e7-43a5-a057-c381ac0e8d94",
	})
	if err != nil {
		t.Fatalf("PlanWrite failed: %v", err)
	}
	if wp.PlanID == "" || wp.Version != 1 || wp.RiskNote == "" {
		t.Errorf("unexpected WritePlan: %+v", wp)
	}
	if m.loginCalls.Load() != 0 || writeCalls.Load() != 0 {
		t.Fatalf("PlanWrite must not contact DSM: logins=%d writes=%d", m.loginCalls.Load(), writeCalls.Load())
	}

	// ApplyWrite executes once and redacts response.
	res, err := c.ApplyWrite(t.Context(), wp.PlanID)
	if err != nil {
		t.Fatalf("ApplyWrite failed: %v", err)
	}
	if writeCalls.Load() != 1 || res.PlanID != wp.PlanID {
		t.Errorf("unexpected ApplyResult: calls=%d res=%+v", writeCalls.Load(), res)
	}
	dataMap := res.Data.(map[string]any)
	if dataMap["secret_token"] != redacted {
		t.Errorf("expected secret_token redacted, got %v", dataMap["secret_token"])
	}

	// Reusing the same plan_id must fail cleanly with ErrPlanNotFound and 0 extra writes.
	if _, err := c.ApplyWrite(t.Context(), wp.PlanID); !errors.Is(err, ErrPlanNotFound) {
		t.Errorf("expected ErrPlanNotFound on reuse, got %v", err)
	}
	if writeCalls.Load() != 1 {
		t.Errorf("expected writeCalls to stay 1, got %d", writeCalls.Load())
	}
}

func TestPlanWriteExpirationAndValidation(t *testing.T) {
	m := newMockDSM(t)
	c := newWriteTestClient(t, m, true)

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	c.plans.now = func() time.Time { return now }

	// Read-only endpoint cannot be planned as a write.
	if _, err := c.PlanWrite(t.Context(), "SYNO.Core.System", 3, "info", nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("expected ErrNotAllowed for read endpoint, got %v", err)
	}

	// Missing required param rejected locally.
	if _, err := c.PlanWrite(t.Context(), "SYNO.Docker.Container", 1, "start", nil); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("expected ErrInvalidParam for missing name, got %v", err)
	}

	// Plan expires after TTL.
	wp, err := c.PlanWrite(t.Context(), "SYNO.Core.Hardware.BeepControl", 1, "stop", nil)
	if err != nil {
		t.Fatalf("PlanWrite failed: %v", err)
	}
	now = now.Add(planTTL + time.Second)
	if _, err := c.ApplyWrite(t.Context(), wp.PlanID); !errors.Is(err, ErrPlanExpired) {
		t.Errorf("expected ErrPlanExpired, got %v", err)
	}
	if !strings.Contains(ErrPlanExpired.Error(), "expired") {
		t.Errorf("unexpected error text: %v", ErrPlanExpired)
	}
}
