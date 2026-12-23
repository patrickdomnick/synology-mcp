package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

const (
	photoTask  = "SYNO.FotoTeam.BackgroundTask.File"
	photoAlbum = "SYNO.Foto.Browse.NormalAlbum"
	photoShare = "SYNO.Foto.Sharing.Passphrase"
	fileList   = "SYNO.FileStation.List"
	fileMD5    = "SYNO.FileStation.MD5"

	setBatch    = 25 // small enough for a busy NAS to answer in time
	fileBatch   = 50
	sharedSpace = "/photo"

	riskDates  = "Synology Photos may write this into the files too. There is no undo; for dates the old ones are listed here."
	riskDelete = "The files go to the recycle bin of the shared folder photo and can be restored from there until it is emptied. The first deletion is checked: if the file isn't in the recycle bin, the job stops."
	riskMove   = "Moves the files on the NAS. A file whose name exists in the target folder is left where it is."
	nextPhoto  = "Show the user what would change and how many photos, and obtain explicit approval before calling apply_write with this plan_id (valid for 30 minutes). Long jobs go on in the background, see photo_job."
)

// taskPoll is how often a background task of Photos or File Station is asked.
var taskPoll = 500 * time.Millisecond

type photoPlanner struct {
	client  *dsm.Client
	library *photoLibrary
}

// plan stages work and reads the library anew after it.
func (p *photoPlanner) plan(summary, risk string, destructive bool, total int, display map[string]any, work dsm.PhotoWork) (*mcp.CallToolResult, planWriteOutput, error) {
	wp, err := p.client.PlanPhotoJob(summary, risk, destructive, total, display, func(ctx context.Context, job *dsm.PhotoJob) error {
		defer p.library.forget()
		return work(ctx, job)
	})
	if err != nil {
		return nil, planWriteOutput{}, err
	}
	return nil, planWriteOutput{Plan: wp, NextStep: nextPhoto}, nil
}

func addPhotoPlan[In any](s *mcp.Server, cfg *config.Config, client *dsm.Client, planOnly *mcp.ToolAnnotations, name, description string,
	handle func(context.Context, In) (*mcp.CallToolResult, planWriteOutput, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: description + " Changes nothing yet: returns a plan_id for apply_write.", Annotations: planOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, planWriteOutput, error) {
			if err := requireClient(client, cfg); err != nil {
				return nil, planWriteOutput{}, err
			}
			return handle(ctx, in)
		})
}

func registerPhotoPlans(s *mcp.Server, cfg *config.Config, client *dsm.Client, library *photoLibrary, planOnly *mcp.ToolAnnotations) {
	p := &photoPlanner{client, library}
	addPhotoPlan(s, cfg, client, planOnly, "plan_photo_change",
		"Stage a change to photos and videos in Synology Photos (Shared Space): date taken, rating, description, tags, moving to another folder, or deleting (to the recycle bin).", p.change)
	addPhotoPlan(s, cfg, client, planOnly, "plan_remove_duplicates",
		"Stage removing extra copies from the Synology Photos library (Shared Space). One copy of each photo always stays. Right before a file is deleted its content is compared with the copy that stays.", p.duplicates)
	addPhotoPlan(s, cfg, client, planOnly, "plan_photo_album",
		"Stage creating, filling, renaming, sharing or deleting an album in Synology Photos. Albums only point to photos; deleting one deletes no photo. They belong to this server's account, so share a new one with the user's DSM name.", p.album)
	addPhotoPlan(s, cfg, client, planOnly, "plan_photo_folder",
		"Stage creating, renaming or moving a folder of Synology Photos (Shared Space).", p.folder)
	addPhotoPlan(s, cfg, client, planOnly, "plan_photo_reorganize",
		"Stage moving many folders of the Synology Photos library (Shared Space) to a new structure at once: photos keep their tags, albums and faces, missing folders are created, folders can be merged. Remove copies first with plan_remove_duplicates and the old folders afterwards with plan_remove_empty_folders.", p.reorganize)
	addPhotoPlan(s, cfg, client, planOnly, "plan_remove_empty_folders",
		"Stage removing folders of Synology Photos (Shared Space) that hold no files any more. Shows which files are still in the others.", p.emptyFolders)
	addPhotoPlan(s, cfg, client, planOnly, "plan_photo_people",
		"Stage naming, merging, hiding or showing people that Synology Photos recognised by face.", p.people)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "photo_job",
		Description: "Progress and result of the latest approved change to Synology Photos. With stop it ends after the current step; what is done stays done.",
		Annotations: planOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in photoJobInput) (*mcp.CallToolResult, dsm.PhotoJobStatus, error) {
		if err := requireClient(client, cfg); err != nil {
			return nil, dsm.PhotoJobStatus{}, err
		}
		status, ok := client.PhotoJobStatus(in.Stop)
		if !ok {
			return nil, status, errors.New("no photo job since this server started")
		}
		return nil, status, nil
	})
}

type photoJobInput struct {
	Stop bool `json:"stop,omitempty" jsonschema:"Stop the job"`
}

// --- plan_photo_change ---

type photoChangeInput struct {
	Action string `json:"action" jsonschema:"set_date, shift_date, set_rating, set_description, add_tags, remove_tags, move or delete"`
	photoSelection
	Date           string   `json:"date,omitempty" jsonschema:"set_date: YYYY-MM-DD or YYYY-MM-DD HH:MM, local time of the camera (12:00 without a time). All chosen photos get the same one"`
	ShiftMinutes   int64    `json:"shift_minutes,omitempty" jsonschema:"shift_date: minutes to add to every date, negative to go back. For a camera clock that was wrong by a fixed amount"`
	Rating         *int     `json:"rating,omitempty" jsonschema:"set_rating: 0 (none) to 5"`
	Description    *string  `json:"description,omitempty" jsonschema:"set_description: the new text, empty to remove it"`
	Tags           []string `json:"tags,omitempty" jsonschema:"add_tags and remove_tags: tag names"`
	TargetFolderID int64    `json:"target_folder_id,omitempty" jsonschema:"move: folder ID from list_photo_folders"`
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
	if at.Year() < 1850 {
		return time.Time{}, errors.New("date must not be before 1850")
	}
	// A day of tolerance covers every time zone.
	if at.After(now.UTC().Add(24 * time.Hour)) {
		return time.Time{}, errors.New("date is in the future")
	}
	return at, nil
}

func cleanName(what, name string, most int) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > most || strings.ContainsAny(name, "/\\\x00\n") || name == "." || name == ".." {
		return "", fmt.Errorf("%s must have 1 to %d characters and no slashes", what, most)
	}
	return name, nil
}

// describe lists what a plan covers: folders, dates and a few examples.
func (p *photoPlanner) describe(ctx context.Context, items []libItem) (map[string]any, map[int64]string, error) {
	paths, err := p.library.paths(ctx, folderIDs(items))
	if err != nil {
		return nil, nil, err
	}
	folders, dates, bytes, examples := map[string]int{}, map[string]int{}, int64(0), []string{}
	for i, item := range items {
		folders[paths[item.FolderID]]++
		dates[item.taken()[:10]]++
		bytes += item.Size
		if i < 5 {
			examples = append(examples, paths[item.FolderID]+"/"+item.Filename)
		}
	}
	return map[string]any{"items": len(items), "bytes": bytes, "folders": most(folders, 20), "dates_now": most(dates, 20), "examples": examples}, paths, nil
}

// most keeps the n largest counts and adds up the rest.
func most(counts map[string]int, n int) map[string]int {
	if len(counts) <= n {
		return counts
	}
	keys := slices.SortedFunc(maps.Keys(counts), func(a, b string) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b)) })
	out := map[string]int{}
	for i, k := range keys {
		if i < n {
			out[k] = counts[k]
		} else {
			out[fmt.Sprintf("(%d more)", len(keys)-n)] += counts[k]
		}
	}
	return out
}

func ids(items []libItem) []int64 {
	out := make([]int64, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}

// each sends the same change for all items, batch by batch.
func (p *photoPlanner) each(ctx context.Context, job *dsm.PhotoJob, items []libItem, size int, api, method, idParam string, params map[string]any) error {
	for batch := range slices.Chunk(ids(items), size) {
		if err := ctx.Err(); err != nil {
			return err
		}
		send := maps.Clone(params)
		send[idParam] = batch
		var got struct {
			Errors []any `json:"error_list"`
		}
		if err := p.client.PhotoCall(ctx, api, method, send, &got); err != nil {
			return err
		}
		job.Note("refused by Synology Photos", len(got.Errors))
		job.Progress(len(batch))
	}
	return nil
}

func (p *photoPlanner) change(ctx context.Context, in photoChangeInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	var params map[string]any
	var what, risk, target string
	destructive := false
	switch in.Action {
	case "set_date":
		at, err := newPhotoDate(in.Date, time.Now())
		if err != nil {
			return fail(err)
		}
		params, risk, destructive = map[string]any{"time": at.Unix()}, riskDates, true
		what = "Set the date to " + at.Format("2006-01-02 15:04") + " for"
	case "shift_date":
		if in.ShiftMinutes == 0 {
			return fail(errors.New("shift_date needs shift_minutes"))
		}
		params, risk, destructive = map[string]any{"shift_time": in.ShiftMinutes * 60}, riskDates, true
		what = fmt.Sprintf("Shift the date by %d minutes for", in.ShiftMinutes)
	case "set_rating":
		if in.Rating == nil || *in.Rating < 0 || *in.Rating > 5 {
			return fail(errors.New("set_rating needs a rating from 0 to 5"))
		}
		params = map[string]any{"rating": *in.Rating}
		what = fmt.Sprintf("Set the rating to %d for", *in.Rating)
	case "set_description":
		if in.Description == nil || len(*in.Description) > 2000 {
			return fail(errors.New("set_description needs a description of at most 2000 bytes"))
		}
		params, destructive = map[string]any{"description": *in.Description}, true
		what = fmt.Sprintf("Set the description to %q for", *in.Description)
	case "add_tags", "remove_tags":
		if len(in.Tags) == 0 || len(in.Tags) > 20 {
			return fail(errors.New("give 1 to 20 tags"))
		}
		for i := range in.Tags {
			name, err := cleanName("a tag", in.Tags[i], 100)
			if err != nil {
				return fail(err)
			}
			in.Tags[i] = name
		}
		what = map[string]string{"add_tags": "Add", "remove_tags": "Remove"}[in.Action] + " the tags " + strings.Join(in.Tags, ", ") + " for"
	case "move":
		if in.TargetFolderID <= 0 {
			return fail(errors.New("move needs a target_folder_id"))
		}
		paths, err := p.library.paths(ctx, []int64{in.TargetFolderID})
		if err != nil {
			return fail(err)
		}
		target, risk, destructive = paths[in.TargetFolderID], riskMove, true
		what = "Move to " + target + ":"
	case "delete":
		risk, destructive = riskDelete, true
		what = "Delete (to the recycle bin)"
	default:
		return fail(errors.New("action must be set_date, shift_date, set_rating, set_description, add_tags, remove_tags, move or delete"))
	}
	items, err := p.library.selected(ctx, in.photoSelection)
	if err != nil {
		return fail(err)
	}
	if in.Action == "shift_date" {
		limit := time.Now().Add(24 * time.Hour).Unix()
		if slices.ContainsFunc(items, func(i libItem) bool { return i.Time+in.ShiftMinutes*60 > limit }) {
			return fail(errors.New("some of these photos would then be in the future"))
		}
	}
	display, paths, err := p.describe(ctx, items)
	if err != nil {
		return fail(err)
	}
	summary := fmt.Sprintf("%s %d photos and videos in Synology Photos", what, len(items))
	return p.plan(summary, risk, destructive, len(items), display, func(ctx context.Context, job *dsm.PhotoJob) error {
		switch in.Action {
		case "add_tags", "remove_tags":
			tags, err := p.tagIDs(ctx, in.Tags, in.Action == "add_tags")
			if err != nil {
				return err
			}
			return p.each(ctx, job, items, setBatch, fotoItem, strings.TrimSuffix(in.Action, "s"), "id", map[string]any{"tag": tags})
		case "move":
			return p.move(ctx, job, items, in.TargetFolderID)
		case "delete":
			return p.remove(ctx, job, items, paths, true)
		default:
			return p.each(ctx, job, items, setBatch, fotoItem, "set", "id", params)
		}
	})
}

// tagIDs looks tags up by name and creates missing ones if asked.
func (p *photoPlanner) tagIDs(ctx context.Context, names []string, create bool) ([]int64, error) {
	const tags = "SYNO.FotoTeam.Browse.GeneralTag"
	type tag struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	known := map[string]int64{}
	for offset := 0; ; offset += 500 {
		var got struct {
			List []tag `json:"list"`
		}
		if err := p.client.PhotoCall(ctx, tags, "list", map[string]any{"offset": offset, "limit": 500}, &got); err != nil {
			return nil, err
		}
		for _, t := range got.List {
			known[strings.ToLower(t.Name)] = t.ID
		}
		if len(got.List) < 500 {
			break
		}
	}
	out := []int64{}
	for _, name := range names {
		id, ok := known[strings.ToLower(name)]
		if !ok && !create {
			return nil, fmt.Errorf("there is no tag %q", name)
		}
		if !ok {
			var got struct {
				Tag tag `json:"tag"`
			}
			if err := p.client.PhotoCall(ctx, tags, "create", map[string]any{"name": name}, &got); err != nil {
				return nil, err
			}
			if id = got.Tag.ID; id == 0 {
				return nil, fmt.Errorf("Synology Photos did not create the tag %q", name)
			}
		}
		out = append(out, id)
	}
	return out, nil
}

// task starts a background task of Photos and waits for its end.
func (p *photoPlanner) task(ctx context.Context, job *dsm.PhotoJob, method string, params map[string]any) error {
	var started struct {
		Task struct {
			ID int64 `json:"id"`
		} `json:"task_info"`
	}
	if err := p.client.PhotoCall(ctx, photoTask, method, params, &started); err != nil {
		return err
	}
	if started.Task.ID == 0 {
		return errors.New("Synology Photos did not start the task")
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(taskPoll):
		}
		var got struct {
			List []struct {
				Status string `json:"status"`
				Errors int    `json:"error"`
				Skip   int    `json:"skip"`
			} `json:"list"`
		}
		if err := p.client.PhotoCall(ctx, "SYNO.Foto.BackgroundTask.Info", "get_status", map[string]any{"id": []int64{started.Task.ID}}, &got); err != nil {
			return err
		}
		if len(got.List) == 0 {
			return nil // finished tasks disappear
		}
		if s := got.List[0]; s.Status == "done" {
			job.Note("failed in Synology Photos", s.Errors)
			job.Note("skipped, the name exists in the target folder", s.Skip)
			return nil
		}
	}
}

func (p *photoPlanner) move(ctx context.Context, job *dsm.PhotoJob, items []libItem, target int64) error {
	for batch := range slices.Chunk(items, fileBatch) {
		if err := p.task(ctx, job, "move", map[string]any{"target_folder_id": target, "item_id": ids(batch), "folder_id": []int64{}, "action": "skip"}); err != nil {
			return err
		}
		job.Progress(len(batch))
	}
	return nil
}

func filePath(paths map[int64]string, item libItem) string {
	return sharedSpace + strings.TrimSuffix(paths[item.FolderID], "/") + "/" + item.Filename
}

// exists asks File Station for one file.
func (p *photoPlanner) exists(ctx context.Context, path string) (bool, error) {
	var got struct {
		Files []struct {
			Code int   `json:"code"`
			Dir  *bool `json:"isdir"`
		} `json:"files"`
	}
	if err := p.client.PhotoCall(ctx, fileList, "getinfo", map[string]any{"path": []string{path}}, &got); err != nil {
		return false, err
	}
	return len(got.Files) == 1 && got.Files[0].Code == 0 && got.Files[0].Dir != nil, nil
}

// remove deletes items. With check it begins with one file and goes on only if that
// one is in the recycle bin afterwards.
func (p *photoPlanner) remove(ctx context.Context, job *dsm.PhotoJob, items []libItem, paths map[int64]string, check bool) error {
	for len(items) > 0 {
		n := min(fileBatch, len(items))
		if check {
			n = 1
		}
		batch := items[:n]
		if err := p.task(ctx, job, "delete", map[string]any{"item_id": ids(batch), "folder_id": []int64{}}); err != nil {
			return err
		}
		job.Progress(n)
		if check {
			file := filePath(paths, batch[0])
			still, err := p.exists(ctx, file)
			if err != nil {
				return err
			}
			if still {
				return fmt.Errorf("Synology Photos did not delete %s", file)
			}
			kept, err := p.exists(ctx, sharedSpace+"/#recycle"+strings.TrimPrefix(file, sharedSpace))
			if err != nil || !kept {
				return fmt.Errorf("stopped after one file: %s is deleted, but it was not found in the recycle bin (%v)", file, err)
			}
			check = false
		}
		items = items[n:]
	}
	return nil
}

// --- plan_remove_duplicates ---

type duplicatesInput struct {
	Prefer    []string `json:"prefer,omitempty" jsonschema:"Folder paths in order of preference, such as /Family. The copy in the first matching folder stays, with its subfolders"`
	OnlyUnder []string `json:"only_under,omitempty" jsonschema:"Delete copies only in these folders and below; copies elsewhere stay"`
	Avoid     []string `json:"avoid,omitempty" jsonschema:"Folder paths whose copy goes if there is another one elsewhere, such as a folder of unsorted photos"`
	TagOrigin []string `json:"tag_origin,omitempty" jsonschema:"Folder paths, such as /Alex. If a copy from there is deleted, the photo that stays gets the folder name as a tag"`
	Limit     int      `json:"limit,omitempty" jsonschema:"At most this many deletions, for a first try"`
}

type copyPair struct{ drop, keep libItem }

func (p *photoPlanner) duplicates(ctx context.Context, in duplicatesInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	items, err := p.library.all(ctx)
	if err != nil {
		return fail(err)
	}
	groups := duplicateGroups(items)
	paths, err := p.library.paths(ctx, folderIDs(slices.Concat(groups...)))
	if err != nil {
		return fail(err)
	}
	tags, err := originTags(in.TagOrigin)
	if err != nil {
		return fail(err)
	}
	for _, folder := range slices.Concat(in.Prefer, in.OnlyUnder, in.Avoid) {
		found := false
		for _, path := range paths {
			found = found || under(path, []string{folder}) >= 0
		}
		if !found {
			return fail(fmt.Errorf("no duplicates in or below the folder %q; give the path as analyze_photos shows it", folder))
		}
	}
	rank := func(i libItem) int {
		if n := under(paths[i.FolderID], in.Avoid); n >= 0 {
			return len(in.Prefer) + 1 + n
		}
		if n := under(paths[i.FolderID], in.Prefer); n >= 0 {
			return n
		}
		return len(in.Prefer)
	}
	pairs := []copyPair{}
	for _, group := range groups {
		group = slices.Clone(group)
		slices.SortFunc(group, func(a, b libItem) int {
			return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(strings.Count(paths[a.FolderID], "/"), strings.Count(paths[b.FolderID], "/")), cmp.Compare(a.ID, b.ID))
		})
		// A copy outside only_under stays in any case, so it can be the one to keep.
		if len(in.OnlyUnder) > 0 {
			if i := slices.IndexFunc(group, func(i libItem) bool { return under(paths[i.FolderID], in.OnlyUnder) < 0 }); i > 0 {
				keep := group[i]
				group = append([]libItem{keep}, slices.Delete(group, i, i+1)...)
			}
		}
		for _, extra := range group[1:] {
			if len(in.OnlyUnder) == 0 || under(paths[extra.FolderID], in.OnlyUnder) >= 0 {
				pairs = append(pairs, copyPair{extra, group[0]})
			}
		}
	}
	if in.Limit > 0 {
		pairs = pairs[:min(in.Limit, len(pairs))]
	}
	if len(pairs) == 0 {
		return fail(errors.New("no copies to delete"))
	}
	var bytes int64
	from, stays, examples := map[string]int{}, map[string]int{}, []string{}
	for i, pair := range pairs {
		bytes += pair.drop.Size
		from[shorten(paths[pair.drop.FolderID], 2)]++
		stays[shorten(paths[pair.keep.FolderID], 2)]++
		if i%max(1, len(pairs)/5) == 0 && len(examples) < 5 {
			examples = append(examples, fmt.Sprintf("delete %s, keep %s", filePath(paths, pair.drop), filePath(paths, pair.keep)))
		}
	}
	summary := fmt.Sprintf("Delete %d extra copies (%.1f GB) from Synology Photos, one copy of each photo stays", len(pairs), float64(bytes)/1e9)
	return p.plan(summary, riskDelete+" A copy is only deleted if its content is the same as that of the one that stays, bit by bit.", true, len(pairs), map[string]any{
		"copies": len(pairs), "bytes": bytes, "deleted_from": most(from, 20), "stays_in": most(stays, 20), "examples": examples,
	}, func(ctx context.Context, job *dsm.PhotoJob) error {
		return p.removeCopies(ctx, job, pairs, paths, tags)
	})
}

func (p *photoPlanner) removeCopies(ctx context.Context, job *dsm.PhotoJob, pairs []copyPair, paths map[int64]string, tags map[string]string) (err error) {
	// Tags come last: Photos may write them into the files, which would then differ
	// from their other copies.
	tagged := map[string][]libItem{}
	defer func() {
		if ctx.Err() != nil {
			ctx = context.WithoutCancel(ctx)
		}
		err = errors.Join(err, p.addTags(ctx, job, tagged))
	}()
	check, failures := true, 0
	for batch := range slices.Chunk(pairs, fileBatch) {
		same, sums, from := []libItem{}, map[int64]string{}, map[string][]libItem{}
		sum := func(item libItem) (string, error) {
			if s, ok := sums[item.ID]; ok {
				return s, nil
			}
			s, err := p.checksum(ctx, filePath(paths, item))
			if err == nil {
				sums[item.ID] = s
			}
			return s, err
		}
		for _, pair := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			a, err := sum(pair.keep)
			var b string
			if err == nil {
				b, err = sum(pair.drop)
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if failures++; failures >= 20 {
					return fmt.Errorf("stopped, 20 files in a row could not be compared: %w", err)
				}
				job.Note("kept, could not be compared", 1)
				job.Progress(1)
				continue
			}
			failures = 0
			if a != b {
				job.Note("kept, the content is different", 1)
				job.Progress(1)
				continue
			}
			same = append(same, pair.drop)
			if tag := originOf(paths[pair.drop.FolderID], tags); tag != "" {
				from[tag] = append(from[tag], pair.keep)
			}
		}
		if len(same) == 0 {
			continue
		}
		if err := p.remove(ctx, job, same, paths, check); err != nil {
			return err
		}
		job.Note("deleted", len(same))
		for tag, keep := range from {
			tagged[tag] = append(tagged[tag], keep...)
		}
		check = false
	}
	return nil
}

// checksum has the NAS compute the MD5 of a file.
func (p *photoPlanner) checksum(ctx context.Context, path string) (string, error) {
	var started struct {
		Task string `json:"taskid"`
	}
	if err := p.client.PhotoCall(ctx, fileMD5, "start", map[string]any{"file_path": path}, &started); err != nil {
		return "", err
	}
	deadline := time.Now().Add(10 * time.Minute)
	for wait := taskPoll / 10; ; wait = min(wait*2, 4*taskPoll) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		var got struct {
			Finished bool   `json:"finished"`
			MD5      string `json:"md5"`
		}
		if err := p.client.PhotoCall(ctx, fileMD5, "status", map[string]any{"taskid": started.Task}, &got); err != nil {
			return "", err
		}
		if got.Finished {
			if len(got.MD5) != 32 {
				return "", fmt.Errorf("no checksum for %s", path)
			}
			return got.MD5, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the checksum of %s takes too long", path)
		}
	}
}

// --- plan_photo_album ---

type photoAlbumInput struct {
	Action  string `json:"action" jsonschema:"create, add, remove, rename, share, unshare or delete"`
	AlbumID int64  `json:"album_id,omitempty" jsonschema:"Album ID from list_photo_albums, for everything but create"`
	Name    string `json:"name,omitempty" jsonschema:"create and rename: the album name"`
	photoSelection
	ShareWith string `json:"share_with,omitempty" jsonschema:"create and share: DSM user name who may see the album; it appears under Shared with me"`
	Role      string `json:"role,omitempty" jsonschema:"What that user may do: view, download (default) or upload"`
}

func (p *photoPlanner) album(ctx context.Context, in photoAlbumInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	albumName, err := "", error(nil)
	if in.Action != "create" {
		if albumName, err = p.albumName(ctx, in.AlbumID); err != nil {
			return fail(err)
		}
	}
	if in.Action == "create" || in.Action == "rename" {
		if in.Name, err = cleanName("the album name", in.Name, 200); err != nil {
			return fail(err)
		}
	}
	member := int64(0)
	if in.Action == "share" || in.Action == "create" && in.ShareWith != "" {
		if in.Role == "" {
			in.Role = "download"
		}
		if !slices.Contains([]string{"view", "download", "upload"}, in.Role) {
			return fail(errors.New("role must be view, download or upload"))
		}
		if member, err = p.userID(ctx, in.ShareWith); err != nil {
			return fail(err)
		}
	}
	items, display := []libItem{}, map[string]any{}
	if in.Action == "create" || in.Action == "add" || in.Action == "remove" {
		if items, err = p.library.selected(ctx, in.photoSelection); err != nil {
			return fail(err)
		}
		if display, _, err = p.describe(ctx, items); err != nil {
			return fail(err)
		}
	}
	display["album"] = cmp.Or(albumName, in.Name)
	summary, risk := "", ""
	switch in.Action {
	case "create":
		summary = fmt.Sprintf("Create the album %q with %d photos", in.Name, len(items))
	case "add":
		summary = fmt.Sprintf("Add %d photos to the album %q", len(items), albumName)
	case "remove":
		summary = fmt.Sprintf("Take %d photos out of the album %q (the photos stay)", len(items), albumName)
	case "rename":
		summary = fmt.Sprintf("Rename the album %q to %q", albumName, in.Name)
	case "share":
		summary = fmt.Sprintf("Share the album %q", albumName)
	case "unshare":
		summary = fmt.Sprintf("Stop sharing the album %q with anyone", albumName)
	case "delete":
		summary, risk = fmt.Sprintf("Delete the album %q (the photos stay)", albumName), "The album itself can't be restored."
	default:
		return fail(errors.New("action must be create, add, remove, rename, share, unshare or delete"))
	}
	if member != 0 {
		display["shared_with"], display["role"] = in.ShareWith, in.Role
		summary += fmt.Sprintf(", shared with %s only (%s)", in.ShareWith, in.Role)
	}
	const albums = "SYNO.Foto.Browse.Album"
	return p.plan(summary, risk, in.Action == "delete", len(items), display, func(ctx context.Context, job *dsm.PhotoJob) error {
		id := in.AlbumID
		switch in.Action {
		case "create":
			var got struct {
				Album struct {
					ID int64 `json:"id"`
				} `json:"album"`
			}
			if err := p.client.PhotoCall(ctx, photoAlbum, "create", map[string]any{"name": in.Name, "item": []int64{}}, &got); err != nil {
				return err
			}
			if id = got.Album.ID; id == 0 {
				return errors.New("Synology Photos did not create the album")
			}
			job.Set("album_id", id)
			if err := p.each(ctx, job, items, fileBatch, photoAlbum, "add_item", "item", map[string]any{"id": id}); err != nil {
				return err
			}
			if member == 0 {
				return nil
			}
			return p.share(ctx, id, member, in.Role)
		case "add":
			return p.each(ctx, job, items, fileBatch, photoAlbum, "add_item", "item", map[string]any{"id": id})
		case "remove":
			return p.each(ctx, job, items, fileBatch, photoAlbum, "delete_item", "item", map[string]any{"id": id})
		case "rename":
			return p.client.PhotoCall(ctx, albums, "set_name", map[string]any{"id": id, "name": in.Name}, nil)
		case "share":
			return p.share(ctx, id, member, in.Role)
		case "unshare":
			return p.client.PhotoCall(ctx, photoShare, "set_shared", map[string]any{"policy": "album", "album_id": id, "enabled": false}, nil)
		default:
			return p.client.PhotoCall(ctx, albums, "delete", map[string]any{"id": []int64{id}}, nil)
		}
	})
}

func (p *photoPlanner) albumName(ctx context.Context, id int64) (string, error) {
	for offset := 0; id > 0; offset += photoPage {
		var got photoAlbumsOutput
		if err := p.client.PhotoCall(ctx, "SYNO.Foto.Browse.Album", "list", map[string]any{"offset": offset, "limit": photoPage}, &got); err != nil {
			return "", err
		}
		for _, a := range got.Albums {
			if a.ID == id {
				return a.Name, nil
			}
		}
		if len(got.Albums) < photoPage {
			break
		}
	}
	return "", errors.New("no album with this album_id, see list_photo_albums")
}

func (p *photoPlanner) userID(ctx context.Context, name string) (int64, error) {
	var got struct {
		List []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"list"`
	}
	if err := p.client.PhotoCall(ctx, "SYNO.Foto.Sharing.Misc", "list_user_group", map[string]any{"team_space_sharable_list": false}, &got); err != nil {
		return 0, err
	}
	known := []string{}
	for _, u := range got.List {
		if u.Type != "user" {
			continue
		}
		if strings.EqualFold(u.Name, strings.TrimSpace(name)) {
			return u.ID, nil
		}
		known = append(known, u.Name)
	}
	return 0, fmt.Errorf("no DSM user %q to share with; there are: %s", name, strings.Join(known, ", "))
}

// share opens an album for one DSM user. It never makes it public.
func (p *photoPlanner) share(ctx context.Context, album, member int64, role string) error {
	var got struct {
		Passphrase string `json:"passphrase"`
	}
	if err := p.client.PhotoCall(ctx, photoShare, "set_shared", map[string]any{"policy": "album", "album_id": album, "enabled": true}, &got); err != nil {
		return err
	}
	if got.Passphrase == "" {
		return errors.New("Synology Photos did not share the album")
	}
	return p.client.PhotoCall(ctx, photoShare, "update", map[string]any{"passphrase": got.Passphrase, "permission": []any{
		map[string]any{"action": "update", "role": role, "member": map[string]any{"type": "user", "id": member}},
	}}, nil)
}

// --- plan_photo_folder ---

type photoFolderInput struct {
	Action         string `json:"action" jsonschema:"create, rename or move"`
	FolderID       int64  `json:"folder_id" jsonschema:"create: the folder to create it in; rename and move: the folder itself. IDs from list_photo_folders"`
	Name           string `json:"name,omitempty" jsonschema:"create and rename: the folder name"`
	TargetFolderID int64  `json:"target_folder_id,omitempty" jsonschema:"move: the folder to move it into"`
}

func (p *photoPlanner) folder(ctx context.Context, in photoFolderInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	wanted := []int64{in.FolderID}
	if in.Action == "move" {
		wanted = append(wanted, in.TargetFolderID)
	}
	if slices.Min(wanted) <= 0 {
		return fail(errors.New("folder_id is required, and target_folder_id to move"))
	}
	paths, err := p.library.paths(ctx, wanted)
	if err != nil {
		return fail(err)
	}
	here, target := paths[in.FolderID], paths[in.TargetFolderID]
	summary := ""
	switch in.Action {
	case "create", "rename":
		if in.Name, err = cleanName("the folder name", in.Name, 200); err != nil {
			return fail(err)
		}
		summary = fmt.Sprintf("Create the folder %q in %s", in.Name, here)
		if in.Action == "rename" {
			summary = fmt.Sprintf("Rename the folder %s to %q", here, in.Name)
		}
	case "move":
		if under(target, []string{here}) >= 0 {
			return fail(errors.New("a folder can't be moved into itself"))
		}
		summary = fmt.Sprintf("Move the folder %s with everything in it into %s", here, target)
	default:
		return fail(errors.New("action must be create, rename or move"))
	}
	risk := ""
	if in.Action != "create" {
		if here == "/" {
			return fail(errors.New("the top folder stays as it is"))
		}
		risk = "Changes the folder on the NAS; paths used elsewhere, such as in backups, change too."
	}
	return p.plan(summary, risk, in.Action != "create", 1, map[string]any{"folder": here, "name": in.Name, "target": target}, func(ctx context.Context, job *dsm.PhotoJob) error {
		var err error
		switch in.Action {
		case "create":
			var got struct {
				Folder struct {
					ID int64 `json:"id"`
				} `json:"folder"`
			}
			if err = p.client.PhotoCall(ctx, fotoFolder, "create", map[string]any{"target_id": in.FolderID, "name": in.Name}, &got); err == nil {
				job.Set("folder_id", got.Folder.ID)
			}
		case "rename":
			err = p.client.PhotoCall(ctx, fotoFolder, "rename", map[string]any{"id": in.FolderID, "name": in.Name}, nil)
		case "move":
			err = p.task(ctx, job, "move", map[string]any{"target_folder_id": in.TargetFolderID, "item_id": []int64{}, "folder_id": []int64{in.FolderID}, "action": "skip"})
		}
		if err == nil {
			job.Progress(1)
		}
		return err
	})
}

// --- plan_photo_people ---

type photoPersonInput struct {
	Action    string  `json:"action" jsonschema:"name, merge, hide or show"`
	PersonIDs []int64 `json:"person_ids" jsonschema:"IDs from list_photo_people. merge: the first one stays, the others are merged into it"`
	Name      string  `json:"name,omitempty" jsonschema:"name and merge: the person's name. Only a name the user gave"`
}

func (p *photoPlanner) people(_ context.Context, in photoPersonInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	const person = "SYNO.FotoTeam.Browse.Person"
	n := len(in.PersonIDs)
	if n == 0 || n > 100 || slices.Min(in.PersonIDs) <= 0 {
		return fail(errors.New("give 1 to 100 person_ids from list_photo_people"))
	}
	if sorted := slices.Sorted(slices.Values(in.PersonIDs)); len(slices.Compact(sorted)) != n {
		return fail(errors.New("a person_id is given twice"))
	}
	var err error
	summary, risk, method, params := "", "", "", map[string]any{}
	switch in.Action {
	case "name", "merge":
		if in.Name, err = cleanName("the person's name", in.Name, 100); err != nil {
			return fail(err)
		}
		if in.Action == "name" {
			if n != 1 {
				return fail(errors.New("name one person at a time, or use merge"))
			}
			method, params = "set", map[string]any{"id": in.PersonIDs[0], "name": in.Name}
			summary = fmt.Sprintf("Name the person %d %q", in.PersonIDs[0], in.Name)
			break
		}
		if n < 2 {
			return fail(errors.New("merge needs at least two people"))
		}
		method, params = "merge", map[string]any{"target_id": in.PersonIDs[0], "merged_id": in.PersonIDs[1:], "name": in.Name}
		summary, risk = fmt.Sprintf("Merge %d people into one named %q", n, in.Name), "Merged people can only be separated again photo by photo."
	case "hide", "show":
		method, params = "show", map[string]any{"id": in.PersonIDs, "show": in.Action == "show"}
		summary = fmt.Sprintf("%s %d people in Synology Photos", strings.ToUpper(in.Action[:1])+in.Action[1:], n)
	default:
		return fail(errors.New("action must be name, merge, hide or show"))
	}
	return p.plan(summary, risk, in.Action == "merge", n, map[string]any{"people": in.PersonIDs, "name": in.Name}, func(ctx context.Context, job *dsm.PhotoJob) error {
		err := p.client.PhotoCall(ctx, person, method, params, nil)
		if err == nil {
			job.Progress(n)
		}
		return err
	})
}
