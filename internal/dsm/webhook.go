package dsm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/patrickdomnick/synology-mcp/internal/config"
)

const (
	webhookAPI      = "SYNO.Core.Notification.Push.Webhook.Provider"
	ruleTemplateAPI = "SYNO.Core.Notification.Advance.FilterSettings.Template"
)

func isNotificationAPI(api string) bool {
	return api == webhookAPI || api == ruleTemplateAPI
}

// webhookFixed are the values DSM's own form sends for a custom POST webhook.
var webhookFixed = map[string]any{
	"type":       "custom",
	"req_method": "post",
	"sepchar":    " ",
}

// prepareWebhook builds the form for a webhook create or set, and its preview.
// The URL stays a reference until apply_write.
func (c *Client) prepareWebhook(ep Endpoint, version int, params map[string]any) (int, string, url.Values, string, map[string]any, error) {
	fail := func(format string, a ...any) (int, string, url.Values, string, map[string]any, error) {
		return 0, "", nil, "", nil, fmt.Errorf("%w: "+format, append([]any{ErrInvalidParam}, a...)...)
	}

	known := make(map[string]bool, len(ep.Params))
	for _, p := range ep.Params {
		known[p.Name] = true
	}
	full := make(map[string]any, len(params)+len(webhookFixed))
	for k, v := range params {
		if v == nil {
			continue
		}
		if !known[k] {
			// The name could itself be a pasted secret, so it is not repeated.
			return fail("unknown webhook parameter; see describe_endpoint")
		}
		full[k] = v
	}

	ref, _ := full["url"].(string)
	if _, err := config.ParseWebhookRef(ref); err != nil {
		return fail("parameter \"url\" %v", err)
	}

	for _, k := range []string{"provider", "prefix"} {
		v, exists := full[k]
		if !exists && k == "prefix" {
			full[k] = ""
			continue
		}
		s, ok := v.(string)
		if !ok || (k == "provider" && strings.TrimSpace(s) == "") {
			return fail("parameter %q must be text", k)
		}
		if strings.Contains(s, "://") {
			return fail("parameter %q must not contain a URL", k)
		}
	}

	header := "Content-Type:application/json"
	if raw, exists := full["req_header"]; exists {
		s, ok := raw.(string)
		if !ok {
			return fail("parameter \"req_header\" must be text")
		}
		header = s
	}
	header, isJSON, ok := normalizeHeaders(header)
	if !ok {
		return fail("parameter \"req_header\" must hold one Name:value per line, including Content-Type")
	}
	full["req_header"] = header

	body, isText := full["req_param"].(string)
	if !isText {
		// Accept the JSON body as an object too.
		b, err := json.Marshal(full["req_param"])
		if err != nil || full["req_param"] == nil {
			return fail("missing required parameter \"req_param\"")
		}
		body = string(b)
	}
	if !strings.Contains(body, "@@TEXT@@") {
		return fail("parameter \"req_param\" must contain @@TEXT@@, which DSM replaces with the message")
	}
	if isJSON && !json.Valid([]byte(body)) {
		return fail("parameter \"req_param\" must be valid JSON for Content-Type application/json")
	}
	full["req_param"] = body

	for k, v := range webhookFixed {
		full[k] = v
	}

	// DSM takes every parameter of this API as JSON. Encoding here keeps
	// non-ASCII text valid, unlike the Go quoting used for other endpoints.
	encoded := make(map[string]any, len(full))
	for k, v := range full {
		if k == "url" {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return fail("parameter %q cannot be encoded", k)
		}
		encoded[k] = string(b)
	}
	encoded["url"] = strconv.Quote(ref)
	resolved, cgiPath, form, err := c.prepareEndpoint(ep, version, encoded)
	if err != nil {
		return 0, "", nil, "", nil, err
	}
	form.Del("url")

	display, _ := redactNotification(full).(map[string]any)
	display["url"] = ref
	display["port"] = "set from the URL when applied"
	display["needssl"] = true
	return resolved, cgiPath, form, ref, display, nil
}

// resolveWebhookURL adds the secret URL to form, with the port and SSL flag
// that DSM's own form derives from it.
func (c *Client) resolveWebhookURL(form url.Values, ref string) error {
	if c.webhookURL == nil {
		return errors.New("webhook secrets are not available")
	}
	secret, err := c.webhookURL(ref)
	if err != nil {
		return err
	}
	u, err := url.Parse(secret.Reveal())
	if err != nil {
		return errors.New("webhook secret does not hold a valid URL")
	}
	port := "443"
	if u.Port() != "" {
		port = u.Port()
	}
	encoded, err := json.Marshal(secret.Reveal())
	if err != nil {
		return errors.New("webhook secret cannot be encoded")
	}
	form.Set("url", string(encoded))
	form.Set("port", port)
	form.Set("needssl", "true")
	return nil
}

// normalizeHeaders returns the headers in DSM's form, each ending in \r.
func normalizeHeaders(s string) (out string, isJSON, ok bool) {
	hasType := false
	var b strings.Builder
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\r' || r == '\n' }) {
		name, value, found := strings.Cut(line, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !found || name == "" || strings.ContainsAny(name, " \t") {
			return "", false, false
		}
		if strings.EqualFold(name, "Content-Type") {
			hasType = true
			isJSON = strings.HasPrefix(strings.ToLower(value), "application/json")
		}
		b.WriteString(name + ":" + value + "\r")
	}
	return b.String(), isJSON, hasType
}

// notificationKeys are the fields known to hold no secret. The API is
// undocumented and mixes them with tokens and passwords, so any other value
// is hidden.
var notificationKeys = map[string]bool{
	"list": true, "templates": true, "total": true, "offset": true, "limit": true,
	"profile_id": true, "template_id": true, "template_name": true,
	"target_id": true, "target_type": true, "target_name": true, "target_config": true,
	"name": true, "config": true, "is_default": true, "default_type": true, "used_by": true,
	"type": true, "provider": true, "prefix": true, "port": true, "needssl": true,
	"use_default_lang": true, "interval": true, "sepchar": true, "req_method": true,
}

var (
	anyURL       = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://\S+`)
	bodyVariable = regexp.MustCompile(`@@[A-Z_]+@@`)
)

// redactNotification hides webhook URLs, header values and body text in a
// value from, or for, DSM's notification APIs.
func redactNotification(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			s, isText := val.(string)
			switch {
			case k == "req_header" && isText:
				out[k] = redactHeaders(s)
			case k == "req_param" && isText:
				out[k] = redactBody(s)
			case notificationKeys[k]:
				out[k] = redactNotification(val)
			default:
				out[k] = redacted
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = redactNotification(elem)
		}
		return out
	case string:
		return anyURL.ReplaceAllString(x, redacted)
	default:
		return v
	}
}

var plainContentType = regexp.MustCompile(`^[a-z]+/[a-z-]+(; ?charset=[A-Za-z0-9-]+)?$`)

func redactHeaders(s string) string {
	var out []string
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\r' || r == '\n' }) {
		name, value, found := strings.Cut(line, ":")
		switch {
		case !found:
			out = append(out, redacted)
		case strings.EqualFold(name, "Content-Type") && plainContentType.MatchString(value):
			out = append(out, line)
		default:
			out = append(out, name+":"+redacted)
		}
	}
	return strings.Join(out, "\r")
}

// redactBody keeps the shape of a JSON body and its @@VARIABLES@@.
func redactBody(s string) string {
	if s == "" {
		return ""
	}
	var parsed any
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return redacted
	}
	b, err := json.Marshal(redactBodyNode(parsed))
	if err != nil {
		return redacted
	}
	return string(b)
}

func redactBodyNode(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = redactBodyNode(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = redactBodyNode(elem)
		}
		return out
	case string:
		if strings.TrimSpace(bodyVariable.ReplaceAllString(x, "")) == "" {
			return x
		}
		return redacted
	case bool, nil:
		return v
	default:
		return redacted
	}
}
