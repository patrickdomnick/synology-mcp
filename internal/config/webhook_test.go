package config

import (
	"strings"
	"testing"
)

func TestWebhookURL(t *testing.T) {
	const good = "https://example.com/hook/made-up"
	dir := secretsDir(t, map[string]string{
		tokenFile:           testToken,
		"synology_password": "made-up",
		"webhook_good":      "\ufeff" + good + "\r\n",
		"webhook_http":      "http://example.com/hook/made-up",
		"webhook_text":      "made-up",
		"webhook_two":       good + "\n" + good,
		"webhook_userinfo":  "https://user:made-up@example.com/",
		"webhook_empty":     "\n",
	})
	cfg, err := Load(env(map[string]string{"SECRETS_DIR": dir}))
	if err != nil {
		t.Fatal(err)
	}

	got, err := cfg.WebhookURL("secret:webhook_good")
	if err != nil || got.Reveal() != good {
		t.Fatalf("WebhookURL failed: %v", err)
	}

	for _, ref := range []string{
		"", "webhook_good", good, "secret:", "secret:webhook_",
		"secret:mcp_token", "secret:synology_password", "secret:synology_username", "secret:upstream_ca.pem",
		"secret:../webhook_good", "secret:webhook_a/../mcp_token", `secret:webhook_a\..\mcp_token`,
		"secret:/run/secrets/webhook_good", "secret:WEBHOOK_GOOD", "secret:webhook_good\n", "env:webhook_good",
		"secret:webhook_http", "secret:webhook_text", "secret:webhook_two", "secret:webhook_userinfo",
		"secret:webhook_empty", "secret:webhook_missing",
	} {
		got, err := cfg.WebhookURL(ref)
		if err == nil || got != "" {
			t.Errorf("WebhookURL(%q) succeeded, want an error", ref)
			continue
		}
		if strings.Contains(err.Error(), "made-up") || strings.Contains(err.Error(), testToken) {
			t.Errorf("WebhookURL(%q) error leaks a value: %v", ref, err)
		}
	}
}
