package server

import (
	"slices"
	"testing"
)

func init() { fileMovePause = 0 }

func docs() *fakeLibrary {
	library := sampleLibrary()
	library.folders[20], library.folders[21], library.folders[22] = "/Docs", "/Docs/Inbox", "/Docs/Tax"
	library.folders[23] = "/Docs/Tax/2025"
	library.others = []string{"/photo/Docs/Inbox/scan.pdf", "/photo/Docs/Inbox/two.pdf", "/photo/Docs/Tax/2025/Letter.pdf", "/photo/Old/outside.pdf"}
	return library
}

func move(from, to string, more ...any) map[string]any {
	m := map[string]any{"from": from, "to": to}
	for i := 0; i < len(more); i += 2 {
		m[more[i].(string)] = more[i+1]
	}
	return map[string]any{"moves": []any{m}}
}

func TestFileMove(t *testing.T) {
	library := docs()
	s := openPhotos(t, library, true)
	before := slices.Clone(library.others)
	plan := s.plan("plan_file_move", move("/photo/Docs/Inbox/scan.pdf", "/photo/Docs/Tax/2026/2026-01-31 Office - Notice.pdf", "size", 100, "modified", 7))
	same(t, "planning moves nothing", library.others, before)
	job := s.apply(plan)
	same(t, "state", []any{job.State, job.Done, job.Error}, []any{"done", 1, ""})
	same(t, "in its new folder with its new name", library.others[0], "/photo/Docs/Tax/2026/2026-01-31 Office - Notice.pdf")
	same(t, "the others stay", library.others[1:], before[1:])

	// Only a new name.
	job = s.apply(s.plan("plan_file_move", move("/photo/Docs/Inbox/two.pdf", "/photo/Docs/Inbox/Two.pdf")))
	same(t, "renamed", []any{job.State, library.others[1]}, []any{"done", "/photo/Docs/Inbox/Two.pdf"})
}

func TestFileMoveRefuses(t *testing.T) {
	library := docs()
	s := openPhotos(t, library, true)
	const from = "/photo/Docs/Inbox/scan.pdf"
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{move("/photo/Old/outside.pdf", "/photo/Docs/Tax/a.pdf"), "FILE_FOLDERS"},
		{move(from, "/photo/Old/a.pdf"), "FILE_FOLDERS"},
		{move(from, "/photo/Docs/../Old/a.pdf"), "folder name"},
		{move(from, "/photo/Docs/#recycle/a.pdf"), "can't be used"},
		{move(from, "/photo/Docsx/a.pdf"), "FILE_FOLDERS"},
		{move(from, "/photo/Docs/Tax/a.exe"), "ending"},
		{move(from, "/photo/Docs/Tax/a?.pdf"), "stored everywhere"},
		{move(from, "/photo/Docs/Tax/2025/LETTER.PDF"), "is taken"},
		{move(from, "/photo/Docs/tax/a.pdf"), "upper and lower case"},
		{move(from, "/photo/Docs/New/2026/a.pdf"), "there is no folder"},
		{move("/photo/Docs/Inbox/gone.pdf", "/photo/Docs/Tax/gone.pdf"), "there is no file"},
		{move("/photo/Docs/Tax", "/photo/Docs/Taxes"), "there is no file"},
		{move(from, "/photo/Docs/Tax/a.pdf", "size", 99), "has changed"},
		{move(from, "/photo/Docs/Tax/a.pdf", "modified", 8), "has changed"},
		{move(from, from), "already in its place"},
		{map[string]any{"moves": []any{}}, "give 1 to"},
	} {
		s.refused("plan_file_move", c.args, c.want)
	}
	same(t, "nothing was touched", library.count("FileStation.Rename:rename")+library.count("FileStation.CopyMove:start"), 0)
}

func TestFileMoveKeepsFilesSafe(t *testing.T) {
	library := docs()
	s := openPhotos(t, library, true)
	const from, to = "/photo/Docs/Inbox/scan.pdf", "/photo/Docs/Tax/a.pdf"

	// The name is taken between the plan and the approval.
	plan := s.plan("plan_file_move", move(from, to))
	library.mu.Lock()
	library.others = append(library.others, to)
	library.mu.Unlock()
	job := s.apply(plan)
	same(t, "stays", []any{job.State, library.others[0]}, []any{"failed", from})

	// Moving fails after the file got its new name.
	library.stuck = true
	job = s.apply(s.plan("plan_file_move", move(from, "/photo/Docs/Tax/b.pdf")))
	same(t, "has its old name again", []any{job.State, library.others[0]}, []any{"failed", from})
}
