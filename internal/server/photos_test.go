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

// photoSets collects the changes the mock was asked for.
var photoSets []url.Values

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
	case "SYNO.FotoTeam.Browse.Item:set":
		photoSets = append(photoSets, form)
		refused := []any{}
		if strings.Contains(form.Get("id"), "[7]") {
			refused = append(refused, map[string]any{"id": 7, "code": 641})
		}
		*data = map[string]any{"error_list": refused}
	case "SYNO.FotoTeam.Browse.Item:list":
		if form.Get("start_time") == "4102444800" && form.Get("end_time") == "253402300799" {
			many := []any{}
			for i := range 30 {
				many = append(many, item(i+1, 5))
			}
			*data = map[string]any{"list": many}
			return false
		}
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

func TestPlanPhotoDate(t *testing.T) {
	photoSets = nil
	ts, dsmClient := testServerWithMockDSM(t, true)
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
	wantError := func(name, want string, res *mcp.CallToolResult) {
		t.Helper()
		if text, _ := res.Content[0].(*mcp.TextContent); !res.IsError || text == nil || !strings.Contains(text.Text, want) {
			t.Errorf("%s: want an error with %q, got %+v", name, want, res)
		}
	}

	var planned planWriteOutput
	decodeStructured(t, call("plan_photo_date", map[string]any{"from": "2100-01-01", "date": "2007-07-02"}), &planned)
	if len(photoSets) != 0 {
		t.Fatal("planning must not change anything")
	}
	if !strings.Contains(planned.Plan.Summary, "30 photos") || !strings.Contains(planned.Plan.Summary, "2007-07-02 12:00") || planned.Plan.RiskNote == "" {
		t.Errorf("the plan must say what happens: %+v", planned.Plan)
	}
	if old, _ := planned.Plan.Params["old_dates"].(map[string]any); old["2024-05-31 10:30"] != float64(30) {
		t.Errorf("the plan must list the old dates: %+v", planned.Plan.Params)
	}
	if res := call("apply_write", map[string]any{"plan_id": planned.Plan.PlanID}); res.IsError {
		t.Fatalf("apply failed: %+v", res.Content[0])
	}
	if len(photoSets) != 2 || photoSets[0].Get("time") != "1183377600" || photoSets[1].Get("id") != "[26,27,28,29,30]" {
		t.Errorf("unexpected requests: %v", photoSets)
	}
	wantError("second use", "not found or already applied", call("apply_write", map[string]any{"plan_id": planned.Plan.PlanID}))

	decodeStructured(t, call("plan_photo_date", map[string]any{"ids": []int{7, 7}, "date": "2007-07-02 09:05"}), &planned)
	wantError("refused item", "refused 1 items", call("apply_write", map[string]any{"plan_id": planned.Plan.PlanID}))

	sent := len(photoSets)
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"nothing chosen":   {map[string]any{"date": "2007-07-02"}, "choose the photos"},
		"folder only":      {map[string]any{"folder_id": 5, "date": "2007-07-02"}, "choose the photos"},
		"ids and range":    {map[string]any{"ids": []int{7}, "from": "2100-01-01", "date": "2007-07-02"}, "use either ids"},
		"unknown photo":    {map[string]any{"ids": []int{8}, "date": "2007-07-02"}, "found only 0 of 1"},
		"bad date":         {map[string]any{"ids": []int{7}, "date": "2.7.2007"}, "date must look like"},
		"future":           {map[string]any{"ids": []int{7}, "date": "2100-01-01"}, "in the future"},
		"before the epoch": {map[string]any{"ids": []int{7}, "date": "1969-12-31"}, "before 1970"},
	} {
		wantError(name, c.want, call("plan_photo_date", c.args))
	}
	// The DSM method behind it can change more than dates, so it stays out of plan_write.
	wantError("generic write", "not in the write allowlist", call("plan_write", map[string]any{
		"api": "SYNO.FotoTeam.Browse.Item", "method": "set", "params": map[string]any{"id": "[7]", "description": "x"}}))
	if len(photoSets) != sent {
		t.Error("a refused plan reached DSM")
	}
}
