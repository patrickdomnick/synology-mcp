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
