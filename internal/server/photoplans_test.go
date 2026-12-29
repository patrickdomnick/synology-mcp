package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

// fakePhotos, if set, answers the photo and File Station requests of the mock DSM.
var fakePhotos *fakeLibrary

type fakeFile struct {
	libItem
	content string
}

// fakeLibrary is a small photo library with files, a recycle bin and albums.
type fakeLibrary struct {
	mu        sync.Mutex
	folders   map[int64]string
	files     []fakeFile
	bin       []string
	noBin     bool
	hang      bool
	stuck     bool // File Station can't move
	calls     []string
	forms     []url.Values
	tags      []string
	tagged    []string
	others    []string // files that Photos does not show
	albums    map[int64]string
	albumItem []int64
	shares    []string
}

func (f *fakeLibrary) path(i fakeFile) string {
	return "/photo" + strings.TrimSuffix(f.folders[i.FolderID], "/") + "/" + i.Filename
}

func (f *fakeLibrary) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, file := range f.files {
		out = append(out, strings.TrimPrefix(f.path(file), "/photo"))
	}
	slices.Sort(out)
	return out
}

func (f *fakeLibrary) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (f *fakeLibrary) answer(w http.ResponseWriter, form url.Values) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	api, method := form.Get("api"), form.Get("method")
	if !strings.Contains(api, "Foto") && !strings.Contains(api, "FileStation") {
		return false
	}
	call := strings.TrimPrefix(api, "SYNO.") + ":" + method
	f.calls, f.forms = append(f.calls, call), append(f.forms, form)
	read := func(name string, out any) {
		if v := form.Get(name); v != "" {
			if err := json.Unmarshal([]byte(v), out); err != nil {
				panic(fmt.Sprintf("%s: %s is not JSON: %s", call, name, v))
			}
		}
	}
	reply := func(data any) bool {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
		return true
	}
	fail := func(code int) bool {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": code}})
		return true
	}
	var offset, limit int
	var ids []int64
	read("offset", &offset)
	read("limit", &limit)
	switch call {
	case "FotoTeam.Browse.Item:list":
		var folder, start, end int64
		read("folder_id", &folder)
		read("start_time", &start)
		read("end_time", &end)
		list := []libItem{}
		for _, file := range f.files {
			if (folder == 0 || file.FolderID == folder) && (end == 0 || file.Time >= start && file.Time <= end) {
				list = append(list, file.libItem)
			}
		}
		return reply(map[string]any{"list": list[min(offset, len(list)):min(offset+limit, len(list))]})
	case "FotoTeam.Browse.Item:get":
		read("id", &ids)
		list := []libItem{}
		for _, file := range f.files {
			if slices.Contains(ids, file.ID) {
				list = append(list, file.libItem)
			}
		}
		return reply(map[string]any{"list": list})
	case "FotoTeam.Browse.Item:set":
		read("id", &ids)
		for i := range f.files {
			if slices.Contains(ids, f.files[i].ID) {
				if form.Has("time") {
					read("time", &f.files[i].Time)
				}
				var shift int64
				read("shift_time", &shift)
				f.files[i].Time += shift
			}
		}
		return reply(map[string]any{"error_list": []any{}})
	case "FotoTeam.Browse.Item:add_tag", "FotoTeam.Browse.Item:remove_tag":
		read("id", &ids)
		f.tagged = append(f.tagged, fmt.Sprint(form.Get("tag"), ids))
		return reply(map[string]any{"error_list": []any{map[string]any{"id": 1}}})
	case "FotoTeam.Browse.GeneralTag:list":
		return reply(map[string]any{"list": []any{map[string]any{"id": 1, "name": "Trip"}}})
	case "FotoTeam.Browse.GeneralTag:create":
		f.tags = append(f.tags, form.Get("name"))
		return reply(map[string]any{"tag": map[string]any{"id": 2}})
	case "FotoTeam.Browse.Folder:get":
		var id int64
		read("id", &id)
		if id == 0 {
			id = 1
		}
		if name := f.folders[id]; name != "" {
			return reply(map[string]any{"folder": map[string]any{"id": id, "name": name}})
		}
		return fail(120)
	case "FotoTeam.Browse.Folder:list":
		var id int64
		read("id", &id)
		list := []any{}
		for sub, name := range f.folders {
			if name != "/" && path.Dir(name) == f.folders[id] {
				list = append(list, map[string]any{"id": sub, "name": name})
			}
		}
		return reply(map[string]any{"list": list})
	case "FotoTeam.Browse.Folder:create":
		var target int64
		var name string
		read("target_id", &target)
		read("name", &name)
		id := int64(99)
		for f.folders[id] != "" {
			id++
		}
		f.folders[id] = path.Join(f.folders[target], name)
		return reply(map[string]any{"folder": map[string]any{"id": id}})
	case "FotoTeam.Browse.Person:list":
		return reply(map[string]any{"list": []any{}})
	case "FotoTeam.Browse.Person:merge", "Foto.Browse.Album:set_name", "Foto.Browse.Album:delete":
		return reply(map[string]any{})
	case "FotoTeam.BackgroundTask.File:delete":
		var folders []int64
		read("folder_id", &folders)
		for _, id := range folders {
			gone := f.folders[id]
			if !f.noBin {
				f.bin = append(f.bin, "/photo/#recycle"+gone)
			}
			maps.DeleteFunc(f.folders, func(_ int64, name string) bool { return under(name, []string{gone}) >= 0 })
			f.others = slices.DeleteFunc(f.others, func(name string) bool { return under(name, []string{"/photo" + gone}) >= 0 })
		}
		read("item_id", &ids)
		f.files = slices.DeleteFunc(f.files, func(file fakeFile) bool {
			if !slices.Contains(ids, file.ID) {
				return false
			}
			if !f.noBin {
				f.bin = append(f.bin, strings.Replace(f.path(file), "/photo", "/photo/#recycle", 1))
			}
			return true
		})
		return reply(map[string]any{"task_info": map[string]any{"id": 7}})
	case "FotoTeam.BackgroundTask.File:move":
		var target int64
		read("item_id", &ids)
		read("target_folder_id", &target)
		for i := range f.files {
			if slices.Contains(ids, f.files[i].ID) {
				f.files[i].FolderID = target
			}
		}
		return reply(map[string]any{"task_info": map[string]any{"id": 7}})
	case "Foto.BackgroundTask.Info:get_status":
		status := "done"
		if f.hang {
			status = "processing"
		}
		return reply(map[string]any{"list": []any{map[string]any{"status": status, "error": 0, "skip": 0}}})
	case "FileStation.MD5:start":
		var file string
		read("file_path", &file)
		return reply(map[string]any{"taskid": file})
	case "FileStation.MD5:status":
		var file string
		read("taskid", &file)
		for _, have := range f.files {
			if f.path(have) == file {
				return reply(map[string]any{"finished": true, "md5": fmt.Sprintf("%032x", have.content)})
			}
		}
		return fail(599)
	case "FileStation.CopyMove:start":
		var files []string
		var folder string
		read("path", &files)
		read("dest_folder_path", &folder)
		if form.Get("remove_src") != "true" || form.Has("overwrite") {
			return fail(400)
		}
		if f.stuck {
			return fail(1002)
		}
		for i, name := range f.others {
			if name == files[0] {
				f.others[i] = folder + "/" + path.Base(name)
			}
		}
		return reply(map[string]any{"taskid": "move"})
	case "FileStation.Rename:rename":
		var files, names []string
		read("path", &files)
		read("name", &names)
		for i, name := range f.others {
			if name == files[0] {
				f.others[i] = path.Dir(name) + "/" + names[0]
			}
		}
		return reply(map[string]any{})
	case "FileStation.CreateFolder:create":
		var dirs, names []string
		read("folder_path", &dirs)
		read("name", &names)
		f.folders[int64(len(f.folders)+50)] = strings.TrimPrefix(dirs[0], "/photo") + "/" + names[0]
		return reply(map[string]any{})
	case "FileStation.CopyMove:status":
		return reply(map[string]any{"finished": true})
	case "FileStation.List:list":
		var dir string
		read("folder_path", &dir)
		list := []any{}
		for _, name := range f.folders {
			if name != "/" && path.Dir("/photo"+name) == dir {
				list = append(list, map[string]any{"name": path.Base(name), "isdir": true})
			}
		}
		for _, file := range f.files {
			if path.Dir(f.path(file)) == dir {
				list = append(list, map[string]any{"name": file.Filename, "isdir": false})
			}
		}
		for _, name := range f.others {
			if path.Dir(name) == dir {
				list = append(list, map[string]any{"name": path.Base(name), "isdir": false})
			}
		}
		return reply(map[string]any{"files": list[min(offset, len(list)):min(offset+limit, len(list))]})
	case "FileStation.List:getinfo":
		var files []string
		read("path", &files)
		if slices.Contains(f.bin, files[0]) || slices.Contains(f.others, files[0]) || slices.ContainsFunc(f.files, func(i fakeFile) bool { return f.path(i) == files[0] }) {
			return reply(map[string]any{"files": []any{map[string]any{"path": files[0], "isdir": false, "additional": map[string]any{"size": 100, "time": map[string]any{"mtime": 7}}}}})
		}
		for _, name := range f.folders {
			if "/photo"+name == files[0] {
				return reply(map[string]any{"files": []any{map[string]any{"path": files[0], "isdir": true}}})
			}
		}
		return reply(map[string]any{"files": []any{map[string]any{"path": files[0], "code": 408}}})
	case "Foto.Browse.Album:list":
		list := []any{}
		for id, name := range f.albums {
			list = append(list, map[string]any{"id": id, "name": name, "item_count": len(f.albumItem), "passphrase": "must-not-leak"})
		}
		return reply(map[string]any{"list": list})
	case "Foto.Browse.NormalAlbum:create":
		var name string
		read("name", &name)
		f.albums[3] = name
		return reply(map[string]any{"album": map[string]any{"id": 3}})
	case "Foto.Browse.NormalAlbum:add_item":
		read("item", &ids)
		f.albumItem = append(f.albumItem, ids...)
		return reply(map[string]any{"error_list": []any{}})
	case "Foto.Sharing.Misc:list_user_group":
		return reply(map[string]any{"list": []any{map[string]any{"id": 1026, "name": "alex", "type": "user"}, map[string]any{"id": 100, "name": "users", "type": "group"}}})
	case "Foto.Sharing.Passphrase:set_shared":
		return reply(map[string]any{"passphrase": "must-not-leak"})
	case "Foto.Sharing.Passphrase:update":
		f.shares = append(f.shares, form.Get("permission"))
		return reply(map[string]any{})
	}
	return fail(103)
}

func item(id, folder int64, name string, size, at int64, content string) fakeFile {
	return fakeFile{libItem{ID: id, FolderID: folder, Filename: name, Size: size, Time: at, Type: "photo"}, content}
}

func sampleLibrary() *fakeLibrary {
	const summer, far = 1183377600, 4133894400 // 2007-07-02 12:00, 2100-12-31
	return &fakeLibrary{
		albums:  map[int64]string{},
		folders: map[int64]string{1: "/", 2: "/Family", 3: "/Family/Lake", 4: "/Old", 5: "/Old/Lake", 6: "/Phone"},
		files: []fakeFile{
			item(1, 3, "a.jpg", 100_000, summer, "A"), item(2, 5, "a.jpg", 100_000, summer, "A"), item(3, 6, "renamed.jpg", 100_000, summer, "A"),
			item(4, 3, "b.jpg", 200_000, summer+9, "B"), item(5, 5, "b.jpg", 200_000, summer+9, "not B"),
			item(6, 5, "only.jpg", 300_000, summer+20, "C"), item(7, 5, "size.jpg", 200_000, summer+99, "D"),
			item(8, 4, "clock.jpg", 5_000, far, "E"), item(9, 5, "clock2.jpg", 6_000, far, "F"),
		},
	}
}

type photoSession struct {
	t       *testing.T
	session *mcp.ClientSession
	client  *dsm.Client
}

func openPhotos(t *testing.T, library *fakeLibrary, writes bool) photoSession {
	t.Helper()
	fakePhotos, taskPoll = library, time.Millisecond
	ts, dsmClient := testServerWithMockDSM(t, writes)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: withToken{}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		fakePhotos = nil
	})
	return photoSession{t, session, dsmClient}
}

func (s photoSession) call(tool string, args map[string]any, out any) {
	s.t.Helper()
	res, err := s.session.CallTool(s.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		s.t.Fatalf("%s: %v", tool, err)
	}
	decodeStructured(s.t, res, out)
}

func (s photoSession) refused(tool string, args map[string]any, want string) {
	s.t.Helper()
	res, err := s.session.CallTool(s.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		if !strings.Contains(err.Error(), want) {
			s.t.Errorf("%s %v: want an error with %q, got %v", tool, args, want, err)
		}
		return
	}
	if text, _ := res.Content[0].(*mcp.TextContent); !res.IsError || text == nil || !strings.Contains(text.Text, want) {
		s.t.Errorf("%s %v: want an error with %q, got %+v", tool, args, want, res.Content[0])
	}
}

func (s photoSession) plan(tool string, args map[string]any) dsm.WritePlan {
	s.t.Helper()
	var out planWriteOutput
	s.call(tool, args, &out)
	return out.Plan
}

func (s photoSession) apply(plan dsm.WritePlan) dsm.PhotoJobStatus {
	s.t.Helper()
	var out struct {
		Data dsm.PhotoJobStatus `json:"data"`
	}
	s.call("apply_write", map[string]any{"plan_id": plan.PlanID}, &out)
	return out.Data
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s: got %s, want %s", what, g, w)
	}
}

func TestAnalyzePhotos(t *testing.T) {
	s := openPhotos(t, sampleLibrary(), false)
	var out analyzePhotosOutput
	s.call("analyze_photos", map[string]any{"depth": 1}, &out)
	same(t, "items", out.Items, 9)
	same(t, "future", out.Future.Count, 2)
	same(t, "tiny", out.Tiny.Count, 2)
	same(t, "groups", out.Groups, 2)
	same(t, "extra copies", []any{out.Duplicates.Count, out.Duplicates.Bytes}, []any{3, 400_000})
	same(t, "pairs", out.FolderPairs[0], folderPair{"/Family", "/Old", 2, 2, 2})

	var people photoPeopleOutput
	s.call("list_photo_people", nil, &people)
	if people.Hint == "" {
		t.Error("no hint that face recognition may be off")
	}
	s.refused("plan_photo_change", map[string]any{"action": "delete", "ids": []int{1}}, "unknown tool")
}

func TestRemoveDuplicates(t *testing.T) {
	library := sampleLibrary()
	s := openPhotos(t, library, true)
	before := library.names()
	plan := s.plan("plan_remove_duplicates", map[string]any{"prefer": []string{"/Phone", "Family/"}})
	same(t, "planning deletes nothing", library.names(), before)
	if !strings.Contains(plan.Summary, "Delete 3 extra copies") || !plan.Destructive || plan.RiskNote == "" || time.Until(plan.ExpiresAt) < 20*time.Minute {
		t.Errorf("unexpected plan: %+v", plan)
	}
	job := s.apply(plan)
	same(t, "state", []any{job.State, job.Done, job.Error}, []any{"done", 3, ""})
	same(t, "notes", job.Notes, map[string]int{"deleted": 2, "kept, the content is different": 1})
	same(t, "files", library.names(), []string{"/Family/Lake/b.jpg", "/Old/Lake/b.jpg", "/Old/Lake/clock2.jpg", "/Old/Lake/only.jpg", "/Old/Lake/size.jpg", "/Old/clock.jpg", "/Phone/renamed.jpg"})
	s.refused("apply_write", map[string]any{"plan_id": plan.PlanID}, "not found or already applied")

	// Only copies under the given folder go, and another one stays.
	library = sampleLibrary()
	fakePhotos = library
	s = openPhotos(t, library, true)
	s.apply(s.plan("plan_remove_duplicates", map[string]any{"only_under": []string{"/Old"}, "prefer": []string{"/Old"}, "limit": 1}))
	same(t, "bin", library.bin, []string{"/photo/#recycle/Old/Lake/a.jpg"})
	s.refused("plan_remove_duplicates", map[string]any{"prefer": []string{"/Fam"}}, "no duplicates in or below")
}

func TestDuplicateKeeperVanished(t *testing.T) {
	library := sampleLibrary()
	s := openPhotos(t, library, true)
	plan := s.plan("plan_remove_duplicates", map[string]any{"prefer": []string{"/Phone"}})
	library.mu.Lock()
	library.files = slices.DeleteFunc(library.files, func(f fakeFile) bool { return f.ID == 3 }) // the copy to keep
	library.mu.Unlock()
	job := s.apply(plan)
	same(t, "nothing deleted", []any{len(library.bin), job.Notes["kept, could not be compared"]}, []any{0, 2})
}

func TestDeleteStopsWithoutRecycleBin(t *testing.T) {
	library := sampleLibrary()
	library.noBin = true
	s := openPhotos(t, library, true)
	job := s.apply(s.plan("plan_photo_change", map[string]any{"action": "delete", "folder_id": 5}))
	if job.State != "failed" || !strings.Contains(job.Error, "stopped after one file") || len(library.files) != 8 {
		t.Errorf("must stop after one file: %+v, %d files left", job, len(library.files))
	}
}

func TestPhotoChanges(t *testing.T) {
	library := sampleLibrary()
	s := openPhotos(t, library, true)
	plan := s.plan("plan_photo_change", map[string]any{"action": "set_date", "from": "2100-01-01", "date": "2007-07-02"})
	if !strings.Contains(plan.Summary, "2007-07-02 12:00 for 2 photos") {
		t.Errorf("unexpected summary: %s", plan.Summary)
	}
	same(t, "old dates", plan.Params["dates_now"], map[string]int{"2100-12-31": 2})
	s.apply(plan)
	same(t, "new date", []int64{library.files[7].Time, library.files[8].Time, library.files[0].Time}, []int64{1183377600, 1183377600, 1183377600})

	s.apply(s.plan("plan_photo_change", map[string]any{"action": "shift_date", "ids": []int{1}, "shift_minutes": -60}))
	same(t, "shifted", library.files[0].Time, 1183377600-3600)

	s.apply(s.plan("plan_photo_change", map[string]any{"action": "move", "folder_id": 4, "subfolders": true, "target_folder_id": 2}))
	if names := library.names(); len(names) != 9 || slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, "/Old") }) {
		t.Errorf("move left files behind: %v", names)
	}

	job := s.apply(s.plan("plan_photo_change", map[string]any{"action": "add_tags", "ids": []int{1, 2}, "tags": []string{"trip", "New"}}))
	same(t, "created tags", library.tags, []string{`"New"`})
	same(t, "refused items are reported", job.Notes, map[string]int{"refused by Synology Photos": 1})
	job = s.apply(s.plan("plan_photo_change", map[string]any{"action": "remove_tags", "ids": []int{1}, "tags": []string{"nope"}}))
	if job.State != "failed" || !strings.Contains(job.Error, "no tag") {
		t.Errorf("unknown tag: %+v", job)
	}

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "delete"}, "choose the photos"},
		{map[string]any{"action": "delete", "ids": []int{1}, "folder_id": 4}, "use either ids"},
		{map[string]any{"action": "delete", "ids": []int{77}}, "found only 0 of 1"},
		{map[string]any{"action": "delete", "subfolders": true, "from": "2000-01-01"}, "needs a folder_id"},
		{map[string]any{"action": "set_date", "ids": []int{1}, "date": "2.7.2007"}, "date must look like"},
		{map[string]any{"action": "set_date", "ids": []int{1}, "date": "2100-01-01"}, "in the future"},
		{map[string]any{"action": "shift_date", "ids": []int{1}, "shift_minutes": 99999999}, "in the future"},
		{map[string]any{"action": "set_rating", "ids": []int{1}, "rating": 6}, "rating from 0 to 5"},
		{map[string]any{"action": "move", "ids": []int{1}}, "target_folder_id"},
		{map[string]any{"action": "explode", "ids": []int{1}}, "action must be"},
	} {
		s.refused("plan_photo_change", c.args, c.want)
	}
	// The DSM methods behind the photo tools can do more, so plan_write stays closed.
	s.refused("plan_write", map[string]any{"api": "SYNO.FotoTeam.BackgroundTask.File", "method": "delete"}, "not in the write allowlist")
}

func TestPhotoAlbumsFoldersPeople(t *testing.T) {
	library := sampleLibrary()
	s := openPhotos(t, library, true)
	plan := s.plan("plan_photo_album", map[string]any{"action": "create", "name": "Lake", "folder_id": 3, "share_with": "Alex"})
	if !strings.Contains(plan.Summary, `"Lake" with 2 photos, shared with Alex only (download)`) {
		t.Errorf("unexpected summary: %s", plan.Summary)
	}
	job := s.apply(plan)
	same(t, "album", []any{job.State, job.Result["album_id"], library.albumItem}, []any{"done", 3, []int{1, 4}})
	same(t, "share", library.shares, []string{`[{"action":"update","member":{"id":1026,"type":"user"},"role":"download"}]`})
	var raw map[string]any
	s.call("list_photo_albums", nil, &raw)
	if text := fmt.Sprint(raw, job); strings.Contains(text, "must-not-leak") || !strings.Contains(text, "Lake") {
		t.Errorf("the album list must not show the share link: %s", text)
	}
	s.refused("plan_photo_album", map[string]any{"action": "create", "name": "x", "ids": []int{1}, "share_with": "users"}, `no DSM user "users"`)
	s.refused("plan_photo_album", map[string]any{"action": "delete", "album_id": 9}, "no album with this")
	s.apply(s.plan("plan_photo_album", map[string]any{"action": "delete", "album_id": 3}))
	same(t, "photos stay", len(library.files), 9)

	job = s.apply(s.plan("plan_photo_folder", map[string]any{"action": "create", "folder_id": 2, "name": "New"}))
	same(t, "folder", job.Result["folder_id"], 99)
	s.refused("plan_photo_folder", map[string]any{"action": "move", "folder_id": 2, "target_folder_id": 3}, "into itself")
	s.refused("plan_photo_folder", map[string]any{"action": "rename", "folder_id": 1, "name": "x"}, "stays as it is")
	s.refused("plan_photo_folder", map[string]any{"action": "create", "folder_id": 1, "name": "../x"}, "no slashes")

	s.apply(s.plan("plan_photo_people", map[string]any{"action": "merge", "person_ids": []int{5, 6}, "name": "Alex"}))
	same(t, "merged", library.count("FotoTeam.Browse.Person:merge"), 1)
	s.refused("plan_photo_people", map[string]any{"action": "merge", "person_ids": []int{5}, "name": "Alex"}, "at least two")
}

func TestPhotoJobStop(t *testing.T) {
	library := sampleLibrary()
	library.hang = true
	s := openPhotos(t, library, true)
	s.refused("photo_job", nil, "no photo job")
	first := s.plan("plan_photo_change", map[string]any{"action": "move", "ids": []int{1}, "target_folder_id": 2})
	second := s.plan("plan_photo_change", map[string]any{"action": "delete", "ids": []int{2}})
	started := make(chan struct{})
	go func() {
		defer close(started)
		_, _ = s.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "apply_write", Arguments: map[string]any{"plan_id": first.PlanID}})
	}()
	for library.count("Foto.BackgroundTask.Info:get_status") == 0 {
		time.Sleep(time.Millisecond)
	}
	s.refused("apply_write", map[string]any{"plan_id": second.PlanID}, "still running")
	var status dsm.PhotoJobStatus
	s.call("photo_job", map[string]any{"stop": true}, &status)
	same(t, "state", status.State, "stopped")
	<-started
	same(t, "nothing deleted", len(library.files), 9)
}
