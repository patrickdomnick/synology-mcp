package dsm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrickdomnick/synology-mcp/internal/config"
)

const testWebhookURL = "https://example.com:8443/hook/made-up-value"

func webhookParams() map[string]any {
	return map[string]any{
		"provider":    "Alerts",
		"template_id": float64(2),
		"url":         "secret:webhook_discord",
		"req_param":   `{"content": "@@TEXT@@"}`,
	}
}

func newWebhookClient(t *testing.T, m *mockDSM) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mcp_token"), []byte(strings.Repeat("t", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(func(k string) string {
		if k == "SECRETS_DIR" {
			return dir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	c := newWriteTestClient(t, m, true)
	c.webhookURL = cfg.WebhookURL
	return c, dir
}

func assertNoLeak(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprintf("%s %+v", b, v); strings.Contains(s, "made-up") || strings.Contains(s, "example.com") {
		t.Errorf("value leaked: %s", s)
	}
}

func TestWebhookCatalog(t *testing.T) {
	for _, api := range []string{webhookAPI, ruleTemplateAPI} {
		if ep, ok := LookupRead(api, "list"); !ok || !ep.NeedsAdmin {
			t.Errorf("%s list is not a read endpoint", api)
		}
	}
	for _, method := range []string{"create", "set", "delete", "send_test"} {
		ep, ok := LookupWrite(webhookAPI, method)
		if !ok || ep.RiskNote == "" || ep.MinVersion != 2 {
			t.Errorf("webhook %s is not a proper write endpoint: %+v", method, ep)
		}
		if ep.Destructive != (method == "delete") {
			t.Errorf("webhook %s: Destructive = %v", method, ep.Destructive)
		}
		if ep.WebhookConfig != (method == "create" || method == "set") {
			t.Errorf("webhook %s: WebhookConfig = %v", method, ep.WebhookConfig)
		}
	}
}

func TestWebhookCreate(t *testing.T) {
	m := newMockDSM(t)
	var sent url.Values
	m.handler = func(api, method string, form url.Values, _ *http.Request) (int, any) {
		if api != webhookAPI || method != "create" {
			return 103, nil
		}
		sent = form
		return 0, map[string]any{"profile_id": 7, "url": testWebhookURL, "note": testWebhookURL}
	}
	c, dir := newWebhookClient(t, m)

	plan := func() WritePlan {
		t.Helper()
		wp, err := c.PlanWrite(t.Context(), webhookAPI, 0, "create", webhookParams())
		if err != nil {
			t.Fatal(err)
		}
		return wp
	}

	// Without the file the plan works, but applying it sends nothing.
	wp := plan()
	if wp.Params["url"] != "secret:webhook_discord" || wp.Params["req_param"] != `{"content":"@@TEXT@@"}` {
		t.Errorf("unexpected preview: %+v", wp.Params)
	}
	if _, err := c.ApplyWrite(t.Context(), wp.PlanID); err == nil || !strings.Contains(err.Error(), "webhook_discord is not configured") {
		t.Errorf("unexpected error for a missing secret: %v", err)
	}
	if sent != nil {
		t.Fatal("a request was sent without the secret")
	}

	if err := os.WriteFile(filepath.Join(dir, "webhook_discord"), []byte(testWebhookURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wp = plan()
	assertNoLeak(t, wp)
	res, err := c.ApplyWrite(t.Context(), wp.PlanID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoLeak(t, res)

	for k, want := range map[string]string{
		"version": "2", "type": `"custom"`, "provider": `"Alerts"`, "template_id": "2", "prefix": `""`,
		"url": `"` + testWebhookURL + `"`, "port": "8443", "needssl": "true",
		"req_method": `"post"`, "req_header": `"Content-Type:application/json\r"`,
		"req_param": `"{\"content\": \"@@TEXT@@\"}"`, "sepchar": `" "`, "interval": "0", "use_default_lang": "false",
	} {
		if got := sent.Get(k); got != want {
			t.Errorf("sent %s = %s, want %s", k, got, want)
		}
	}
}

func TestWebhookRejects(t *testing.T) {
	c, _ := newWebhookClient(t, newMockDSM(t))
	for name, change := range map[string]map[string]any{
		"literal url":      {"url": testWebhookURL},
		"other secret":     {"url": "secret:synology_password"},
		"token":            {"url": "secret:mcp_token"},
		"path":             {"url": "secret:webhook_a/../mcp_token"},
		"no url":           {"url": nil},
		"unknown param":    {"made-up": testWebhookURL},
		"port":             {"port": 80},
		"url as name":      {"provider": testWebhookURL},
		"url as prefix":    {"prefix": testWebhookURL},
		"no variable":      {"req_param": `{"content":"made-up"}`},
		"broken json":      {"req_param": `{"content": @@TEXT@@}`},
		"no body":          {"req_param": nil},
		"broken header":    {"req_header": "made-up"},
		"no content type":  {"req_header": "X-Key:made-up"},
		"redaction marker": {"req_param": `{"content":"@@TEXT@@","x":"[redacted]"}`},
	} {
		t.Run(name, func(t *testing.T) {
			params := webhookParams()
			for k, v := range change {
				params[k] = v
			}
			_, err := c.PlanWrite(t.Context(), webhookAPI, 0, "create", params)
			if !errors.Is(err, ErrInvalidParam) {
				t.Fatalf("PlanWrite error = %v, want ErrInvalidParam", err)
			}
			assertNoLeak(t, err.Error())
		})
	}

	// References work nowhere else: other endpoints send the text as it is.
	wp, err := c.PlanWrite(t.Context(), "SYNO.Docker.Container", 0, "start", map[string]any{"name": "secret:webhook_discord"})
	if err != nil {
		t.Fatal(err)
	}
	if ref := c.plans.plans[wp.PlanID].webhookRef; ref != "" {
		t.Errorf("reference accepted outside the webhook url: %q", ref)
	}
}

func TestWebhookPreviewHidesHeaderAndBodyValues(t *testing.T) {
	c, _ := newWebhookClient(t, newMockDSM(t))
	params := webhookParams()
	params["req_header"] = "Content-Type: application/json\nX-Key: made-up"
	params["req_param"] = map[string]any{"content": "@@TEXT@@", "key": "made-up"}
	wp, err := c.PlanWrite(t.Context(), webhookAPI, 0, "create", params)
	if err != nil {
		t.Fatal(err)
	}
	assertNoLeak(t, wp)
	if got := wp.Params["req_header"]; got != "Content-Type:application/json\rX-Key:"+redacted {
		t.Errorf("unexpected header preview %q", got)
	}
	if got := c.plans.plans[wp.PlanID].form.Get("req_header"); got != `"Content-Type:application/json\rX-Key:made-up\r"` {
		t.Errorf("unexpected header %s", got)
	}
}

func TestWebhookListIsRedacted(t *testing.T) {
	m := newMockDSM(t)
	m.handler = func(api, method string, _ url.Values, _ *http.Request) (int, any) {
		return 0, map[string]any{"list": []any{map[string]any{
			"profile_id": 7, "template_id": 2, "template_name": "Warning", "target_name": "Alerts", "target_type": "webhook",
			"target_config": map[string]any{
				"type": "custom", "provider": "Alerts", "port": 443, "needssl": true,
				"url": testWebhookURL, "template": testWebhookURL, "prefix": "see " + testWebhookURL,
				"req_header": "Content-Type:application/json\rAuthorization:Bearer made-up\r",
				"req_param":  `{"content":"@@TEXT@@","user":"made-up"}`,
				"user_id":    "made-up", "client_secret": "made-up", "unknown_field": "made-up",
			},
		}}}
	}
	c, _ := newWebhookClient(t, m)
	for _, api := range []string{webhookAPI, ruleTemplateAPI} {
		res, err := c.Call(t.Context(), api, 0, "list", nil)
		if err != nil {
			t.Fatal(err)
		}
		assertNoLeak(t, res)
		item := res.Data.(map[string]any)["list"].([]any)[0].(map[string]any)
		conf := item["target_config"].(map[string]any)
		if item["template_name"] != "Warning" || conf["provider"] != "Alerts" || conf["url"] != redacted {
			t.Errorf("unexpected redaction: %+v", item)
		}
	}
}
