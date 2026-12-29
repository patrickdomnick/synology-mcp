package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var testToken = strings.Repeat("t", minTokenLength)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func secretsDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadComplete(t *testing.T) {
	files := map[string]string{tokenFile: testToken + "\n"}
	for _, name := range upstreamSecrets {
		files[name] = "made-up\n"
	}
	cfg, err := Load(env(map[string]string{"SECRETS_DIR": secretsDir(t, files), urlEnv: "https://192.0.2.1"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Token.Reveal() != testToken {
		t.Error("token was not trimmed")
	}
	if len(cfg.Missing) != 0 {
		t.Errorf("Missing = %v, want none", cfg.Missing)
	}
}

func TestLoadReportsMissingUpstream(t *testing.T) {
	cfg, err := Load(env(map[string]string{"SECRETS_DIR": secretsDir(t, map[string]string{tokenFile: testToken})}))
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{urlEnv}, upstreamSecrets...)
	if !slices.Equal(cfg.Missing, want) {
		t.Errorf("Missing = %v, want %v", cfg.Missing, want)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, tc := range map[string]struct{ token, url string }{
		"no token":           {"", "https://192.0.2.1"},
		"short token":        {"short", "https://192.0.2.1"},
		"plain http":         {testToken, "http://192.0.2.1"},
		"credentials in url": {testToken, "https://user:pass@192.0.2.1"},
		"no host":            {testToken, "not-a-url"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := secretsDir(t, map[string]string{tokenFile: tc.token})
			if _, err := Load(env(map[string]string{"SECRETS_DIR": dir, urlEnv: tc.url})); err == nil {
				t.Error("Load succeeded, want an error")
			}
		})
	}
}

func TestSecretNeverPrints(t *testing.T) {
	s := Secret("hunter2")
	b, err := json.Marshal(map[string]any{"s": s})
	if err != nil {
		t.Fatal(err)
	}
	out := fmt.Sprintf("%v %+v %#v %s %q", s, struct{ S Secret }{s}, s, s, s) + string(b)
	if strings.Contains(out, "hunter2") {
		t.Errorf("secret leaked: %s", out)
	}
}

func TestLoadAllowWrites(t *testing.T) {
	dir := secretsDir(t, map[string]string{tokenFile: testToken})
	for raw, want := range map[string]bool{
		"":      false,
		"false": false,
		"FALSE": false,
		"0":     false,
		"true":  true,
		"TRUE":  true,
		"1":     true,
	} {
		cfg, err := Load(env(map[string]string{"SECRETS_DIR": dir, "ALLOW_WRITES": raw}))
		if err != nil {
			t.Fatalf("ALLOW_WRITES=%q unexpected error: %v", raw, err)
		}
		if cfg.AllowWrites != want {
			t.Errorf("ALLOW_WRITES=%q: AllowWrites = %v, want %v", raw, cfg.AllowWrites, want)
		}
	}
	if _, err := Load(env(map[string]string{"SECRETS_DIR": dir, "ALLOW_WRITES": "maybe"})); err == nil {
		t.Error("ALLOW_WRITES=maybe succeeded, want error")
	}
}

func TestLoadFileFolders(t *testing.T) {
	dir := secretsDir(t, map[string]string{tokenFile: testToken})
	cfg, err := Load(env(map[string]string{"SECRETS_DIR": dir, "FILE_FOLDERS": " /homes/ada/Documents/ ;/docs/a, b;"}))
	if err != nil || !slices.Equal(cfg.FileFolders, []string{"/homes/ada/Documents", "/docs/a, b"}) {
		t.Errorf("got %v, %v", cfg, err)
	}
	for _, bad := range []string{"/", "/homes", "homes/ada", "/homes/ada/../bob", "/homes/#recycle", "/photo/@eaDir"} {
		if _, err := Load(env(map[string]string{"SECRETS_DIR": dir, "FILE_FOLDERS": bad})); err == nil {
			t.Errorf("FILE_FOLDERS=%q succeeded, want error", bad)
		}
	}
}
