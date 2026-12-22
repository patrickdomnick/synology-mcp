package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// WebhookRefPrefix starts a parameter value that names a webhook URL file in
// SECRETS_DIR instead of carrying the URL itself.
const WebhookRefPrefix = "secret:"

const maxWebhookURLLength = 2048

// webhookFile is the only kind of file name a reference can reach. It cannot
// match the MCP token, the DSM credentials or a path.
var webhookFile = regexp.MustCompile(`^webhook_[a-z0-9][a-z0-9_-]{0,47}$`)

// ParseWebhookRef returns the file name in a reference such as
// "secret:webhook_discord". Errors never repeat ref: a caller may have pasted
// the URL itself.
func ParseWebhookRef(ref string) (string, error) {
	name, ok := strings.CutPrefix(ref, WebhookRefPrefix)
	if !ok || !webhookFile.MatchString(name) {
		return "", errors.New(`must be a reference such as "secret:webhook_discord", naming a webhook_* file in the server's secrets folder; never send the URL itself`)
	}
	return name, nil
}

// WebhookURL reads the URL a reference points to. The file is read on every
// call, so adding or replacing it needs no restart.
func (c *Config) WebhookURL(ref string) (Secret, error) {
	name, err := ParseWebhookRef(ref)
	if err != nil {
		return "", err
	}
	s, err := readSecret(c.secretsDir, name)
	if err != nil {
		return "", fmt.Errorf("webhook secret %s cannot be read; the user the server runs as (PUID) needs read access", name)
	}
	// Notepad may save a byte order mark.
	raw := strings.TrimSpace(strings.TrimPrefix(s.Reveal(), "\ufeff"))
	if raw == "" {
		return "", fmt.Errorf("webhook secret %s is not configured: save the URL as file %s in the server's secrets folder", name, name)
	}
	// The value stays out of every error.
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxWebhookURLLength || strings.ContainsFunc(raw, isSpaceOrControl) ||
		u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("webhook secret %s must hold a single https URL without user name or password", name)
	}
	return Secret(raw), nil
}

func isSpaceOrControl(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }
