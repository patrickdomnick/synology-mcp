package dsm

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestRedactValue(t *testing.T) {
	input := map[string]any{
		"hostname":      "nas-01.example.com",
		"passwd":        "super-secret-value",
		"snmp_auth_key": "auth-123",
		"sid":           "sid-secret-value",
		"nested": map[string]any{
			"api_token": "tok-xyz",
			"note":      "contains my-live-password inside text",
			"items": []any{
				map[string]any{"private_key": "pem-data", "name": "ok"},
				"prefix-my-live-sid-suffix",
			},
		},
	}

	got := RedactValue(input, []string{"my-live-password", "my-live-sid", "x"}).(map[string]any)
	if got["hostname"] != "nas-01.example.com" {
		t.Errorf("hostname changed: %v", got["hostname"])
	}
	for _, k := range []string{"passwd", "snmp_auth_key", "sid"} {
		if got[k] != redacted {
			t.Errorf("%s = %v, want %s", k, got[k], redacted)
		}
	}
	nested := got["nested"].(map[string]any)
	if nested["api_token"] != redacted {
		t.Errorf("api_token = %v, want %s", nested["api_token"], redacted)
	}
	if strings.Contains(nested["note"].(string), "my-live-password") {
		t.Errorf("secret leaked in note: %v", nested["note"])
	}
	items := nested["items"].([]any)
	if items[0].(map[string]any)["private_key"] != redacted {
		t.Errorf("nested private_key not redacted: %v", items[0])
	}
	if strings.Contains(items[1].(string), "my-live-sid") {
		t.Errorf("secret leaked in slice element: %v", items[1])
	}
}

func TestRedactErrorStripsURLAndSecrets(t *testing.T) {
	rawErr := &url.Error{
		Op:  "Post",
		URL: "https://192.0.2.55:5001/webapi/entry.cgi?_sid=secret-sid-123",
		Err: errors.New("dial tcp 192.0.2.55:5001: connection refused with secret-sid-123"),
	}
	got := RedactError(rawErr, "secret-sid-123")
	if got == nil {
		t.Fatal("expected non-nil error")
	}
	msg := got.Error()
	if strings.Contains(msg, "entry.cgi") || strings.Contains(msg, "secret-sid-123") {
		t.Errorf("error leaked URL or secret: %s", msg)
	}
}

func TestRedactContainerEnvKeepsNamesOnly(t *testing.T) {
	input := map[string]any{
		"containers": []any{map[string]any{
			"Name": "agent",
			"Config": map[string]any{
				"Image": "example.com/agent:1.0.0",
				"Env":   []any{"GH_TOKEN=fake-gh-token-value", "TZ=Europe/Amsterdam", "NO_VALUE"},
			},
		}},
		"environment": map[string]any{"DISCORD_BOT_TOKEN": "fake-bot-token", "LOG_LEVEL": "debug"},
		"env_vars":    []any{map[string]any{"key": "API_URL", "value": "https://api.example.com"}},
	}
	got := RedactValue(input, nil).(map[string]any)

	cfg := got["containers"].([]any)[0].(map[string]any)["Config"].(map[string]any)
	if cfg["Image"] != "example.com/agent:1.0.0" {
		t.Errorf("image changed: %v", cfg["Image"])
	}
	env := cfg["Env"].([]any)
	want := []any{"GH_TOKEN=[redacted]", "TZ=[redacted]", "[redacted]"}
	for i := range want {
		if env[i] != want[i] {
			t.Errorf("Env[%d] = %v, want %v", i, env[i], want[i])
		}
	}
	envMap := got["environment"].(map[string]any)
	if envMap["DISCORD_BOT_TOKEN"] != redacted || envMap["LOG_LEVEL"] != redacted {
		t.Errorf("environment map not redacted: %v", envMap)
	}
	entry := got["env_vars"].([]any)[0].(map[string]any)
	if entry["key"] != "API_URL" || entry["value"] != redacted {
		t.Errorf("name/value entry = %v", entry)
	}
}

func TestRedactComposeEnvironment(t *testing.T) {
	compose := strings.Join([]string{
		"services:",
		"  agent:",
		"    image: example.com/agent:1.0.0",
		"    environment:",
		"      - GH_TOKEN=fake-gh-token-value",
		"      - \"LOG_LEVEL=debug\"",
		"      - FROM_HOST",
		"      - REF=${OTHER_VAR}",
		"      # comment stays",
		"    ports:",
		"      - \"8080:8080\"",
		"  bot:",
		"    environment:\r",
		"      DISCORD_BOT_TOKEN: fake-bot-token\r",
		"      UNIFI_MCP_TOKEN: \"${UNIFI_MCP_TOKEN}\"\r",
		"      EMPTY:\r",
		"    command: [\"run\"]",
		"  web:",
		"    environment: {PASSWORD: fake-inline-password}",
		"",
	}, "\n")
	got := RedactValue(map[string]any{"content": compose}, nil).(map[string]any)["content"].(string)

	for _, leak := range []string{"fake-gh-token-value", "debug", "fake-bot-token", "fake-inline-password"} {
		if strings.Contains(got, leak) {
			t.Errorf("compose still contains %q:\n%s", leak, got)
		}
	}
	for _, keep := range []string{
		"image: example.com/agent:1.0.0",
		"- GH_TOKEN=[redacted]",
		"- \"LOG_LEVEL=[redacted]\"",
		"- FROM_HOST\n",
		"- REF=${OTHER_VAR}",
		"# comment stays",
		"- \"8080:8080\"",
		"DISCORD_BOT_TOKEN: [redacted]\r",
		"UNIFI_MCP_TOKEN: \"${UNIFI_MCP_TOKEN}\"\r",
		"EMPTY:\r",
		"command: [\"run\"]",
		"environment: [redacted]",
	} {
		if !strings.Contains(got, keep) {
			t.Errorf("compose missing %q:\n%s", keep, got)
		}
	}
}

func TestRedactCredentialsInText(t *testing.T) {
	cases := map[string]string{
		"https://discord.example.com/api/webhooks/123456/fake-webhook-token": "https://discord.example.com/api/webhooks/123456/[redacted]",
		"https://hooks.slack.com/services/T000/B000/fakeslacktoken":          "https://hooks.slack.com/services/[redacted]",
		"postgres://app:fake-db-password@example.com/app":                    "postgres://[redacted]@example.com/app",
		"https://api.example.com/v1?access_token=fake-tok&page=2":            "https://api.example.com/v1?access_token=[redacted]&page=2",
		"run --env GH_TOKEN=fake-gh-token-value --verbose":                   "run --env GH_TOKEN=[redacted] --verbose",
		"https://www.example.com/docs?page=2":                                "https://www.example.com/docs?page=2",
		"TZ=Europe/Amsterdam":                                                "TZ=Europe/Amsterdam",
	}
	for in, want := range cases {
		if got := RedactValue(in, nil); got != want {
			t.Errorf("RedactValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactBackupDestination(t *testing.T) {
	got := RedactValue(map[string]any{"dest": "nas.example.com", "pwd": "x", "uni_key": "x"}, nil).(map[string]any)
	if got["pwd"] != redacted || got["uni_key"] != redacted || got["dest"] != "nas.example.com" {
		t.Errorf("unexpected result: %v", got)
	}
}
