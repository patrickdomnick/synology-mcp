package dsm

import (
	"slices"
	"strings"
	"testing"
)

func TestCatalogInvariants(t *testing.T) {
	all := All()
	if len(all) < 20 {
		t.Fatalf("expected at least 20 catalogued endpoints, got %d", len(all))
	}

	seen := make(map[string]struct{}, len(all))
	mutatingPrefixes := []string{"set", "create", "delete", "remove", "update", "start", "stop", "restart", "apply", "edit", "upload", "rename"}

	for _, ep := range all {
		key := ep.API + "\x00" + ep.Method
		if _, dup := seen[key]; dup {
			t.Errorf("duplicate catalog entry: %s %s", ep.API, ep.Method)
		}
		seen[key] = struct{}{}

		if ep.API == "" || ep.Method == "" || ep.Category == "" || ep.Summary == "" {
			t.Errorf("incomplete catalog entry: %+v", ep)
		}
		if ep.MinVersion <= 0 || ep.MaxVersion < ep.MinVersion {
			t.Errorf("invalid version range for %s %s: %d..%d", ep.API, ep.Method, ep.MinVersion, ep.MaxVersion)
		}
		if ep.DefaultVersion < ep.MinVersion || ep.DefaultVersion > ep.MaxVersion {
			t.Errorf("default version %d outside range %d..%d for %s %s", ep.DefaultVersion, ep.MinVersion, ep.MaxVersion, ep.API, ep.Method)
		}
		if ep.Path == "" || !strings.HasSuffix(ep.Path, ".cgi") || strings.Contains(ep.Path, "/") {
			t.Errorf("unexpected CGI path %q for %s %s", ep.Path, ep.API, ep.Method)
		}

		lowerMethod := strings.ToLower(ep.Method)
		for _, bad := range mutatingPrefixes {
			if strings.HasPrefix(lowerMethod, bad) {
				t.Errorf("mutating-looking method %q in read-only catalog for %s", ep.Method, ep.API)
			}
		}
	}
}

func TestLookupAndSearch(t *testing.T) {
	if ep, ok := Lookup("SYNO.Core.System", "info"); !ok || ep.DefaultVersion != 3 {
		t.Fatalf("unexpected lookup result: ok=%v ep=%+v", ok, ep)
	}
	if _, ok := Lookup("SYNO.Core.System", "reboot"); ok {
		t.Fatal("Lookup unexpectedly allowed mutating method")
	}

	cats := Categories()
	if !slices.Contains(cats, "docker") || !slices.Contains(cats, "storage") {
		t.Errorf("missing expected categories in %v", cats)
	}

	dockerMatches := Search("container", "docker")
	if len(dockerMatches) == 0 || dockerMatches[0].API != "SYNO.Docker.Container" {
		t.Errorf("unexpected docker search matches: %+v", dockerMatches)
	}

	multiTok := Search("smart disks", "")
	if len(multiTok) == 0 || multiTok[0].API != "SYNO.Storage.CGI.Storage" {
		t.Errorf("unexpected multi-token search matches: %+v", multiTok)
	}
}
