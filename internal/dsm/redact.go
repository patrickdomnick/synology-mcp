package dsm

import (
	"errors"
	"net/url"
	"regexp"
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
	"pwd",
	"uni_key",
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
			if isEnvKey(k) {
				out[k] = redactEnv(val, secrets)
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
	if strings.Contains(s, "environment:") {
		s = redactComposeEnvironment(s)
	}
	s = urlUserinfoPattern.ReplaceAllString(s, "${1}"+redacted+"@")
	s = webhookPattern.ReplaceAllString(s, "${1}"+redacted)
	s = queryCredentialPattern.ReplaceAllString(s, "${1}"+redacted)
	s = sensitiveAssignmentPattern.ReplaceAllString(s, "${1}="+redacted)
	return s
}

// Patterns for credentials embedded in free text, such as container
// commands, labels or compose files.
var (
	// scheme://user:password@host
	urlUserinfoPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s:@"']+:[^/\s@"']+@`)
	// Webhook URLs carry their token in the path (Discord: /api/webhooks/<id>/<token>,
	// Slack: /services/<team>/<bot>/<token>).
	webhookPattern = regexp.MustCompile(`(?i)(/(?:api/)?webhooks?/[^/\s"']+/|hooks\.slack\.com/services/)[^\s"'?#]+`)
	// ?token=..., &api_key=..., &sig=...
	queryCredentialPattern = regexp.MustCompile(`(?i)([?&](?:[a-z0-9_]*(?:token|secret|password|passwd|key|sig|signature|auth)[a-z0-9_]*)=)[^&\s"'#]+`)
	// GH_TOKEN=..., DB_PASSWORD=... anywhere in text.
	sensitiveAssignmentPattern = regexp.MustCompile(`\b([A-Z][A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|PASSWD|PASS|KEY|WEBHOOK|AUTH|CREDENTIAL)[A-Z0-9_]*)=[^\s"']+`)
)

// isEnvKey reports whether a map key holds environment variables, as in
// Docker's Config.Env or a compose service's environment.
func isEnvKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "env", "envs", "environment", "env_vars", "envvars", "environment_variables":
		return true
	}
	return false
}

// redactEnv keeps variable names and replaces every value, since any of
// them can be a credential.
func redactEnv(v any, secrets []string) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			if s, ok := elem.(string); ok {
				out[i] = redactEnvEntry(s)
				continue
			}
			out[i] = redactEnv(elem, secrets)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if m, ok := val.(map[string]any); ok {
				// {"name": "X", "value": "..."} style entries.
				out[k] = redactEnv(m, secrets)
				continue
			}
			if strings.EqualFold(k, "name") || strings.EqualFold(k, "key") {
				out[k] = val
				continue
			}
			out[k] = redacted
		}
		return out
	case string:
		if strings.Contains(x, "\n") {
			lines := strings.Split(x, "\n")
			for i, line := range lines {
				if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
					lines[i] = redactComposeEnvLine(line)
				}
			}
			return strings.Join(lines, "\n")
		}
		return redactEnvEntry(x)
	case nil:
		return nil
	default:
		return redacted
	}
}

func redactEnvEntry(s string) string {
	name, _, ok := strings.Cut(s, "=")
	if !ok {
		return redacted
	}
	return name + "=" + redacted
}

var (
	composeEnvHeader = regexp.MustCompile(`^(\s*)environment\s*:\s*(.*)$`)
	composeListEntry = regexp.MustCompile(`^(\s*-\s*["']?)([^=\s"']+)=(.*?)(["']?)\s*$`)
	composeMapEntry  = regexp.MustCompile(`^(\s*["']?[A-Za-z_][A-Za-z0-9_.-]*["']?\s*:)\s*(.*)$`)
	composeVarRef    = regexp.MustCompile(`^["']?\$\{?[A-Za-z_][A-Za-z0-9_]*(?::?[-?][^}]*)?\}?["']?$`)
)

// redactComposeEnvironment replaces the values in every `environment:`
// block of compose YAML while keeping the variable names. Values that only
// reference another variable (${NAME}) are kept, because they hold no secret.
func redactComposeEnvironment(text string) string {
	lines := strings.Split(text, "\n")
	inBlock := false
	blockIndent := 0
	for i, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		cr := raw[len(line):]
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " \t"))

		if inBlock {
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if indent > blockIndent {
				lines[i] = redactComposeEnvLine(line) + cr
				continue
			}
			inBlock = false
		}

		if m := composeEnvHeader.FindStringSubmatch(line); m != nil {
			rest := strings.TrimSpace(m[2])
			if rest == "" || strings.HasPrefix(rest, "#") {
				inBlock = true
				blockIndent = len(m[1])
				continue
			}
			// Inline flow style: environment: {A: b} or [A=b].
			lines[i] = m[1] + "environment: " + redacted + cr
		}
	}
	return strings.Join(lines, "\n")
}

func redactComposeEnvLine(line string) string {
	if t := strings.TrimSpace(line); strings.HasPrefix(t, "-") && !strings.Contains(t, "=") {
		// "- NAME" passes the variable through from the host; it has no value.
		return line
	}
	if m := composeListEntry.FindStringSubmatch(line); m != nil {
		if composeVarRef.MatchString(m[3]) {
			return line
		}
		return m[1] + m[2] + "=" + redacted + m[4]
	}
	if m := composeMapEntry.FindStringSubmatch(line); m != nil {
		value := strings.TrimSpace(m[2])
		if value == "" || composeVarRef.MatchString(value) {
			return line
		}
		return m[1] + " " + redacted
	}
	indent := len(line) - len(strings.TrimLeft(line, " \t"))
	return line[:indent] + redacted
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
