package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

const (
	fotoItem   = "SYNO.FotoTeam.Browse.Item"
	fotoFolder = "SYNO.FotoTeam.Browse.Folder"

	libraryPage    = 5000
	libraryAge     = 15 * time.Minute
	tinyPhotoBytes = 30_000
	folderWorkers  = 4
)

// libItem is one photo or video of the Shared Space.
type libItem struct {
	ID       int64  `json:"id"`
	Filename string `json:"filename"`
	Size     int64  `json:"filesize"`
	FolderID int64  `json:"folder_id"`
	Time     int64  `json:"time"`
	Type     string `json:"type"`
}

func (i libItem) taken() string { return time.Unix(i.Time, 0).UTC().Format("2006-01-02 15:04") }

type itemList struct {
	List []libItem `json:"list"`
}

// photoLibrary keeps the list of all photos for a while: reading it takes many requests.
type photoLibrary struct {
	client *dsm.Client

	mu      sync.Mutex
	items   []libItem
	read    time.Time
	folders map[int64]string
}

func libraryOf(client *dsm.Client) *photoLibrary {
	return &photoLibrary{client: client, folders: map[int64]string{}}
}

func (l *photoLibrary) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items, l.folders = nil, map[int64]string{}
}

// all returns every item. Callers must not change the slice.
func (l *photoLibrary) all(ctx context.Context) ([]libItem, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.items != nil && time.Since(l.read) < libraryAge {
		return l.items, nil
	}
	items, err := listItems(ctx, l.client, map[string]any{}, 0)
	if err != nil {
		return nil, err
	}
	l.items, l.read = items, time.Now()
	return items, nil
}

// listItems pages through a listing. With most > 0 it fails when there are more.
func listItems(ctx context.Context, client *dsm.Client, params map[string]any, most int) ([]libItem, error) {
	seen, items := map[int64]bool{}, []libItem{}
	for offset := 0; ; offset += libraryPage {
		params["offset"], params["limit"], params["additional"] = offset, libraryPage, []string{}
		var page itemList
		if err := client.PhotoCall(ctx, fotoItem, "list", params, &page); err != nil {
			return nil, err
		}
		for _, item := range page.List {
			// New photos can shift the pages while they are read.
			if !seen[item.ID] {
				seen[item.ID] = true
				items = append(items, item)
			}
		}
		if most > 0 && len(items) > most {
			return nil, fmt.Errorf("more than %d photos, choose fewer at once", most)
		}
		if len(page.List) < libraryPage {
			return items, nil
		}
	}
}

// paths returns the folder paths, such as /Trips/Rome, of the given folder IDs.
func (l *photoLibrary) paths(ctx context.Context, ids []int64) (map[int64]string, error) {
	out, missing := map[int64]string{}, []int64{}
	l.mu.Lock()
	for _, id := range ids {
		if name, ok := l.folders[id]; ok {
			out[id] = name
		} else if _, ok := out[id]; !ok {
			out[id] = ""
			missing = append(missing, id)
		}
	}
	l.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed error
	next := make(chan int64)
	for range min(folderWorkers, len(missing)) {
		wg.Go(func() {
			for id := range next {
				var got struct {
					Folder struct {
						Name string `json:"name"`
					} `json:"folder"`
				}
				err := l.client.PhotoCall(ctx, fotoFolder, "get", map[string]any{"id": id}, &got)
				if err == nil && got.Folder.Name == "" {
					err = fmt.Errorf("folder %d has no name", id)
				}
				mu.Lock()
				if err != nil && failed == nil {
					failed = err
					cancel()
				}
				out[id] = got.Folder.Name
				mu.Unlock()
			}
		})
	}
	for _, id := range missing {
		next <- id
	}
	close(next)
	wg.Wait()
	if failed != nil {
		return nil, failed
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range missing {
		l.folders[id] = out[id]
	}
	return out, nil
}

func folderIDs(items []libItem) []int64 {
	seen, ids := map[int64]bool{}, []int64{}
	for _, item := range items {
		if !seen[item.FolderID] {
			seen[item.FolderID] = true
			ids = append(ids, item.FolderID)
		}
	}
	return ids
}

// duplicateGroups finds items that look like copies of one file: the same size and
// type, and the same file name or the same second taken. That is a strong hint, not a
// proof; nothing is deleted before the contents were compared.
func duplicateGroups(items []libItem) [][]libItem {
	type key struct {
		size int64
		kind string
	}
	bySize := map[key][]libItem{}
	for _, item := range items {
		if item.Size > 0 {
			k := key{item.Size, item.Type}
			bySize[k] = append(bySize[k], item)
		}
	}
	groups := [][]libItem{}
	for _, same := range bySize {
		if len(same) < 2 {
			continue
		}
		slices.SortFunc(same, func(a, b libItem) int { return cmp.Compare(a.ID, b.ID) })
		var clusters [][]libItem
		for _, item := range same {
			i := slices.IndexFunc(clusters, func(c []libItem) bool {
				return strings.EqualFold(c[0].Filename, item.Filename) || c[0].Time == item.Time
			})
			if i < 0 {
				clusters = append(clusters, []libItem{item})
			} else {
				clusters[i] = append(clusters[i], item)
			}
		}
		for _, c := range clusters {
			if len(c) > 1 {
				groups = append(groups, c)
			}
		}
	}
	slices.SortFunc(groups, func(a, b []libItem) int { return cmp.Compare(a[0].ID, b[0].ID) })
	return groups
}

// shorten cuts a folder path to its first parts.
func shorten(path string, depth int) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return "/" + strings.Join(parts[:min(depth, len(parts))], "/")
}

// under tells whether path is one of the folders or below it.
func under(path string, folders []string) int {
	return slices.IndexFunc(folders, func(f string) bool {
		f = "/" + strings.Trim(f, "/")
		return f == "/" || path == f || strings.HasPrefix(path, f+"/")
	})
}

type analyzePhotosInput struct {
	Depth   int  `json:"depth,omitempty" jsonschema:"How many folder levels to tell apart in the duplicate overview, 1 to 5 (default 2)"`
	Refresh bool `json:"refresh,omitempty" jsonschema:"Read the library again instead of using a list up to 15 minutes old"`
}

type photoSample struct {
	ID       int64  `json:"id"`
	Filename string `json:"filename"`
	Folder   string `json:"folder"`
	Taken    string `json:"taken"`
	Bytes    int64  `json:"bytes"`
}

type photoFinding struct {
	Count   int           `json:"count"`
	Bytes   int64         `json:"bytes"`
	Samples []photoSample `json:"samples,omitempty"`
}

type folderPair struct {
	A      string `json:"a"`
	B      string `json:"b"`
	Shared int    `json:"shared"`
	ItemsA int    `json:"items_a"`
	ItemsB int    `json:"items_b"`
}

type analyzePhotosOutput struct {
	Items       int            `json:"items"`
	Bytes       int64          `json:"bytes"`
	ByType      map[string]int `json:"by_type"`
	ByYear      map[string]int `json:"by_year"`
	Future      photoFinding   `json:"dated_in_the_future"`
	Tiny        photoFinding   `json:"smaller_than_30_kb"`
	Largest     []photoSample  `json:"largest"`
	Duplicates  photoFinding   `json:"extra_copies"`
	Groups      int            `json:"duplicate_groups"`
	FolderPairs []folderPair   `json:"folders_with_the_same_photos"`
	Hint        string         `json:"hint"`
}

func registerPhotoOverview(s *mcp.Server, cfg *config.Config, client *dsm.Client, library *photoLibrary, readOnly *mcp.ToolAnnotations) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "analyze_photos",
		Description: "Look through the whole Synology Photos library (Shared Space) for things to clean up: duplicates and the folders they are in, dates in the future, tiny files, the largest files, photos per year. Changes nothing. The first call can take a minute or two.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in analyzePhotosInput) (*mcp.CallToolResult, analyzePhotosOutput, error) {
		if err := requireClient(client, cfg); err != nil {
			return nil, analyzePhotosOutput{}, err
		}
		out, err := analyzePhotos(ctx, library, in, time.Now())
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_photo_albums",
		Description: "List the albums this account has in Synology Photos: ID, name, number of photos and whether they are shared.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in photoPageInput) (*mcp.CallToolResult, photoAlbumsOutput, error) {
		if err := requireClient(client, cfg); err != nil {
			return nil, photoAlbumsOutput{}, err
		}
		out := photoAlbumsOutput{}
		err := client.PhotoCall(ctx, "SYNO.Foto.Browse.Album", "list", map[string]any{"offset": max(0, in.Offset), "limit": photoPage}, &out)
		out.More = len(out.Albums) == photoPage
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_photo_people",
		Description: "List the people Synology Photos recognised by face in the Shared Space, named or not: ID, name, number of photos.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in photoPeopleInput) (*mcp.CallToolResult, photoPeopleOutput, error) {
		if err := requireClient(client, cfg); err != nil {
			return nil, photoPeopleOutput{}, err
		}
		out := photoPeopleOutput{}
		err := client.PhotoCall(ctx, "SYNO.FotoTeam.Browse.Person", "list",
			map[string]any{"offset": max(0, in.Offset), "limit": photoPage, "show_more": true, "show_hidden": in.Hidden}, &out)
		out.More = len(out.People) == photoPage
		if err == nil && len(out.People) == 0 && in.Offset == 0 {
			out.Hint = "No people. Face recognition for the Shared Space is probably off: Photos > Settings > Shared Space."
		}
		return nil, out, err
	})
}

const photoPage = 200

type photoPageInput struct {
	Offset int `json:"offset,omitempty" jsonschema:"Number of entries to skip"`
}

type photoPeopleInput struct {
	Offset int  `json:"offset,omitempty" jsonschema:"Number of entries to skip"`
	Hidden bool `json:"hidden,omitempty" jsonschema:"Include hidden people"`
}

type photoAlbumsOutput struct {
	Albums []struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Items  int    `json:"item_count"`
		Shared bool   `json:"shared"`
	} `json:"list"`
	More bool `json:"more"`
}

type photoPeopleOutput struct {
	People []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Items int    `json:"item_count"`
		Shown bool   `json:"show"`
	} `json:"list"`
	More bool   `json:"more"`
	Hint string `json:"hint,omitempty"`
}

func analyzePhotos(ctx context.Context, library *photoLibrary, in analyzePhotosInput, now time.Time) (analyzePhotosOutput, error) {
	out := analyzePhotosOutput{ByType: map[string]int{}, ByYear: map[string]int{}, Largest: []photoSample{}, FolderPairs: []folderPair{}}
	depth := in.Depth
	if depth <= 0 {
		depth = 2
	}
	depth = min(depth, 5)
	if in.Refresh {
		library.forget()
	}
	items, err := library.all(ctx)
	if err != nil {
		return out, err
	}
	tomorrow := now.UTC().Add(24 * time.Hour).Unix()
	var future, tiny, extra []libItem
	for _, item := range items {
		out.Items++
		out.Bytes += item.Size
		out.ByType[item.Type]++
		out.ByYear[time.Unix(item.Time, 0).UTC().Format("2006")]++
		if item.Time > tomorrow {
			future = append(future, item)
		}
		if item.Size < tinyPhotoBytes {
			tiny = append(tiny, item)
		}
	}
	largest := slices.Clone(items)
	slices.SortFunc(largest, func(a, b libItem) int { return cmp.Compare(b.Size, a.Size) })
	largest = largest[:min(10, len(largest))]

	groups := duplicateGroups(items)
	needed := slices.Concat(future[:min(5, len(future))], tiny[:min(5, len(tiny))], largest)
	inGroups := []libItem{}
	for _, group := range groups {
		inGroups = append(inGroups, group...)
		extra = append(extra, group[1:]...)
	}
	paths, err := library.paths(ctx, folderIDs(slices.Concat(needed, inGroups)))
	if err != nil {
		return out, err
	}
	finding := func(found []libItem, samples int) photoFinding {
		f := photoFinding{Count: len(found)}
		for i, item := range found {
			f.Bytes += item.Size
			if i < samples {
				f.Samples = append(f.Samples, photoSample{item.ID, item.Filename, paths[item.FolderID], item.taken(), item.Size})
			}
		}
		return f
	}
	out.Future, out.Tiny, out.Duplicates = finding(future, 5), finding(tiny, 5), finding(extra, 0)
	out.Largest = finding(largest, 10).Samples
	out.Groups = len(groups)

	type pair struct{ a, b string }
	shared, inTree := map[pair]int{}, map[string]int{}
	for _, group := range groups {
		trees := map[string]int{}
		for _, item := range group {
			trees[shorten(paths[item.FolderID], depth)]++
		}
		names := []string{}
		for name, n := range trees {
			inTree[name] += n
			names = append(names, name)
			if n > 1 {
				shared[pair{name, name}] += n - 1
			}
		}
		slices.Sort(names)
		for i, a := range names {
			for _, b := range names[i+1:] {
				shared[pair{a, b}]++
			}
		}
	}
	for p, n := range shared {
		out.FolderPairs = append(out.FolderPairs, folderPair{p.a, p.b, n, inTree[p.a], inTree[p.b]})
	}
	slices.SortFunc(out.FolderPairs, func(a, b folderPair) int {
		return cmp.Or(cmp.Compare(b.Shared, a.Shared), cmp.Compare(a.A, b.A), cmp.Compare(a.B, b.B))
	})
	out.FolderPairs = out.FolderPairs[:min(30, len(out.FolderPairs))]
	out.Hint = "Copies are recognised by size, type and name or time taken; plan_remove_duplicates compares the contents before it deletes. In folder pairs, shared counts photos that are in both (a = b: copies within one folder), items_a and items_b the photos there that have a copy anywhere."
	return out, nil
}

// photoSelection says which photos a change is for.
type photoSelection struct {
	IDs        []int64 `json:"ids,omitempty" jsonschema:"Photo IDs from search_photos; or choose with keyword, from, to and folder_id instead"`
	Keyword    string  `json:"keyword,omitempty" jsonschema:"All photos search_photos finds for this word, optionally with from and to"`
	From       string  `json:"from,omitempty" jsonschema:"Photos by their current date: first day, YYYY-MM-DD"`
	To         string  `json:"to,omitempty" jsonschema:"Photos by their current date: last day, YYYY-MM-DD, inclusive"`
	FolderID   int64   `json:"folder_id,omitempty" jsonschema:"All photos in this folder, optionally only those from from to to"`
	Subfolders bool    `json:"subfolders,omitempty" jsonschema:"With folder_id: also those in its subfolders"`
}

const maxSelected = 20000

func (l *photoLibrary) selected(ctx context.Context, in photoSelection) ([]libItem, error) {
	keyword := strings.TrimSpace(in.Keyword)
	if len(in.IDs) > 0 {
		if keyword != "" || in.From != "" || in.To != "" || in.FolderID != 0 {
			return nil, errors.New("use either ids, or keyword, from, to and folder_id")
		}
		ids := slices.Clone(in.IDs)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(ids) > 1000 {
			return nil, errors.New("at most 1000 IDs at once, choose by folder or date instead")
		}
		items := []libItem{}
		for part := range slices.Chunk(ids, 200) {
			var got itemList
			if err := l.client.PhotoCall(ctx, fotoItem, "get", map[string]any{"id": part, "additional": []string{}}, &got); err != nil {
				return nil, err
			}
			items = append(items, got.List...)
		}
		if len(items) != len(ids) {
			return nil, fmt.Errorf("found only %d of %d photos, check the IDs with search_photos", len(items), len(ids))
		}
		return items, nil
	}
	if keyword == "" && in.From == "" && in.To == "" && in.FolderID == 0 {
		return nil, errors.New("choose the photos with ids, keyword, folder_id, from or to")
	}
	if keyword != "" && in.FolderID != 0 {
		return nil, errors.New("use either keyword or folder_id")
	}
	if in.Subfolders && in.FolderID == 0 {
		return nil, errors.New("subfolders needs a folder_id")
	}
	params, err := dayBounds(strings.TrimSpace(in.From), strings.TrimSpace(in.To))
	if err != nil {
		return nil, err
	}
	items := []libItem{}
	switch {
	case keyword != "":
		params["keyword"], params["additional"] = keyword, []string{}
		for offset := 0; ; offset += 1000 {
			params["offset"], params["limit"] = offset, 1000
			var page itemList
			if err := l.client.PhotoCall(ctx, "SYNO.FotoTeam.Search.Search", "list_item", params, &page); err != nil {
				return nil, err
			}
			items = append(items, page.List...)
			if len(items) > maxSelected {
				return nil, fmt.Errorf("more than %d photos, choose fewer at once", maxSelected)
			}
			if len(page.List) < 1000 {
				break
			}
		}
	case in.FolderID != 0:
		folders := []int64{in.FolderID}
		if in.Subfolders {
			if folders, err = l.tree(ctx, in.FolderID); err != nil {
				return nil, err
			}
		}
		for _, id := range folders {
			params["folder_id"] = id
			some, err := listItems(ctx, l.client, params, maxSelected)
			if err != nil {
				return nil, err
			}
			if items = append(items, some...); len(items) > maxSelected {
				return nil, fmt.Errorf("more than %d photos, choose fewer at once", maxSelected)
			}
		}
	default:
		if items, err = listItems(ctx, l.client, params, maxSelected); err != nil {
			return nil, err
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no photos match")
	}
	return items, nil
}

// tree returns a folder and everything below it.
func (l *photoLibrary) tree(ctx context.Context, root int64) ([]int64, error) {
	all, seen := []int64{root}, map[int64]bool{root: true}
	for i := 0; i < len(all); i++ {
		for offset := 0; ; offset += 1000 {
			var got struct {
				List []struct {
					ID int64 `json:"id"`
				} `json:"list"`
			}
			if err := l.client.PhotoCall(ctx, fotoFolder, "list", map[string]any{"id": all[i], "offset": offset, "limit": 1000}, &got); err != nil {
				return nil, err
			}
			for _, f := range got.List {
				if !seen[f.ID] {
					seen[f.ID] = true
					all = append(all, f.ID)
				}
			}
			if len(got.List) < 1000 {
				break
			}
		}
	}
	return all, nil
}
