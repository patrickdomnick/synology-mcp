package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

const (
	fileMove = "SYNO.FileStation.CopyMove"

	filePage    = 1000
	mostFolders = 5000
	mostMoves   = 1000
	folderDepth = 20

	riskReorganize = "Moves files on the NAS; paths used elsewhere, such as in backups, change too. Nothing is deleted or overwritten: a file whose name is taken in its new folder goes to a subfolder \"Version 2\" there."
	riskFolders    = "The folders go to the recycle bin of the shared folder photo. Right before that each one is checked again, and it stays if a real file is in it."
)

// junkFiles are left behind by Windows, macOS and Picasa. They hold no photos.
var junkFiles = []string{"thumbs.db", "picasa.ini", ".picasa.ini", "desktop.ini", ".ds_store"}

func isJunk(name string) bool { return slices.Contains(junkFiles, strings.ToLower(name)) }

// cleanPath checks a folder path below the top of the Shared Space.
func cleanPath(text string) (string, error) {
	parts := strings.Split(strings.Trim(text, "/"), "/")
	if len(parts) > folderDepth {
		return "", fmt.Errorf("the path %q is too deep", text)
	}
	for _, part := range parts {
		name, err := cleanName("each folder name", part, 200)
		if err != nil {
			return "", fmt.Errorf("the path %q: %w", text, err)
		}
		if name != part || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "@") {
			return "", fmt.Errorf("the path %q can't be used", text)
		}
	}
	return "/" + strings.Join(parts, "/"), nil
}

// folderTree finds folders by path and creates missing ones.
type folderTree struct {
	p     *photoPlanner
	ids   map[string]int64
	known map[string]bool
}

func (p *photoPlanner) tree() *folderTree {
	return &folderTree{p, map[string]int64{}, map[string]bool{}}
}

// children reads the subfolders of a folder.
func (t *folderTree) children(ctx context.Context, dir string) error {
	if t.known[dir] {
		return nil
	}
	for offset := 0; ; offset += filePage {
		var got struct {
			List []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"list"`
		}
		if err := t.p.client.PhotoCall(ctx, fotoFolder, "list", map[string]any{"id": t.ids[dir], "offset": offset, "limit": filePage}, &got); err != nil {
			return err
		}
		for _, sub := range got.List {
			t.ids[sub.Name] = sub.ID
		}
		if len(got.List) < filePage {
			t.known[dir] = true
			return nil
		}
	}
}

// find returns the ID of a folder, or 0 if it does not exist and create is not set.
func (t *folderTree) find(ctx context.Context, dir string, create bool) (int64, error) {
	if t.ids["/"] == 0 {
		var got struct {
			Folder struct {
				ID int64 `json:"id"`
			} `json:"folder"`
		}
		if err := t.p.client.PhotoCall(ctx, fotoFolder, "get", map[string]any{"id": 0}, &got); err != nil {
			return 0, err
		}
		if got.Folder.ID == 0 {
			return 0, errors.New("the top folder was not found")
		}
		t.ids["/"] = got.Folder.ID
	}
	if id := t.ids[dir]; id != 0 {
		return id, nil
	}
	parent := path.Dir(dir)
	above, err := t.find(ctx, parent, create)
	if err != nil || above == 0 {
		return 0, err
	}
	if err := t.children(ctx, parent); err != nil {
		return 0, err
	}
	if id := t.ids[dir]; id != 0 || !create {
		return id, nil
	}
	var got struct {
		Folder struct {
			ID int64 `json:"id"`
		} `json:"folder"`
	}
	if err := t.p.client.PhotoCall(ctx, fotoFolder, "create", map[string]any{"target_id": above, "name": path.Base(dir)}, &got); err != nil {
		return 0, fmt.Errorf("creating %s: %w", dir, err)
	}
	if got.Folder.ID == 0 {
		return 0, fmt.Errorf("Synology Photos did not create %s", dir)
	}
	t.ids[dir], t.known[dir] = got.Folder.ID, true
	return got.Folder.ID, nil
}

// --- tags for the origin ---

// originTags checks the folders whose names become tags.
func originTags(folders []string) (map[string]string, error) {
	if len(folders) > 20 {
		return nil, errors.New("tag_origin takes at most 20 folders")
	}
	tags := map[string]string{}
	for _, folder := range folders {
		dir, err := cleanPath(folder)
		if err != nil {
			return nil, err
		}
		tags[dir] = path.Base(dir)
	}
	return tags, nil
}

func originOf(dir string, tags map[string]string) string {
	best := ""
	for folder := range tags {
		if len(folder) > len(best) && under(dir, []string{folder}) >= 0 {
			best = folder
		}
	}
	return tags[best]
}

// addTags adds each tag to its items.
func (p *photoPlanner) addTags(ctx context.Context, job *dsm.PhotoJob, tagged map[string][]libItem) error {
	names := slices.Sorted(maps.Keys(tagged))
	if len(names) == 0 {
		return nil
	}
	tags, err := p.tagIDs(ctx, names, true)
	if err != nil {
		return err
	}
	for i, name := range names {
		for batch := range slices.Chunk(ids(tagged[name]), setBatch) {
			if err := ctx.Err(); err != nil {
				return err
			}
			var got struct {
				Errors []any `json:"error_list"`
			}
			if err := p.client.PhotoCall(ctx, fotoItem, "add_tag", map[string]any{"id": batch, "tag": []int64{tags[i]}}, &got); err != nil {
				return err
			}
			job.Note("tags refused by Synology Photos", len(got.Errors))
			job.Note("tagged", len(batch)-len(got.Errors))
		}
	}
	return nil
}

// --- plan_photo_reorganize ---

type folderMove struct {
	From      string `json:"from" jsonschema:"Folder path as it is now, such as /Old/Lake. Its subfolders move along unless they have an entry of their own"`
	To        string `json:"to" jsonschema:"New folder path, such as /Trips/2007 Lake. Missing folders are created; several folders may go to the same one"`
	FilesOnly bool   `json:"files_only,omitempty" jsonschema:"Only the files directly in the folder, not its subfolders"`
	// Names picks single files. They win over any entry for the folder.
	Names []string `json:"names,omitempty" jsonschema:"Only these files directly in the folder, by name"`
}

type reorganizeInput struct {
	Moves     []folderMove `json:"moves" jsonschema:"1 to 1000 folders with their new place"`
	TagOrigin []string     `json:"tag_origin,omitempty" jsonschema:"Folder paths whose name is added as a tag to the photos that come from there, such as /Alex"`
}

type movePlan struct {
	moves []folderMove
	named map[string]string     // nameKey to the new folder
	exact map[string]folderMove // files_only
	deep  map[string]folderMove
}

// target returns the new folder for a file in dir. The longest matching entry wins.
func (m movePlan) target(dir, name string) (string, bool) {
	if to, ok := m.named[nameKey(dir, name)]; ok {
		return to, true
	}
	if move, ok := m.exact[dir]; ok {
		return move.To, true
	}
	for at := dir; ; at = path.Dir(at) {
		if move, ok := m.deep[at]; ok {
			return move.To + strings.TrimPrefix(dir, at), true
		}
		if at == "/" || at == "." {
			return "", false
		}
	}
}

func readMoves(in []folderMove) (movePlan, error) {
	plan := movePlan{named: map[string]string{}, exact: map[string]folderMove{}, deep: map[string]folderMove{}}
	if len(in) == 0 || len(in) > mostMoves {
		return plan, fmt.Errorf("give 1 to %d moves", mostMoves)
	}
	for _, move := range in {
		var err error
		if move.From, err = cleanPath(move.From); err != nil {
			return plan, err
		}
		if move.To, err = cleanPath(move.To); err != nil {
			return plan, err
		}
		if !move.FilesOnly && len(move.Names) == 0 && move.From != move.To && under(move.To, []string{move.From}) >= 0 {
			return plan, fmt.Errorf("%s can't be moved into itself; use files_only or names to move just its files", move.From)
		}
		plan.moves = append(plan.moves, move)
		if len(move.Names) > 0 {
			for _, name := range move.Names {
				key := nameKey(move.From, name)
				if _, twice := plan.named[key]; twice {
					return plan, fmt.Errorf("%s in %s is given twice", name, move.From)
				}
				plan.named[key] = move.To
			}
			continue
		}
		into := plan.deep
		if move.FilesOnly {
			into = plan.exact
		}
		if _, twice := into[move.From]; twice {
			return plan, fmt.Errorf("%s is given twice", move.From)
		}
		into[move.From] = move
	}
	return plan, nil
}

func nameKey(dir, name string) string { return strings.ToLower(dir + "/" + name) }

func (p *photoPlanner) reorganize(ctx context.Context, in reorganizeInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	moves, err := readMoves(in.Moves)
	if err != nil {
		return fail(err)
	}
	tags, err := originTags(in.TagOrigin)
	if err != nil {
		return fail(err)
	}
	items, err := p.library.all(ctx)
	if err != nil {
		return fail(err)
	}
	paths, err := p.library.paths(ctx, folderIDs(items))
	if err != nil {
		return fail(err)
	}

	taken, wanted, here := map[string]bool{}, map[int64]string{}, map[string]bool{}
	leaving := []libItem{}
	for _, item := range items {
		dir := paths[item.FolderID]
		here[nameKey(dir, item.Filename)] = true
		target, ok := moves.target(dir, item.Filename)
		if !ok || target == dir {
			taken[nameKey(dir, item.Filename)] = true
			continue
		}
		leaving = append(leaving, item)
		wanted[item.ID] = target
	}
	for _, move := range moves.moves {
		for _, name := range move.Names {
			if !here[nameKey(move.From, name)] {
				return fail(fmt.Errorf("there is no photo %s in the folder %s", name, move.From))
			}
		}
		if !slices.ContainsFunc(items, func(i libItem) bool {
			dir := paths[i.FolderID]
			return dir == move.From || !move.FilesOnly && under(dir, []string{move.From}) >= 0
		}) {
			return fail(fmt.Errorf("no photos in the folder %s", move.From))
		}
	}
	if len(leaving) == 0 {
		return fail(errors.New("everything is already in its place"))
	}

	// The order decides which of two files with the same name keeps the main folder.
	slices.SortFunc(leaving, func(a, b libItem) int {
		return cmp.Or(cmp.Compare(wanted[a.ID], wanted[b.ID]), cmp.Compare(paths[a.FolderID], paths[b.FolderID]), cmp.Compare(a.ID, b.ID))
	})
	counts, tagged := map[string]int{}, map[string][]libItem{}
	var bytes int64
	versions, examples := 0, []string{}
	for i, item := range leaving {
		target := wanted[item.ID]
		for n := 2; taken[nameKey(target, item.Filename)]; n++ {
			target = wanted[item.ID] + "/Version " + strconv.Itoa(n)
		}
		if target != wanted[item.ID] {
			versions++
			wanted[item.ID] = target
		}
		taken[nameKey(target, item.Filename)] = true
		counts[target]++
		bytes += item.Size
		if tag := originOf(paths[item.FolderID], tags); tag != "" {
			tagged[tag] = append(tagged[tag], item)
		}
		if i%max(1, len(leaving)/5) == 0 && len(examples) < 5 {
			examples = append(examples, paths[item.FolderID]+"/"+item.Filename+" -> "+target)
		}
	}
	tagCounts := map[string]int{}
	for name, list := range tagged {
		tagCounts[name] = len(list)
	}
	summary := fmt.Sprintf("Move %d photos and videos (%.1f GB) from %d folders to %d folders in Synology Photos", len(leaving), float64(bytes)/1e9, len(moves.moves), len(counts))
	return p.plan(summary, riskReorganize, true, len(leaving), map[string]any{
		"items": len(leaving), "bytes": bytes, "to": most(counts, 40), "same_name_to_version_folder": versions, "tags": tagCounts, "examples": examples,
	}, func(ctx context.Context, job *dsm.PhotoJob) error {
		if err := p.addTags(ctx, job, tagged); err != nil {
			return err
		}
		tree := p.tree()
		for len(leaving) > 0 {
			target := wanted[leaving[0].ID]
			n := 1
			for n < len(leaving) && wanted[leaving[n].ID] == target {
				n++
			}
			id, err := tree.find(ctx, target, true)
			if err != nil {
				return err
			}
			if err := p.move(ctx, job, leaving[:n], id); err != nil {
				return err
			}
			leaving = leaving[n:]
		}
		return p.settle(ctx, job, moves, wanted, tree)
	})
}

// settle checks where the photos are now, and moves the files Photos does not show,
// such as documents, after them.
func (p *photoPlanner) settle(ctx context.Context, job *dsm.PhotoJob, moves movePlan, wanted map[int64]string, tree *folderTree) error {
	p.library.forget()
	items, err := p.library.all(ctx)
	if err != nil {
		return err
	}
	paths, err := p.library.paths(ctx, folderIDs(items))
	if err != nil {
		return err
	}
	shown, right, elsewhere := map[string]bool{}, 0, 0
	for _, item := range items {
		dir := paths[item.FolderID]
		shown[nameKey(dir, item.Filename)] = true
		if target, ok := wanted[item.ID]; ok {
			if target == dir {
				right++
			} else {
				elsewhere++
			}
		}
	}
	job.Set("in_new_folder", right)
	job.Note("not in the new folder", elsewhere)
	job.Note("not found any more in Synology Photos", len(wanted)-right-elsewhere)

	for _, move := range moves.moves {
		if len(move.Names) > 0 {
			continue // all of them are photos
		}
		files, err := p.files(ctx, move.From, !move.FilesOnly)
		if err != nil {
			return err
		}
		by := map[string][]string{}
		for _, file := range files {
			dir := path.Dir(file)
			target, ok := moves.target(dir, path.Base(file))
			if !ok || target == dir || isJunk(path.Base(file)) || shown[nameKey(dir, path.Base(file))] {
				continue
			}
			by[target] = append(by[target], file)
		}
		for _, target := range slices.Sorted(maps.Keys(by)) {
			if _, err := tree.find(ctx, target, true); err != nil {
				return err
			}
			for _, file := range by[target] {
				there, err := p.exists(ctx, sharedSpace+target+"/"+path.Base(file))
				if err != nil {
					return err
				}
				if there {
					job.Note("other files left where they are, the name exists in the new folder", 1)
					continue
				}
				if err := p.moveFile(ctx, sharedSpace+file, sharedSpace+target); err != nil {
					return err
				}
				job.Note("other files moved", 1)
			}
		}
	}
	return nil
}

// moveFile has File Station move one file. It never overwrites.
func (p *photoPlanner) moveFile(ctx context.Context, file, folder string) error {
	var started struct {
		Task string `json:"taskid"`
	}
	if err := p.client.PhotoCall(ctx, fileMove, "start", map[string]any{"path": []string{file}, "dest_folder_path": folder, "remove_src": true}, &started); err != nil {
		return fmt.Errorf("moving %s: %w", file, err)
	}
	for deadline := time.Now().Add(time.Hour); ; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(taskPoll):
		}
		var got struct {
			Finished bool `json:"finished"`
		}
		if err := p.client.PhotoCall(ctx, fileMove, "status", map[string]any{"taskid": started.Task}, &got); err != nil {
			return fmt.Errorf("moving %s: %w", file, err)
		}
		if got.Finished {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("moving %s takes too long", file)
		}
	}
}

// files lists the files in a folder, with deep also those below it. A folder that does
// not exist has none.
func (p *photoPlanner) files(ctx context.Context, dir string, deep bool) ([]string, error) {
	if there, err := p.exists(ctx, sharedSpace+dir); err != nil || !there {
		return nil, err
	}
	out, todo := []string{}, []string{dir}
	for seen := 1; len(todo) > 0; {
		at := todo[0]
		todo = todo[1:]
		for offset := 0; ; offset += filePage {
			var got struct {
				Files []struct {
					Name string `json:"name"`
					Dir  bool   `json:"isdir"`
				} `json:"files"`
			}
			if err := p.client.PhotoCall(ctx, fileList, "list", map[string]any{"folder_path": sharedSpace + at, "offset": offset, "limit": filePage}, &got); err != nil {
				return nil, fmt.Errorf("listing %s: %w", at, err)
			}
			for _, file := range got.Files {
				switch {
				case !file.Dir:
					out = append(out, at+"/"+file.Name)
				case deep && file.Name != "@eaDir":
					if seen++; seen > mostFolders {
						return nil, fmt.Errorf("more than %d folders in %s", mostFolders, dir)
					}
					todo = append(todo, at+"/"+file.Name)
				}
			}
			if len(got.Files) < filePage {
				break
			}
		}
	}
	return out, nil
}

// --- plan_remove_empty_folders ---

type emptyFoldersInput struct {
	Folders []string `json:"folders" jsonschema:"1 to 500 folder paths, such as /Old. A folder goes with its subfolders if no file is in it or below, apart from leftovers like Thumbs.db and Picasa.ini. If one is not empty, its empty subfolders go"`
}

func (p *photoPlanner) emptyFolders(ctx context.Context, in emptyFoldersInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	if len(in.Folders) == 0 || len(in.Folders) > 500 {
		return fail(errors.New("give 1 to 500 folders"))
	}
	tree := p.tree()
	empty, full, junk := []string{}, []string{}, 0
	for _, folder := range in.Folders {
		dir, err := cleanPath(folder)
		if err != nil {
			return fail(err)
		}
		if id, err := tree.find(ctx, dir, false); err != nil {
			return fail(err)
		} else if id == 0 {
			return fail(fmt.Errorf("there is no folder %s", dir))
		}
		if under(dir, empty) >= 0 {
			continue
		}
		files, err := p.files(ctx, dir, true)
		if err != nil {
			return fail(err)
		}
		// Every folder above a real file stays.
		stays := map[string]bool{}
		for _, file := range files {
			if isJunk(path.Base(file)) {
				junk++
				continue
			}
			full = append(full, file)
			for at := path.Dir(file); ; at = path.Dir(at) {
				stays[at] = true
				if at == dir || at == "/" {
					break
				}
			}
		}
		for todo := []string{dir}; len(todo) > 0; {
			at := todo[0]
			todo = todo[1:]
			if !stays[at] {
				empty = append(empty, at)
				continue
			}
			if _, err := tree.find(ctx, at, false); err != nil {
				return fail(err)
			}
			if err := tree.children(ctx, at); err != nil {
				return fail(err)
			}
			for sub := range tree.ids {
				if sub != "/" && path.Dir(sub) == at {
					todo = append(todo, sub)
				}
			}
		}
	}
	if len(empty) == 0 {
		return fail(fmt.Errorf("none of these folders is empty; there are %d files, such as %s", len(full), strings.Join(full[:min(3, len(full))], ", ")))
	}
	slices.Sort(empty)
	summary := fmt.Sprintf("Remove %d empty folders from Synology Photos (to the recycle bin)", len(empty))
	return p.plan(summary, riskFolders, true, len(empty), map[string]any{
		"folders": empty[:min(100, len(empty))], "folders_total": len(empty), "leftovers_like_thumbs_db": junk, "files_that_stay": len(full), "files_that_stay_examples": full[:min(30, len(full))],
	}, func(ctx context.Context, job *dsm.PhotoJob) error {
		for i, dir := range empty {
			if err := ctx.Err(); err != nil {
				return err
			}
			files, err := p.files(ctx, dir, true)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(files, func(f string) bool { return !isJunk(path.Base(f)) }) {
				job.Note("kept, no longer empty", 1)
				job.Progress(1)
				continue
			}
			id, err := tree.find(ctx, dir, false)
			if err != nil {
				return err
			}
			if err := p.task(ctx, job, "delete", map[string]any{"item_id": []int64{}, "folder_id": []int64{id}}); err != nil {
				return err
			}
			if there, err := p.exists(ctx, sharedSpace+dir); err != nil {
				return err
			} else if there {
				return fmt.Errorf("Synology Photos did not delete %s", dir)
			}
			job.Note("removed", 1)
			job.Progress(1)
			if i > 0 {
				continue
			}
			if kept, err := p.exists(ctx, sharedSpace+"/#recycle"+dir); err != nil || !kept {
				return fmt.Errorf("stopped after one folder: %s is deleted, but it was not found in the recycle bin (%v)", dir, err)
			}
		}
		return nil
	})
}
