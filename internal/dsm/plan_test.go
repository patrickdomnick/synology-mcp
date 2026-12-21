package dsm

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

func TestProjectGetAndUpdateJSONQuoting(t *testing.T) {
	m := newMockDSM(t)
	var updatedContent string
	m.handler = func(api, method string, form url.Values, _ *http.Request) (int, any) {
		if api == "SYNO.Docker.Project" && method == "get" {
			if form.Get("id") != `"52e22a96-a2e7-43a5-a057-c381ac0e8d94"` {
				t.Errorf("expected JSON-quoted id on get, got %q", form.Get("id"))
			}
			return 0, map[string]any{"id": "52e22a96-a2e7-43a5-a057-c381ac0e8d94", "content": "services: {}"}
		}
		if api == "SYNO.Docker.Project" && method == "update" {
			if form.Get("id") != `"52e22a96-a2e7-43a5-a057-c381ac0e8d94"` {
				t.Errorf("expected JSON-quoted id on update, got %q", form.Get("id"))
			}
			updatedContent = form.Get("content")
			return 0, map[string]any{"id": "52e22a96-a2e7-43a5-a057-c381ac0e8d94"}
		}
		return 103, nil
	}

	c := newWriteTestClient(t, m, true)
	getRes, err := c.Call(t.Context(), "SYNO.Docker.Project", 1, "get", map[string]any{
		"id": "52e22a96-a2e7-43a5-a057-c381ac0e8d94",
	})
	if err != nil {
		t.Fatalf("Project get failed: %v", err)
	}
	if getRes.Data.(map[string]any)["content"] != "services: {}" {
		t.Errorf("unexpected project get data: %+v", getRes.Data)
	}

	wp, err := c.PlanWrite(t.Context(), "SYNO.Docker.Project", 1, "update", map[string]any{
		"id":      "52e22a96-a2e7-43a5-a057-c381ac0e8d94",
		"content": "services:\n  app:\n    image: example.com/app:1.1.0\n",
	})
	if err != nil {
		t.Fatalf("PlanWrite update failed: %v", err)
	}
	if _, err := c.ApplyWrite(t.Context(), wp.PlanID); err != nil {
		t.Fatalf("ApplyWrite update failed: %v", err)
	}
	if !strings.Contains(updatedContent, "example.com/app:1.1.0") {
		t.Errorf("updated content not forwarded: %q", updatedContent)
	}
}

func TestFileStationUploadPlanValidationAndMultipart(t *testing.T) {
	var seenCookie, seenToken, seenFilename, seenContent string
	var fieldsBeforeFile bool

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		ct := r.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "multipart/form-data") {
			seenCookie = r.Header.Get("Cookie")
			seenToken = r.Header.Get("X-SYNO-TOKEN")
			mr, err := r.MultipartReader()
			if err != nil {
				t.Fatalf("MultipartReader: %v", err)
			}
			var order []string
			for {
				part, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("NextPart: %v", err)
				}
				order = append(order, part.FormName())
				b, _ := io.ReadAll(part)
				if part.FormName() == "file" {
					seenFilename = part.FileName()
					seenContent = string(b)
				}
			}
			fieldsBeforeFile = len(order) == 8 && order[len(order)-1] == "file"
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"blSkip": false}})
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		if r.PostForm.Get("api") == "SYNO.API.Auth" && r.PostForm.Get("method") == "login" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"sid": "upload-sid-secret", "synotoken": "upload-token-secret"},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": 103}})
	}))
	defer srv.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	u, _ := url.Parse(srv.URL)
	c, err := NewClient(&config.Config{
		Token:       config.Secret("mcp-token-secret-0123456789abcdef012345"),
		AllowWrites: true,
		UpstreamURL: u,
		UpstreamSecrets: map[string]config.Secret{
			"synology_username": "service-user",
			"synology_password": "service-password-xyz",
		},
		UpstreamCA: caPEM,
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	// Reject bad paths/filenames/sizes locally
	for name, p := range map[string]map[string]any{
		"relative path": {"path": "docker/app", "filename": ".env", "content": "A=1"},
		"dotdot path":   {"path": "/docker/../etc", "filename": ".env", "content": "A=1"},
		"slash file":    {"path": "/docker/app", "filename": "sub/.env", "content": "A=1"},
		"oversized":     {"path": "/docker/app", "filename": "big.txt", "content": strings.Repeat("a", maxUploadBytes+1)},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := c.PlanWrite(t.Context(), "SYNO.FileStation.Upload", 2, "upload", p); !errors.Is(err, ErrInvalidParam) {
				t.Errorf("%s: expected ErrInvalidParam, got %v", name, err)
			}
		})
	}

	// Sensitive .env target must redact content in WritePlan preview, yet upload exact bytes
	envBody := "VERSION=1.1.0\nALLOW_WRITES=true\n"
	wp, err := c.PlanWrite(t.Context(), "SYNO.FileStation.Upload", 2, "upload", map[string]any{
		"path":     "/docker/unifi-mcp",
		"filename": ".env",
		"content":  envBody,
	})
	if err != nil {
		t.Fatalf("PlanWrite upload failed: %v", err)
	}
	if wp.Params["content"] != redacted {
		t.Errorf("expected .env preview content redacted, got %v", wp.Params["content"])
	}

	if _, err := c.ApplyWrite(t.Context(), wp.PlanID); err != nil {
		t.Fatalf("ApplyWrite upload failed: %v", err)
	}
	if seenCookie != "id=upload-sid-secret" || seenToken != "upload-token-secret" {
		t.Errorf("missing Cookie/X-SYNO-TOKEN on upload: cookie=%q token=%q", seenCookie, seenToken)
	}
	if !fieldsBeforeFile || seenFilename != ".env" || seenContent != envBody {
		t.Errorf("unexpected multipart upload: fieldsBeforeFile=%v filename=%q content=%q", fieldsBeforeFile, seenFilename, seenContent)
	}
}

func TestActiveBackupPlanWrite(t *testing.T) {
	var seenTaskSetName string
	var seenTaskBackupIDs string

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		api := r.PostForm.Get("api")
		method := r.PostForm.Get("method")
		switch api + ":" + method {
		case "SYNO.API.Auth:login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"sid": "abb-sid", "synotoken": "abb-tok"},
			})
		case "SYNO.ActiveBackup.Task:backup":
			seenTaskBackupIDs = r.PostForm.Get("task_ids")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
		case "SYNO.ActiveBackup.Task:set":
			seenTaskSetName = r.PostForm.Get("task_name")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": 103}})
		}
	}))
	defer srv.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	u, _ := url.Parse(srv.URL)
	c, err := NewClient(&config.Config{
		Token:       config.Secret("mcp-token-secret-0123456789abcdef012345"),
		AllowWrites: true,
		UpstreamURL: u,
		UpstreamSecrets: map[string]config.Secret{
			"synology_username": "service-user",
			"synology_password": "service-password-xyz",
		},
		UpstreamCA: caPEM,
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.PlanWrite(t.Context(), "SYNO.ActiveBackup.Task", 1, "backup", map[string]any{}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam when task_ids missing, got %v", err)
	}

	wpBackup, err := c.PlanWrite(t.Context(), "SYNO.ActiveBackup.Task", 1, "backup", map[string]any{
		"task_ids": []any{1},
	})
	if err != nil {
		t.Fatalf("PlanWrite backup failed: %v", err)
	}
	if _, err := c.ApplyWrite(t.Context(), wpBackup.PlanID); err != nil {
		t.Fatalf("ApplyWrite backup failed: %v", err)
	}
	if seenTaskBackupIDs != "[1]" {
		t.Errorf("seen task_ids = %q, want [1]", seenTaskBackupIDs)
	}

	wpSet, err := c.PlanWrite(t.Context(), "SYNO.ActiveBackup.Task", 1, "set", map[string]any{
		"task_id":   2,
		"task_name": "Laptop Daily",
	})
	if err != nil {
		t.Fatalf("PlanWrite set failed: %v", err)
	}
	if _, err := c.ApplyWrite(t.Context(), wpSet.PlanID); err != nil {
		t.Fatalf("ApplyWrite set failed: %v", err)
	}
	if seenTaskSetName != `"Laptop Daily"` {
		t.Errorf("seen task_name = %q, want JSON-quoted %q", seenTaskSetName, `"Laptop Daily"`)
	}
}

func TestProjectEnvRedactedInGetAndApplyWrite(t *testing.T) {
	const projectID = "52e22a96-a2e7-43a5-a057-c381ac0e8d94"
	compose := "services:\n  agent:\n    image: example.com/agent:1.0.0\n    environment:\n      - GH_TOKEN=fake-gh-token-value\n"
	project := func() map[string]any {
		return map[string]any{
			"id":      projectID,
			"content": compose,
			"containers": []any{map[string]any{
				"Config": map[string]any{"Env": []any{"GH_TOKEN=fake-gh-token-value", "DISCORD_WEBHOOK_ALERTS=https://discord.example.com/api/webhooks/1/fake-hook"}},
			}},
		}
	}
	m := newMockDSM(t)
	var updatedContent string
	m.handler = func(api, method string, form url.Values, _ *http.Request) (int, any) {
		switch {
		case api == "SYNO.Docker.Project" && method == "get":
			return 0, project()
		case api == "SYNO.Docker.Project" && method == "update":
			updatedContent = form.Get("content")
			return 0, project()
		}
		return 103, nil
	}
	c := newWriteTestClient(t, m, true)

	assertNoSecrets := func(label string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		for _, leak := range []string{"fake-gh-token-value", "fake-hook"} {
			if strings.Contains(string(b), leak) {
				t.Errorf("%s leaks %q: %s", label, leak, b)
			}
		}
		if !strings.Contains(string(b), "GH_TOKEN=[redacted]") {
			t.Errorf("%s lost the variable name: %s", label, b)
		}
	}

	getRes, err := c.Call(t.Context(), "SYNO.Docker.Project", 1, "get", map[string]any{"id": projectID})
	if err != nil {
		t.Fatalf("Project get failed: %v", err)
	}
	assertNoSecrets("project get", getRes.Data)

	wp, err := c.PlanWrite(t.Context(), "SYNO.Docker.Project", 1, "update", map[string]any{"id": projectID, "content": compose})
	if err != nil {
		t.Fatalf("PlanWrite update failed: %v", err)
	}
	assertNoSecrets("plan_write display", wp)
	res, err := c.ApplyWrite(t.Context(), wp.PlanID)
	if err != nil {
		t.Fatalf("ApplyWrite update failed: %v", err)
	}
	assertNoSecrets("apply_write result", res)
	if updatedContent != compose {
		t.Errorf("real compose must reach DSM unchanged, got %q", updatedContent)
	}

	// Sending a redacted compose back would overwrite real values.
	redactedCompose := getRes.Data.(map[string]any)["content"].(string)
	if _, err := c.PlanWrite(t.Context(), "SYNO.Docker.Project", 1, "update", map[string]any{"id": projectID, "content": redactedCompose}); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("PlanWrite with redacted content: err = %v, want ErrInvalidParam", err)
	}
}
