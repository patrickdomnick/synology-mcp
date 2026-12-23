package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

const (
	defaultPhotoLimit = 20
	maxPhotoLimit     = 100
	maxFolderLookups  = 20
	// endOfTime is the end of the year 9999. Broken camera clocks do reach 2100.
	endOfTime = int64(253402300799)
)

type searchPhotosInput struct {
	Keyword  string `json:"keyword,omitempty" jsonschema:"Optional word to search for: a place, person, folder or file name"`
	From     string `json:"from,omitempty" jsonschema:"Optional first day taken, YYYY-MM-DD"`
	To       string `json:"to,omitempty" jsonschema:"Optional last day taken, YYYY-MM-DD, inclusive"`
	FolderID int64  `json:"folder_id,omitempty" jsonschema:"Optional folder ID from list_photo_folders: only items directly in it. Not together with keyword"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum number of results (default 20, max 100)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Number of results to skip"`
}

type photoResult struct {
	ID       int64    `json:"id"`
	Filename string   `json:"filename"`
	Type     string   `json:"type"`
	Taken    string   `json:"taken"`
	Place    string   `json:"place,omitempty"`
	People   []string `json:"people,omitempty"`
	FolderID int64    `json:"folder_id"`
	Folder   string   `json:"folder,omitempty"`
}

type searchPhotosOutput struct {
	Photos   []photoResult `json:"photos"`
	Returned int           `json:"returned"`
	More     bool          `json:"more"`
}

type photoFoldersInput struct {
	FolderID int64 `json:"folder_id,omitempty" jsonschema:"Folder ID; leave out for the top level"`
	Offset   int   `json:"offset,omitempty" jsonschema:"Number of folders to skip"`
}

type photoFolder struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type photoFoldersOutput struct {
	Folders []photoFolder `json:"folders"`
	More    bool          `json:"more"`
}

type viewPhotoInput struct {
	ID   int64  `json:"id" jsonschema:"Photo ID from search_photos"`
	Size string `json:"size,omitempty" jsonschema:"small, medium or large (default large)"`
}

func registerPhotoTools(s *mcp.Server, cfg *config.Config, client *dsm.Client, readOnly *mcp.ToolAnnotations) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "search_photos",
		Description: "Search Synology Photos (Shared Space) by keyword, day range or folder. Returns IDs, dates, places and folders, no images. Times are the camera's local time.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in searchPhotosInput) (*mcp.CallToolResult, searchPhotosOutput, error) {
		return handleSearchPhotos(ctx, client, cfg, in)
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_photo_folders",
		Description: "List the folders of Synology Photos (Shared Space), top level or below one folder.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in photoFoldersInput) (*mcp.CallToolResult, photoFoldersOutput, error) {
		return handlePhotoFolders(ctx, client, cfg, in)
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "view_photo",
		Description: "Look at one photo from search_photos as a preview image. For a video it is a still.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in viewPhotoInput) (*mcp.CallToolResult, any, error) {
		res, err := handleViewPhoto(ctx, client, cfg, in)
		return res, nil, err
	})
}

// dayBounds turns days into Photos' time range. Photos stores the camera's local
// time as if it were UTC, so no time zone is applied.
func dayBounds(from, to string) (map[string]any, error) {
	params := map[string]any{}
	var start, end time.Time
	var err error
	if from != "" {
		if start, err = time.Parse(time.DateOnly, from); err != nil {
			return nil, errors.New("from must be a day such as 2024-05-31")
		}
		params["start_time"] = start.Unix()
	}
	if to != "" {
		if end, err = time.Parse(time.DateOnly, to); err != nil {
			return nil, errors.New("to must be a day such as 2024-05-31")
		}
		params["end_time"] = end.Unix() + 24*60*60 - 1
	}
	if from != "" && to != "" && end.Before(start) {
		return nil, errors.New("to is before from")
	}
	// DSM needs both ends of a range.
	if from != "" && to == "" {
		params["end_time"] = endOfTime
	}
	if to != "" && from == "" {
		params["start_time"] = int64(0)
	}
	return params, nil
}

func handleSearchPhotos(ctx context.Context, client *dsm.Client, cfg *config.Config, in searchPhotosInput) (*mcp.CallToolResult, searchPhotosOutput, error) {
	none := searchPhotosOutput{}
	if err := requireClient(client, cfg); err != nil {
		return nil, none, err
	}
	keyword := strings.TrimSpace(in.Keyword)
	if keyword != "" && in.FolderID != 0 {
		return nil, none, errors.New("use either keyword or folder_id")
	}
	params, err := dayBounds(strings.TrimSpace(in.From), strings.TrimSpace(in.To))
	if err != nil {
		return nil, none, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultPhotoLimit
	}
	limit = min(limit, maxPhotoLimit)
	params["offset"] = max(0, in.Offset)
	params["limit"] = limit + 1 // one more tells whether there are more

	api, method := "SYNO.FotoTeam.Browse.Item", "list"
	if keyword != "" {
		quoted, err := json.Marshal(keyword)
		if err != nil {
			return nil, none, err
		}
		api, method = "SYNO.FotoTeam.Search.Search", "list_item"
		params["keyword"] = string(quoted)
	} else if in.FolderID != 0 {
		params["folder_id"] = in.FolderID
	}
	res, err := client.Call(ctx, api, 0, method, params)
	if err != nil {
		return nil, none, err
	}
	root, _ := res.Data.(map[string]any)
	items := sliceVal(root, "list")
	out := searchPhotosOutput{Photos: []photoResult{}, More: len(items) > limit}
	if out.More {
		items = items[:limit]
	}
	folders := map[int64]string{}
	for _, raw := range items {
		m := mapValAny(raw)
		p := photoResult{
			ID:       int64Val(m, "id"),
			Filename: strVal(m, "filename"),
			Type:     strVal(m, "type"),
			Taken:    time.Unix(int64Val(m, "time"), 0).UTC().Format("2006-01-02 15:04"),
			FolderID: int64Val(m, "folder_id"),
		}
		extra := mapVal(m, "additional")
		p.Place = photoPlace(mapVal(extra, "address"))
		for _, person := range sliceVal(extra, "person") {
			if name := strVal(mapValAny(person), "name"); name != "" {
				p.People = append(p.People, name)
			}
		}
		if _, known := folders[p.FolderID]; !known && len(folders) < maxFolderLookups {
			folders[p.FolderID] = photoFolderName(ctx, client, p.FolderID)
		}
		p.Folder = folders[p.FolderID]
		out.Photos = append(out.Photos, p)
	}
	out.Returned = len(out.Photos)
	return nil, out, nil
}

// photoPlace joins the parts of an address, from the street to the country.
func photoPlace(address map[string]any) string {
	var parts []string
	for _, key := range []string{"landmark", "route", "village", "district", "town", "city", "county", "state", "country"} {
		if v := strVal(address, key); v != "" && !slices.Contains(parts, v) {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ", ")
}

// photoFolderName is a convenience: without it the result still has the folder ID.
func photoFolderName(ctx context.Context, client *dsm.Client, id int64) string {
	res, err := client.Call(ctx, "SYNO.FotoTeam.Browse.Folder", 0, "get", map[string]any{"id": id})
	if err != nil {
		return ""
	}
	root, _ := res.Data.(map[string]any)
	return strVal(mapVal(root, "folder"), "name")
}

func handlePhotoFolders(ctx context.Context, client *dsm.Client, cfg *config.Config, in photoFoldersInput) (*mcp.CallToolResult, photoFoldersOutput, error) {
	none := photoFoldersOutput{}
	if err := requireClient(client, cfg); err != nil {
		return nil, none, err
	}
	id := in.FolderID
	if id == 0 {
		res, err := client.Call(ctx, "SYNO.FotoTeam.Browse.Folder", 0, "get", map[string]any{"id": 0})
		if err != nil {
			return nil, none, err
		}
		root, _ := res.Data.(map[string]any)
		if id = int64Val(mapVal(root, "folder"), "id"); id == 0 {
			return nil, none, errors.New("Synology Photos returned no top folder; is Shared Space turned on?")
		}
	}
	const limit = 200
	res, err := client.Call(ctx, "SYNO.FotoTeam.Browse.Folder", 0, "list",
		map[string]any{"id": id, "offset": max(0, in.Offset), "limit": limit})
	if err != nil {
		return nil, none, err
	}
	root, _ := res.Data.(map[string]any)
	list := sliceVal(root, "list")
	out := photoFoldersOutput{Folders: []photoFolder{}, More: len(list) == limit}
	for _, raw := range list {
		m := mapValAny(raw)
		out.Folders = append(out.Folders, photoFolder{ID: int64Val(m, "id"), Name: strVal(m, "name")})
	}
	return nil, out, nil
}

func handleViewPhoto(ctx context.Context, client *dsm.Client, cfg *config.Config, in viewPhotoInput) (*mcp.CallToolResult, error) {
	if err := requireClient(client, cfg); err != nil {
		return nil, err
	}
	if in.ID <= 0 {
		return nil, errors.New("id is required, see search_photos")
	}
	sizes, ok := map[string][]string{
		"": {"xl", "m", "sm"}, "large": {"xl", "m", "sm"}, "medium": {"m", "sm", "xl"}, "small": {"sm", "m", "xl"},
	}[in.Size]
	if !ok {
		return nil, errors.New("size must be small, medium or large")
	}
	res, err := client.Call(ctx, "SYNO.FotoTeam.Browse.Item", 0, "get", map[string]any{"id": []int64{in.ID}})
	if err != nil {
		return nil, err
	}
	root, _ := res.Data.(map[string]any)
	list := sliceVal(root, "list")
	if len(list) == 0 {
		return nil, fmt.Errorf("no photo with ID %d", in.ID)
	}
	item := mapValAny(list[0])
	thumb := mapVal(mapVal(item, "additional"), "thumbnail")
	i := slices.IndexFunc(sizes, func(size string) bool { return strVal(thumb, size) == "ready" })
	if i < 0 {
		return nil, errors.New("Synology Photos has no preview of this photo yet; it is still processing it")
	}
	img, mime, err := client.PhotoPreview(ctx, int64Val(thumb, "unit_id"), strVal(thumb, "cache_key"), sizes[i])
	if err != nil {
		return nil, err
	}
	caption := fmt.Sprintf("%s, taken %s", strVal(item, "filename"),
		time.Unix(int64Val(item, "time"), 0).UTC().Format("2006-01-02 15:04"))
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: caption},
		&mcp.ImageContent{Data: img, MIMEType: mime},
	}}, nil
}

type planPhotoDateInput struct {
	IDs      []int64 `json:"ids,omitempty" jsonschema:"Photo IDs from search_photos. Leave out to choose by from, to and folder_id"`
	From     string  `json:"from,omitempty" jsonschema:"Choose items by their current date: first day, YYYY-MM-DD"`
	To       string  `json:"to,omitempty" jsonschema:"Choose items by their current date: last day, YYYY-MM-DD, inclusive"`
	FolderID int64   `json:"folder_id,omitempty" jsonschema:"With from or to: only items directly in this folder"`
	Date     string  `json:"date" jsonschema:"The new date taken, YYYY-MM-DD or YYYY-MM-DD HH:MM in the camera's local time (12:00 if there is no time). All chosen items get the same one"`
}

func registerPhotoWriteTools(s *mcp.Server, cfg *config.Config, client *dsm.Client, planOnly *mcp.ToolAnnotations) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "plan_photo_date",
		Description: "Stage a new date taken for photos and videos in Synology Photos (Shared Space), chosen by ID or by their current date. Changes nothing: it returns a plan_id with the number of items, their folders and old dates, for user approval before calling apply_write.",
		Annotations: planOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in planPhotoDateInput) (*mcp.CallToolResult, planWriteOutput, error) {
		return handlePlanPhotoDate(ctx, client, cfg, in)
	})
}

// newPhotoDate reads the wanted date. Photos stores local time as if it were UTC.
func newPhotoDate(text string, now time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	at, err := time.Parse("2006-01-02 15:04", text)
	if err != nil {
		if at, err = time.Parse(time.DateOnly, text); err != nil {
			return time.Time{}, errors.New("date must look like 2024-05-31 or 2024-05-31 18:30")
		}
		at = at.Add(12 * time.Hour)
	}
	if at.Year() < 1970 {
		return time.Time{}, errors.New("date must not be before 1970")
	}
	// A day of tolerance covers every time zone.
	if at.After(now.UTC().Add(24 * time.Hour)) {
		return time.Time{}, errors.New("date is in the future")
	}
	return at, nil
}

// photosForDate finds the items to change: exactly the given IDs, or all in a range.
func photosForDate(ctx context.Context, client *dsm.Client, in planPhotoDateInput) ([]any, error) {
	list := func(method string, params map[string]any) ([]any, error) {
		params["additional"] = "[]"
		res, err := client.Call(ctx, "SYNO.FotoTeam.Browse.Item", 0, method, params)
		if err != nil {
			return nil, err
		}
		root, _ := res.Data.(map[string]any)
		return sliceVal(root, "list"), nil
	}
	from, to := strings.TrimSpace(in.From), strings.TrimSpace(in.To)
	if len(in.IDs) > 0 {
		if from != "" || to != "" || in.FolderID != 0 {
			return nil, errors.New("use either ids, or from, to and folder_id")
		}
		ids := slices.Clone(in.IDs)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(ids) > dsm.MaxPhotoDateItems {
			return nil, fmt.Errorf("at most %d photos at once", dsm.MaxPhotoDateItems)
		}
		items, err := list("get", map[string]any{"id": ids})
		if err != nil {
			return nil, err
		}
		if len(items) != len(ids) {
			return nil, fmt.Errorf("found only %d of %d photos, check the IDs with search_photos", len(items), len(ids))
		}
		return items, nil
	}
	if from == "" && to == "" {
		return nil, errors.New("choose the photos with ids, or with from or to")
	}
	params, err := dayBounds(from, to)
	if err != nil {
		return nil, err
	}
	if in.FolderID != 0 {
		params["folder_id"] = in.FolderID
	}
	params["offset"] = 0
	params["limit"] = dsm.MaxPhotoDateItems
	items, err := list("list", params)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, errors.New("no photos in this range")
	}
	if len(items) == dsm.MaxPhotoDateItems {
		return nil, fmt.Errorf("%d photos or more in this range, choose fewer at once", dsm.MaxPhotoDateItems)
	}
	return items, nil
}

func handlePlanPhotoDate(ctx context.Context, client *dsm.Client, cfg *config.Config, in planPhotoDateInput) (*mcp.CallToolResult, planWriteOutput, error) {
	none := planWriteOutput{}
	if err := requireClient(client, cfg); err != nil {
		return nil, none, err
	}
	at, err := newPhotoDate(in.Date, time.Now())
	if err != nil {
		return nil, none, err
	}
	items, err := photosForDate(ctx, client, in)
	if err != nil {
		return nil, none, err
	}
	var ids []int64
	folderCount, oldDates := map[int64]int{}, map[string]int{}
	for _, raw := range items {
		m := mapValAny(raw)
		id := int64Val(m, "id")
		if id <= 0 {
			return nil, none, errors.New("Synology Photos returned an item without an ID")
		}
		ids = append(ids, id)
		folderCount[int64Val(m, "folder_id")]++
		oldDates[time.Unix(int64Val(m, "time"), 0).UTC().Format("2006-01-02 15:04")]++
	}
	folders := map[string]int{}
	for id, n := range folderCount {
		name := ""
		if len(folders) < maxFolderLookups {
			name = photoFolderName(ctx, client, id)
		}
		if name == "" {
			name = fmt.Sprintf("folder %d", id)
		}
		folders[name] += n
	}
	date := at.Format("2006-01-02 15:04")
	summary := fmt.Sprintf("Set the date of %d photos and videos in %d folders to %s in Synology Photos", len(ids), len(folderCount), date)
	wp, err := client.PlanPhotoDate(ids, at.Unix(), summary, map[string]any{
		"new_date": date, "items": len(ids), "old_dates": oldDates, "folders": folders,
	})
	if err != nil {
		return nil, none, err
	}
	return nil, planWriteOutput{
		Plan:     wp,
		NextStep: "Show the user the number of items, the folders, the old dates and the new one, and obtain explicit approval before calling apply_write with this plan_id.",
	}, nil
}
