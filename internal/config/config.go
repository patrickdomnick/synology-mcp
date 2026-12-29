// Package config loads settings from the environment and credentials from files.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	tokenFile      = "mcp_token"
	caFile         = "upstream_ca.pem"
	minTokenLength = 32
)

type Config struct {
	ListenAddr string
	// Token is what MCP clients must present as a bearer token.
	Token Secret
	// AllowWrites enables two-step plan_write/apply_write tools when true.
	AllowWrites bool
	// FileFolders are the File Station folders in which plan_file_move may move files.
	// Without any, the tool does not exist.
	FileFolders []string
	// UpstreamURL is nil until it is configured.
	UpstreamURL *url.URL
	// UpstreamSecrets is keyed by file name.
	UpstreamSecrets map[string]Secret
	// UpstreamCA is an optional PEM certificate to trust, for self-signed setups.
	UpstreamCA []byte
	// Missing names the upstream settings that still have to be provided.
	Missing []string

	secretsDir string
}

// ListenAddr defaults to loopback; the container sets it explicitly.
func ListenAddr(getenv func(string) string) string {
	if addr := getenv("LISTEN_ADDR"); addr != "" {
		return addr
	}
	return "127.0.0.1:8080"
}

// Load fails if the MCP token is missing or weak. Missing upstream settings are
// reported in Config.Missing so the server can start before they exist.
func Load(getenv func(string) string) (*Config, error) {
	dir := getenv("SECRETS_DIR")
	if dir == "" {
		dir = "secrets"
	}
	cfg := &Config{ListenAddr: ListenAddr(getenv), UpstreamSecrets: map[string]Secret{}, secretsDir: dir}

	switch strings.ToLower(strings.TrimSpace(getenv("ALLOW_WRITES"))) {
	case "", "false", "0":
		cfg.AllowWrites = false
	case "true", "1":
		cfg.AllowWrites = true
	default:
		return nil, errors.New("ALLOW_WRITES must be true or false")
	}

	for _, folder := range strings.Split(getenv("FILE_FOLDERS"), ";") {
		if folder = strings.TrimSpace(folder); folder == "" {
			continue
		}
		folder = strings.TrimSuffix(folder, "/")
		// A whole shared folder would be too much: it also holds what DSM keeps there.
		if path.Clean(folder) != folder || !strings.HasPrefix(folder, "/") || strings.Count(folder, "/") < 2 || strings.ContainsAny(folder, "#@") {
			return nil, errors.New("FILE_FOLDERS must list folders inside shared folders, such as /homes/ada/Documents, separated by ;")
		}
		cfg.FileFolders = append(cfg.FileFolders, folder)
	}

	token, err := readSecret(dir, tokenFile)
	if err != nil {
		return nil, err
	}
	if len(token) < minTokenLength {
		return nil, fmt.Errorf("%s must exist and hold at least %d characters", filepath.Join(dir, tokenFile), minTokenLength)
	}
	cfg.Token = token

	if raw := getenv(urlEnv); raw == "" {
		cfg.Missing = append(cfg.Missing, urlEnv)
	} else {
		// The value is left out of the errors: it identifies the user's network.
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("%s is not a valid URL", urlEnv)
		}
		if u.Scheme != "https" {
			return nil, fmt.Errorf("%s must use https, credentials are sent to it", urlEnv)
		}
		if u.User != nil {
			return nil, fmt.Errorf("%s must not contain credentials", urlEnv)
		}
		cfg.UpstreamURL = u
	}

	for _, name := range upstreamSecrets {
		s, err := readSecret(dir, name)
		if err != nil {
			return nil, err
		}
		if s == "" {
			cfg.Missing = append(cfg.Missing, name)
			continue
		}
		cfg.UpstreamSecrets[name] = s
	}

	ca, err := readSecret(dir, caFile)
	if err != nil {
		return nil, err
	}
	if ca != "" {
		cfg.UpstreamCA = []byte(ca.Reveal())
	}
	return cfg, nil
}

// readSecret returns "" if the directory or file does not exist.
func readSecret(dir, name string) (Secret, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("opening secrets directory: %w", err)
	}
	defer root.Close()

	b, err := root.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading credential file: %w", err)
	}
	return Secret(strings.TrimSpace(string(b))), nil
}
