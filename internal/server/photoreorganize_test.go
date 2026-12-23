package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

func TestReorganizeAndEmptyFolders(t *testing.T) {
	library := sampleLibrary()
	library.others = []string{"/photo/Old/Lake/Thumbs.db", "/photo/Old/Lake/notes.doc", "/photo/Old/Picasa.ini"}
	s := openPhotos(t, library, true)
	before := library.names()

	plan := s.plan("plan_photo_reorganize", map[string]any{
		"moves": []any{
			map[string]any{"from": "/Family/Lake", "to": "/Trips/2007 Lake"},
			map[string]any{"from": "/Old/Lake", "to": "/Trips/2007 Lake"},
			map[string]any{"from": "/Old", "to": "/Unsorted", "files_only": true},
		},
		"tag_origin": []string{"/Old"},
	})
	same(t, "planning moves nothing", library.names(), before)
	if !plan.Destructive || !strings.Contains(plan.Summary, "Move 8 photos") || plan.Params["same_name_to_version_folder"] != float64(2) {
		t.Errorf("unexpected plan: %+v", plan)
	}
	job := s.apply(plan)
	same(t, "state", []any{job.State, job.Done, job.Error}, []any{"done", 8, ""})
	same(t, "in place", job.Result["in_new_folder"], 8)
	same(t, "notes", job.Notes, map[string]int{"tagged": 5, "tags refused by Synology Photos": 1, "other files moved": 1})
	same(t, "files", library.names(), []string{
		"/Phone/renamed.jpg", "/Trips/2007 Lake/Version 2/a.jpg", "/Trips/2007 Lake/Version 2/b.jpg",
		"/Trips/2007 Lake/a.jpg", "/Trips/2007 Lake/b.jpg", "/Trips/2007 Lake/clock2.jpg",
		"/Trips/2007 Lake/only.jpg", "/Trips/2007 Lake/size.jpg", "/Unsorted/clock.jpg",
	})
	same(t, "tag", library.tags, []string{`"Old"`})
	if !slices.Contains(library.others, "/photo/Trips/2007 Lake/notes.doc") {
		t.Errorf("the document was left behind: %v", library.others)
	}
	s.refused("plan_photo_reorganize", map[string]any{"moves": []any{map[string]any{"from": "/Old", "to": "/Unsorted"}}}, "no photos in the folder")

	plan = s.plan("plan_remove_empty_folders", map[string]any{"folders": []string{"/Old", "/Family", "/Trips"}})
	same(t, "empty", plan.Params["folders"], []string{"/Family", "/Old"})
	job = s.apply(plan)
	same(t, "removed", []any{job.State, job.Notes["removed"], job.Error}, []any{"done", 2, ""})
	same(t, "bin", library.bin, []string{"/photo/#recycle/Family", "/photo/#recycle/Old"})
	same(t, "nothing real went", len(library.names()), len(before))
}

func TestEmptyFoldersKeepRealFiles(t *testing.T) {
	library := sampleLibrary()
	library.folders[7] = "/Old/Nothing"
	library.others = []string{"/photo/Old/Lake/letter.doc"}
	s := openPhotos(t, library, true)
	plan := s.plan("plan_remove_empty_folders", map[string]any{"folders": []string{"/Old"}})
	same(t, "only the empty one", plan.Params["folders"], []string{"/Old/Nothing"})

	// A file that arrives after the plan keeps the folder.
	library.mu.Lock()
	library.others = append(library.others, "/photo/Old/Nothing/new.jpg")
	library.mu.Unlock()
	job := s.apply(plan)
	same(t, "notes", job.Notes, map[string]int{"kept, no longer empty": 1})
	same(t, "bin", library.bin, []string(nil))
	s.refused("plan_remove_empty_folders", map[string]any{"folders": []string{"/Phone"}}, "none of these folders is empty")
	s.refused("plan_remove_empty_folders", map[string]any{"folders": []string{"/Nowhere"}}, "there is no folder")
	s.refused("plan_remove_empty_folders", map[string]any{"folders": []string{"/"}}, "folder name")
}

func TestReorganizeNames(t *testing.T) {
	library := sampleLibrary()
	s := openPhotos(t, library, true)
	named := func(to string, names ...string) map[string]any {
		return map[string]any{"from": "/Old/Lake", "to": to, "names": names}
	}
	job := s.apply(s.plan("plan_photo_reorganize", map[string]any{"moves": []any{
		named("/Old/Lake/Boats", "only.jpg", "SIZE.jpg"), named("/Clocks", "clock2.jpg"), map[string]any{"from": "/Old", "to": "/Rest"},
	}}))
	same(t, "state", []any{job.State, job.Done, job.Error, job.Result["in_new_folder"]}, []any{"done", 6, "", 6})
	same(t, "files", library.names(), []string{
		"/Clocks/clock2.jpg", "/Family/Lake/a.jpg", "/Family/Lake/b.jpg", "/Old/Lake/Boats/only.jpg", "/Old/Lake/Boats/size.jpg",
		"/Phone/renamed.jpg", "/Rest/Lake/a.jpg", "/Rest/Lake/b.jpg", "/Rest/clock.jpg",
	})
	s.refused("plan_photo_reorganize", map[string]any{"moves": []any{named("/New", "gone.jpg")}}, "there is no photo gone.jpg")
	s.refused("plan_photo_reorganize", map[string]any{"moves": []any{named("/A", "a.jpg"), named("/B", "A.JPG")}}, "given twice")
}

func TestReorganizeRefuses(t *testing.T) {
	s := openPhotos(t, sampleLibrary(), true)
	move := func(from, to string) map[string]any {
		return map[string]any{"moves": []any{map[string]any{"from": from, "to": to}}}
	}
	s.refused("plan_photo_reorganize", move("/Old", "/Old/New"), "into itself")
	s.refused("plan_photo_reorganize", move("/Old", "/../New"), "each folder name must")
	s.refused("plan_photo_reorganize", move("/Old", "/#recycle"), "can't be used")
	s.refused("plan_photo_reorganize", move("/Nowhere", "/New"), "no photos in the folder")
	s.refused("plan_photo_reorganize", move("/Old", "/Old"), "already in its place")
	s.refused("plan_photo_reorganize", map[string]any{"moves": []any{}}, "give 1 to")
	twice := append(move("/Old", "/A")["moves"].([]any), move("/Old", "/B")["moves"].([]any)...)
	s.refused("plan_photo_reorganize", map[string]any{"moves": twice}, "given twice")
}

func TestDuplicatesAvoidAndTagOrigin(t *testing.T) {
	library := sampleLibrary()
	s := openPhotos(t, library, true)
	job := s.apply(s.plan("plan_remove_duplicates", map[string]any{"prefer": []string{"/Phone"}, "avoid": []string{"/Phone"}, "tag_origin": []string{"/Phone", "/Old"}}))
	same(t, "state", []any{job.State, job.Error, job.Notes["deleted"]}, []any{"done", "", 2})
	if got := library.names(); slices.Contains(got, "/Phone/renamed.jpg") || !slices.Contains(got, "/Family/Lake/a.jpg") {
		t.Errorf("the wrong copy stayed: %v", got)
	}
	// Both deleted copies leave their origin on the photo that stays.
	same(t, "tagged", library.tagged, []string{"[2][1]", "[2][1]"})
	same(t, "tags", library.tags, []string{`"Old"`, `"Phone"`})
	if deleted, tagged := slices.Index(library.calls, "FotoTeam.BackgroundTask.File:delete"), slices.Index(library.calls, "FotoTeam.Browse.Item:add_tag"); tagged < deleted {
		t.Error("tags were set before the copies were deleted")
	}
}

func TestReadOnlyRefusesFileMoves(t *testing.T) {
	s := openPhotos(t, sampleLibrary(), false)
	err := s.client.PhotoCall(t.Context(), fileMove, "start", map[string]any{}, nil)
	if err != dsm.ErrWritesDisabled {
		t.Errorf("got %v", err)
	}
}
