package dsm

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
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

type mockDSM struct {
	server       *httptest.Server
	caPEM        []byte
	loginCalls   atomic.Int32
	logoutCalls  atomic.Int32
	infoCalls    atomic.Int32
	handler      func(api, method string, form url.Values, r *http.Request) (int, any)
	loginHandler func(form url.Values) (int, any)
}

func newMockDSM(t *testing.T) *mockDSM {
	t.Helper()
	m := &mockDSM{}
	m.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("unexpected query string on request to %s: %s", r.URL.Path, r.URL.RawQuery)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		api := r.PostForm.Get("api")
		method := r.PostForm.Get("method")
		w.Header().Set("Content-Type", "application/json")

		if api == "SYNO.API.Info" && method == "query" {
			m.infoCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"SYNO.Core.System": map[string]any{
						"path":          "entry.cgi",
						"minVersion":    1,
						"maxVersion":    3,
						"requestFormat": "JSON",
					},
					"SYNO.Core.Network.Ethernet": map[string]any{
						"path":          "entry.cgi",
						"minVersion":    1,
						"maxVersion":    2,
						"requestFormat": "JSON",
					},
				},
			})
			return
		}

		if api == "SYNO.API.Auth" && method == "login" {
			m.loginCalls.Add(1)
			if r.PostForm.Get("passwd") == "" || r.PostForm.Get("account") == "" {
				t.Error("expected account and passwd in POST body")
			}
			if m.loginHandler != nil {
				code, data := m.loginHandler(r.PostForm)
				writeDSMJSON(w, code, data)
				return
			}
			writeDSMJSON(w, 0, map[string]any{
				"sid":       "mock-sid-secret-1234",
				"synotoken": "mock-token-secret-5678",
			})
			return
		}

		if api == "SYNO.API.Auth" && method == "logout" {
			m.logoutCalls.Add(1)
			writeDSMJSON(w, 0, map[string]any{})
			return
		}

		if m.handler != nil {
			code, data := m.handler(api, method, r.PostForm, r)
			writeDSMJSON(w, code, data)
			return
		}
		writeDSMJSON(w, 102, nil)
	}))
	t.Cleanup(m.server.Close)

	cert := m.server.Certificate()
	m.caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	return m
}

func writeDSMJSON(w http.ResponseWriter, errCode int, data any) {
	if errCode != 0 {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"error":   map[string]any{"code": errCode},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": true,
		"data":    data,
	})
}

func newTestClient(t *testing.T, m *mockDSM, caPEM []byte) *Client {
	t.Helper()
	u, err := url.Parse(m.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Token:       config.Secret("mcp-token-secret-0123456789abcdef012345"),
		UpstreamURL: u,
		UpstreamSecrets: map[string]config.Secret{
			"synology_username": "service-user",
			"synology_password": "service-password-xyz",
		},
		UpstreamCA: caPEM,
	}
	c, err := NewClient(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTLSRequiresTrustedCA(t *testing.T) {
	m := newMockDSM(t)
	// Without UpstreamCA, the self-signed httptest cert must fail verification.
	c := newTestClient(t, m, nil)
	if _, err := c.Discover(t.Context()); err == nil {
		t.Fatal("expected TLS verification error without UpstreamCA")
	}

	// With UpstreamCA, Discover succeeds.
	cTrusted := newTestClient(t, m, m.caPEM)
	disc, err := cTrusted.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover with UpstreamCA failed: %v", err)
	}
	if _, ok := disc["SYNO.Core.System"]; !ok {
		t.Fatalf("expected SYNO.Core.System in discovery: %+v", disc)
	}
	// Cached on second call.
	if _, err := cTrusted.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.infoCalls.Load() != 1 {
		t.Errorf("expected 1 info call due to cache, got %d", m.infoCalls.Load())
	}
}

func TestAllowlistAndReservedParamsEnforcedLocally(t *testing.T) {
	m := newMockDSM(t)
	c := newTestClient(t, m, m.caPEM)

	if _, err := c.Call(t.Context(), "SYNO.Core.System", 1, "reboot", nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("expected ErrNotAllowed, got %v", err)
	}
	if _, err := c.Call(t.Context(), "SYNO.Unknown.API", 1, "get", nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("expected ErrNotAllowed, got %v", err)
	}
	if _, err := c.Call(t.Context(), "SYNO.Core.System", 3, "info", map[string]any{"_sid": "evil"}); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("expected ErrInvalidParam for _sid, got %v", err)
	}
	if _, err := c.Call(t.Context(), "SYNO.Core.System", 99, "info", nil); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("expected ErrInvalidParam for bad version, got %v", err)
	}
	if m.loginCalls.Load() != 0 {
		t.Errorf("expected 0 HTTP login calls for locally rejected calls, got %d", m.loginCalls.Load())
	}
}

func TestSessionReuseExpiryRetryAndRedaction(t *testing.T) {
	m := newMockDSM(t)
	var expiredOnce atomic.Bool
	m.handler = func(api, method string, form url.Values, r *http.Request) (int, any) {
		if r.Header.Get("X-SYNO-TOKEN") != "mock-token-secret-5678" {
			t.Errorf("missing X-SYNO-TOKEN header: %q", r.Header.Get("X-SYNO-TOKEN"))
		}
		if form.Get("_sid") != "mock-sid-secret-1234" {
			t.Errorf("missing _sid in POST form")
		}
		if api == "SYNO.Core.Network.Ethernet" && method == "list" {
			// Array response + embedded sensitive field and active SID leak attempt.
			return 0, []any{
				map[string]any{
					"id":           "eth0",
					"passwd":       "should-redact",
					"leaked_field": "prefix-mock-sid-secret-1234-suffix",
				},
			}
		}
		if api == "SYNO.Core.System" && method == "info" {
			if expiredOnce.CompareAndSwap(false, true) {
				return 119, nil
			}
			return 0, map[string]any{"model": "DS920+", "sys_temp": 40}
		}
		return 103, nil
	}

	c := newTestClient(t, m, m.caPEM)
	// First call hits 119 once, retries once and succeeds.
	res, err := c.Call(t.Context(), "SYNO.Core.System", 3, "info", nil)
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if res.Data.(map[string]any)["model"] != "DS920+" {
		t.Errorf("unexpected data: %+v", res.Data)
	}
	if m.loginCalls.Load() != 2 {
		t.Errorf("expected 2 login calls (initial + 119 refresh), got %d", m.loginCalls.Load())
	}

	// Second call reuses session (no new login) and decodes + redacts array data.
	ethRes, err := c.Call(t.Context(), "SYNO.Core.Network.Ethernet", 2, "list", nil)
	if err != nil {
		t.Fatalf("Ethernet Call failed: %v", err)
	}
	if m.loginCalls.Load() != 2 {
		t.Errorf("expected session reuse (still 2 logins), got %d", m.loginCalls.Load())
	}
	arr := ethRes.Data.([]any)
	item := arr[0].(map[string]any)
	if item["passwd"] != redacted || strings.Contains(item["leaked_field"].(string), "mock-sid-secret-1234") {
		t.Errorf("expected redaction on array item, got %+v", item)
	}

	// Close signs out.
	if err := c.Close(t.Context()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if m.logoutCalls.Load() != 1 {
		t.Errorf("expected 1 logout call, got %d", m.logoutCalls.Load())
	}
}

func TestAuthFailureLatchesToAvoidAutoBlock(t *testing.T) {
	m := newMockDSM(t)
	m.loginHandler = func(url.Values) (int, any) {
		return 400, nil
	}
	c := newTestClient(t, m, m.caPEM)

	for i := 0; i < 3; i++ {
		_, err := c.Call(t.Context(), "SYNO.Core.System", 3, "info", nil)
		if !errors.Is(err, ErrAuthFailed) {
			t.Fatalf("call %d: expected ErrAuthFailed, got %v", i, err)
		}
	}
	if m.loginCalls.Load() != 1 {
		t.Errorf("expected login attempts to halt after 1st auth error, got %d", m.loginCalls.Load())
	}
}

func TestEnsureSessionTransportErrorDoesNotDeadlock(t *testing.T) {
	var loginCount atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		api := r.PostForm.Get("api")
		method := r.PostForm.Get("method")
		switch api + ":" + method {
		case "SYNO.API.Auth:login":
			if loginCount.Add(1) == 1 {
				// Hijack and drop connection to force a transport error inside ensureSession.
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			writeDSMJSON(w, 0, map[string]any{
				"sid":       "recovered-sid",
				"synotoken": "recovered-tok",
			})
		case "SYNO.DSM.Info:getinfo":
			writeDSMJSON(w, 0, map[string]any{"model": "DS920+"})
		default:
			writeDSMJSON(w, 103, nil)
		}
	}))
	defer srv.Close()

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	u, _ := url.Parse(srv.URL)
	c, err := NewClient(&config.Config{
		Token:       config.Secret("mcp-token-secret-0123456789abcdef012345"),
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

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := c.Call(ctx, "SYNO.DSM.Info", 2, "getinfo", nil); err == nil {
		t.Fatal("expected error from aborted initial login")
	} else if strings.Contains(err.Error(), "service-password-xyz") {
		t.Fatalf("password leaked in error: %v", err)
	}

	res, err := c.Call(t.Context(), "SYNO.DSM.Info", 2, "getinfo", nil)
	if err != nil {
		t.Fatalf("expected second Call to recover without deadlocking, got: %v", err)
	}
	if res.Data.(map[string]any)["model"] != "DS920+" {
		t.Errorf("unexpected data: %+v", res.Data)
	}
}
