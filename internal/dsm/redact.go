package dsm

import (
	"errors"
	"net/url"
	"strings"
)

const redacted = "[redacted]"

// sensitiveKeySubstrings lists key fragments that indicate credential or session material.
var sensitiveKeySubstrings = []string{
	"password",
	"passwd",
	"passphrase",
	"secret",
	"synotoken",
	"token",
	"private_key",
	"privkey",
	"api_key",
	"apikey",
	"auth_key",
	"privacy_key",
	"access_key",
	"secret_key",
	"encryption_key",
	"master_key",
	"cert_key",
	"key_pem",
	"credential",
	"cookie",
	"device_id",
	"ik_message",
	"snmp_community",
	"psk",
}

var sensitiveExactKeys = map[string]struct{}{
	"sid":      {},
	"_sid":     {},
	"otp":      {},
	"otp_code": {},
	"key":      {},
}

func isSensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return false
	}
	if _, ok := sensitiveExactKeys[k]; ok {
		return true
	}
	for _, sub := range sensitiveKeySubstrings {
		if strings.Contains(k, sub) {
			return true
		}
	}
	return false
}

// RedactValue recursively replaces credential-bearing map entries and any
// occurrences of active secret strings with "[redacted]".
func RedactValue(v any, secrets []string) any {
	cleanSecrets := filterSecrets(secrets)
	return redactNode(v, cleanSecrets)
}

func filterSecrets(secrets []string) []string {
	var out []string
	for _, s := range secrets {
		if len(s) >= 4 {
			out = append(out, s)
		}
	}
	return out
}

func redactNode(v any, secrets []string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				out[k] = redacted
				continue
			}
			out[k] = redactNode(val, secrets)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = redactNode(elem, secrets)
		}
		return out
	case string:
		return scrubString(x, secrets)
	default:
		return v
	}
}

func scrubString(s string, secrets []string) string {
	for _, sec := range secrets {
		if strings.Contains(s, sec) {
			s = strings.ReplaceAll(s, sec, redacted)
		}
	}
	return s
}

// RedactError strips upstream URLs (which identify the user's network) and
// active secrets from transport errors before they reach logs or MCP callers.
func RedactError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	cleanSecrets := filterSecrets(secrets)
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		msg := scrubString(urlErr.Err.Error(), cleanSecrets)
		return errors.New("upstream request failed (" + urlErr.Op + "): " + msg)
	}
	return errors.New(scrubString(err.Error(), cleanSecrets))
}
