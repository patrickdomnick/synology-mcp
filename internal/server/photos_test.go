package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A JPEG header is enough: the client looks at the first bytes.
var testJPEG = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00example")

// mockPhotos answers like Synology Photos. It returns true if it wrote the answer itself.
func mockPhotos(w http.ResponseWriter, form url.Values, call string, data *any) bool {
	item := func(id int, folder int) map[string]any {
		return map[string]any{
			"id": id, "filename": "IMG_0001.jpg", "type": "photo", "folder_id": folder, "time": 1717151400,
			"additional": map[string]any{
				"address":   map[string]any{"country": "Exampleland", "city": "Sampletown", "district": "Sampletown"},
				"person":    []any{map[string]any{"id": 1, "name": "Alex"}, map[string]any{"id": 2, "name": ""}},
				"thumbnail": map[string]any{"unit_id": id + 100, "cache_key": "7_1", "xl": "broken", "m": "ready", "sm": "ready"},
			},
		}
	}
	fail := func(code int) bool {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"code": code}})
		return true
	}
	switch call {
	case "SYNO.FotoTeam.Search.Search:list_item":
		if form.Get("keyword") != `"Sample \"Town\""` || form.Get("start_time") != "1717113600" || form.Get("end_time") != "1717199999" {
			return fail(120)
		}
		*data = map[string]any{"list": []any{item(1, 5), item(2, 5), item(3, 5)}}
	case "SYNO.FotoTeam.Browse.Item:list":
		if form.Get("folder_id") != "5" {
			return fail(120)
		}
		*data = map[string]any{"list": []any{item(1, 5)}}
	case "SYNO.FotoTeam.Browse.Item:get":
		if form.Get("id") != "[7]" {
			*data = map[string]any{"list": []any{}}
			return false
		}
		*data = map[string]any{"list": []any{item(7, 5)}}
	case "SYNO.FotoTeam.Browse.Folder:get":
		if form.Get("id") == "0" {
			*data = map[string]any{"folder": map[string]any{"id": 1, "name": "/"}}
		} else {
			*data = map[string]any{"folder": map[string]any{"id": 5, "name": "/Trips/Sampletown"}}
		}
	case "SYNO.FotoTeam.Browse.Folder:list":
		if form.Get("id") != "1" {
			return fail(120)
		}
		*data = map[string]any{"list": []any{map[string]any{"id": 5, "name": "/Trips"}}}
	case "SYNO.FotoTeam.Thumbnail:get":
		if form.Get("id") != "107" || form.Get("cache_key") != `"7_1"` || form.Get("size") != `"m"` || form.Get("_sid") == "" {
			return fail(120)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(testJPEG)
		return true
	}
	return false
}

func TestPhotoTools(t *testing.T) {
	ts, dsmClient := testServerWithMockDSM(t, false)
	defer func() { _ = dsmClient.Close(t.Context()) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: withToken{}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(tool string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return res
	}

	var found searchPhotosOutput
	decodeStructured(t, call("search_photos", map[string]any{"keyword": `Sample "Town"`, "from": "2024-05-31", "to": "2024-05-31", "limit": 2}), &found)
	if found.Returned != 2 || !found.More {
		t.Fatalf("want 2 results and more, got %+v", found)
	}
	p := found.Photos[0]
	if p.Taken != "2024-05-31 10:30" || p.Place != "Sampletown, Exampleland" || p.Folder != "/Trips/Sampletown" || len(p.People) != 1 {
		t.Errorf("unexpected photo: %+v", p)
	}

	var inFolder searchPhotosOutput
	decodeStructured(t, call("search_photos", map[string]any{"folder_id": 5}), &inFolder)
	if inFolder.Returned != 1 || inFolder.More {
		t.Errorf("unexpected folder result: %+v", inFolder)
	}

	var folders photoFoldersOutput
	decodeStructured(t, call("list_photo_folders", nil), &folders)
	if len(folders.Folders) != 1 || folders.Folders[0].ID != 5 {
		t.Errorf("unexpected folders: %+v", folders)
	}

	view := call("view_photo", map[string]any{"id": 7})
	if view.IsError || len(view.Content) != 2 {
		t.Fatalf("unexpected view_photo result: %+v", view)
	}
	if img, ok := view.Content[1].(*mcp.ImageContent); !ok || img.MIMEType != "image/jpeg" || string(img.Data) != string(testJPEG) {
		t.Errorf("view_photo returned no usable image: %+v", view.Content[1])
	}

	for name, c := range map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"bad day":            {"search_photos", map[string]any{"from": "31.05.2024"}, "from must be a day"},
		"reversed":           {"search_photos", map[string]any{"from": "2024-06-01", "to": "2024-05-01"}, "to is before from"},
		"keyword and folder": {"search_photos", map[string]any{"keyword": "x", "folder_id": 5}, "either keyword or folder_id"},
		"unknown photo":      {"view_photo", map[string]any{"id": 8}, "no photo with ID 8"},
		"bad size":           {"view_photo", map[string]any{"id": 7, "size": "huge"}, "size must be"},
	} {
		res := call(c.tool, c.args)
		if text, _ := res.Content[0].(*mcp.TextContent); !res.IsError || text == nil || !strings.Contains(text.Text, c.want) {
			t.Errorf("%s: want an error with %q, got %+v", name, c.want, res)
		}
	}
}
