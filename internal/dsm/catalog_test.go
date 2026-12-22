package dsm

import (
	"slices"
	"strings"
	"testing"
)

func TestCatalogInvariants(t *testing.T) {
	all := All()
	reads := AllRead()
	writes := AllWrite()
	if len(reads) < 20 || len(writes) < 5 {
		t.Fatalf("expected >=20 read and >=5 write endpoints, got read=%d write=%d", len(reads), len(writes))
	}
	if len(reads)+len(writes) != len(all) {
		t.Fatalf("read (%d) + write (%d) != all (%d)", len(reads), len(writes), len(all))
	}

	seen := make(map[string]struct{}, len(all))
	mutatingPrefixes := []string{"set", "create", "delete", "remove", "update", "start", "stop", "restart", "apply", "edit", "upload", "rename", "run", "build"}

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

		if !ep.Write {
			lowerMethod := strings.ToLower(ep.Method)
			for _, bad := range mutatingPrefixes {
				if strings.HasPrefix(lowerMethod, bad) {
					t.Errorf("mutating-looking method %q in read-only catalog for %s", ep.Method, ep.API)
				}
			}
		}
	}
}

func TestLookupAndSearch(t *testing.T) {
	if ep, ok := LookupRead("SYNO.Core.System", "info"); !ok || ep.DefaultVersion != 3 {
		t.Fatalf("unexpected lookup result: ok=%v ep=%+v", ok, ep)
	}
	if _, ok := LookupRead("SYNO.Docker.Container", "start"); ok {
		t.Fatal("LookupRead unexpectedly allowed write method")
	}
	if ep, ok := LookupWrite("SYNO.Docker.Container", "start"); !ok || !ep.Write {
		t.Fatalf("LookupWrite failed for SYNO.Docker.Container start: ok=%v", ok)
	}
	if _, ok := LookupWrite("SYNO.Core.System", "info"); ok {
		t.Fatal("LookupWrite unexpectedly returned read method")
	}
	if _, ok := Lookup("SYNO.Core.System", "reboot"); ok {
		t.Fatal("Lookup unexpectedly allowed uncatalogued method")
	}

	cats := Categories()
	if !slices.Contains(cats, "docker") || !slices.Contains(cats, "storage") || !slices.Contains(cats, "backup") {
		t.Errorf("missing expected categories in %v", cats)
	}

	if ep, ok := LookupRead("SYNO.ActiveBackup.Task", "list"); !ok || ep.Category != "backup" {
		t.Fatalf("LookupRead failed for SYNO.ActiveBackup.Task list: ok=%v ep=%+v", ok, ep)
	}
	if _, ok := LookupRead("SYNO.ActiveBackup.Task", "backup"); ok {
		t.Fatal("LookupRead unexpectedly allowed write method SYNO.ActiveBackup.Task backup")
	}
	for _, method := range []string{"backup", "set"} {
		if ep, ok := LookupWrite("SYNO.ActiveBackup.Task", method); !ok || !ep.Write || ep.Category != "backup" {
			t.Fatalf("LookupWrite failed for SYNO.ActiveBackup.Task %s: ok=%v ep=%+v", method, ok, ep)
		}
	}

	dockerMatches := Search("container", "docker")
	if len(dockerMatches) == 0 || dockerMatches[0].API != "SYNO.Docker.Container" {
		t.Errorf("unexpected docker search matches: %+v", dockerMatches)
	}

	writeOnly := SearchAccess("", "docker", "write")
	if len(writeOnly) == 0 {
		t.Fatal("expected docker write endpoints")
	}
	for _, ep := range writeOnly {
		if !ep.Write {
			t.Errorf("SearchAccess(write) returned read endpoint %s %s", ep.API, ep.Method)
		}
	}

	multiTok := Search("smart disks", "")
	if len(multiTok) == 0 || multiTok[0].API != "SYNO.Storage.CGI.Storage" {
		t.Errorf("unexpected multi-token search matches: %+v", multiTok)
	}
}

func TestHyperBackupIsReadOnly(t *testing.T) {
	for _, want := range [][2]string{
		{"SYNO.Backup.Task", "list"},
		{"SYNO.Backup.Task", "get"},
		{"SYNO.Backup.Task", "status"},
		{"SYNO.Backup.Target", "get"},
		{"SYNO.Backup.Repository", "list"},
		{"SYNO.SDS.Backup.Client.Common.Log", "list"},
		{"SYNO.Backup.Service.VersionBackup.Target", "list"},
		{"SYNO.SDS.Backup.Server.Common.Log", "list"},
	} {
		if ep, ok := LookupRead(want[0], want[1]); !ok || ep.Category != "backup" {
			t.Errorf("%s %s is missing from the read catalogue", want[0], want[1])
		}
	}
	for _, ep := range AllWrite() {
		if strings.HasPrefix(ep.API, "SYNO.Backup.") || strings.HasPrefix(ep.API, "SYNO.SDS.Backup.") {
			t.Errorf("Hyper Backup must stay read-only, found write %s %s", ep.API, ep.Method)
		}
	}
}
