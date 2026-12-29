package server

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
)

const (
	fileRename = "SYNO.FileStation.Rename"
	fileFolder = "SYNO.FileStation.CreateFolder"

	mostFileMoves = 50
	riskFiles     = "Moves files on the NAS; a sync such as Cloud Sync carries that on to the cloud. Nothing is deleted or overwritten: a file whose new name is taken stays where it is."
)

// fileMovePause lets Cloud Sync carry the new name to the cloud before the file moves on.
// Both within a second arrive there as a new file and a deletion, which loses share
// links and older versions.
var fileMovePause = 15 * time.Second

// fileMover moves single files inside the folders that the settings name.
type fileMover struct {
	*photoPlanner
	folders []string
}

func registerFileMoves(s *mcp.Server, cfg *config.Config, client *dsm.Client, planOnly *mcp.ToolAnnotations) {
	if len(cfg.FileFolders) == 0 {
		return
	}
	m := &fileMover{&photoPlanner{client: client}, cfg.FileFolders}
	addPhotoPlan(s, cfg, client, planOnly, "plan_file_move",
		"Stage moving or renaming single files in the folders that FILE_FOLDERS allows. Never overwrites, never deletes. A missing target folder is created if its parent exists.", m.plan)
}

type fileMoveItem struct {
	From     string `json:"from" jsonschema:"File Station path of the file, such as /homes/ada/Documents/Inbox/scan.pdf"`
	To       string `json:"to" jsonschema:"New path with file name. The ending stays the same"`
	Size     *int64 `json:"size,omitempty" jsonschema:"Move it only if it still has this many bytes"`
	Modified *int64 `json:"modified,omitempty" jsonschema:"Move it only if it was last changed at this time, in Unix seconds"`
}

type fileMoveInput struct {
	Moves []fileMoveItem `json:"moves" jsonschema:"1 to 50 files"`
}

type fileInfo struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Dir        *bool  `json:"isdir"`
	Code       int    `json:"code"`
	Additional struct {
		Size int64 `json:"size"`
		Time struct {
			Modified int64 `json:"mtime"`
		} `json:"time"`
	} `json:"additional"`
}

// info returns nil if there is nothing at a path.
func (m *fileMover) info(ctx context.Context, file string) (*fileInfo, error) {
	var got struct {
		Files []fileInfo `json:"files"`
	}
	if err := m.client.PhotoCall(ctx, fileList, "getinfo", map[string]any{"path": []string{file}, "additional": []string{"size", "time"}}, &got); err != nil {
		return nil, err
	}
	if len(got.Files) != 1 || got.Files[0].Code != 0 || got.Files[0].Dir == nil {
		return nil, nil
	}
	return &got.Files[0], nil
}

// taken finds an entry whose name is the same for Windows and OneDrive, where upper
// and lower case make no difference.
func (m *fileMover) taken(ctx context.Context, dir, name, except string) (bool, error) {
	for offset := 0; ; offset += filePage {
		var got struct {
			Files []fileInfo `json:"files"`
		}
		if err := m.client.PhotoCall(ctx, fileList, "list", map[string]any{"folder_path": dir, "offset": offset, "limit": filePage}, &got); err != nil {
			return false, fmt.Errorf("listing %s: %w", dir, err)
		}
		for _, f := range got.Files {
			if strings.EqualFold(f.Name, name) && dir+"/"+f.Name != except {
				return true, nil
			}
		}
		if len(got.Files) < filePage {
			return false, nil
		}
	}
}

// allowed checks a path and returns the folder of the settings it lies in.
func (m *fileMover) allowed(file string) (string, error) {
	if !strings.HasPrefix(file, "/") {
		return "", fmt.Errorf("the path %q must start with /", file)
	}
	clean, err := cleanPath(file)
	if err != nil {
		return "", err
	}
	if clean != file {
		return "", fmt.Errorf("the path %q can't be used", file)
	}
	for _, folder := range m.folders {
		if strings.HasPrefix(file, folder+"/") {
			return folder, nil
		}
	}
	return "", fmt.Errorf("%q is not in a folder that FILE_FOLDERS allows", file)
}

// newName refuses what OneDrive and Windows can't store.
func newName(name string) error {
	if strings.ContainsAny(name, `"*:<>?|`) || strings.HasSuffix(name, ".") || strings.HasPrefix(name, "~$") || len(name) > 240 ||
		strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return fmt.Errorf("the name %q can't be stored everywhere", name)
	}
	return nil
}

// ready checks one move against what is on the NAS right now.
func (m *fileMover) ready(ctx context.Context, move fileMoveItem) error {
	file, err := m.info(ctx, move.From)
	if err != nil {
		return err
	}
	if file == nil || *file.Dir {
		return fmt.Errorf("there is no file %s", move.From)
	}
	if move.Size != nil && file.Additional.Size != *move.Size || move.Modified != nil && file.Additional.Time.Modified != *move.Modified {
		return fmt.Errorf("%s has changed", move.From)
	}
	dir := path.Dir(move.To)
	folder, err := m.info(ctx, dir)
	if err != nil {
		return err
	}
	if folder == nil {
		if parent, err := m.info(ctx, path.Dir(dir)); err != nil || parent == nil || !*parent.Dir {
			return errors.Join(fmt.Errorf("there is no folder %s", path.Dir(dir)), err)
		}
		taken, err := m.taken(ctx, path.Dir(dir), path.Base(dir), "")
		if err == nil && taken {
			err = fmt.Errorf("%s is there with other upper and lower case", dir)
		}
		return err
	}
	if !*folder.Dir {
		return fmt.Errorf("%s is no folder", dir)
	}
	taken, err := m.taken(ctx, dir, path.Base(move.To), move.From)
	if err == nil && taken {
		err = fmt.Errorf("the name %s is taken", move.To)
	}
	return err
}

func (m *fileMover) plan(ctx context.Context, in fileMoveInput) (*mcp.CallToolResult, planWriteOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, planWriteOutput, error) { return nil, planWriteOutput{}, err }
	if len(in.Moves) == 0 || len(in.Moves) > mostFileMoves {
		return fail(fmt.Errorf("give 1 to %d moves", mostFileMoves))
	}
	var used, shown []string
	for _, move := range in.Moves {
		from, err := m.allowed(move.From)
		if err != nil {
			return fail(err)
		}
		to, err := m.allowed(move.To)
		if err != nil {
			return fail(err)
		}
		switch {
		case from != to:
			return fail(errors.New("a file can't leave its folder of FILE_FOLDERS"))
		case move.From == move.To:
			return fail(fmt.Errorf("%s is already in its place", move.From))
		case !strings.EqualFold(path.Ext(move.From), path.Ext(move.To)):
			return fail(fmt.Errorf("the ending of %s must stay the same", move.From))
		case slices.Contains(used, strings.ToLower(move.From)) || slices.Contains(used, strings.ToLower(move.To)):
			return fail(fmt.Errorf("%s is given twice", move.From))
		}
		if err := errors.Join(newName(path.Base(move.To)), newName(path.Base(path.Dir(move.To)))); err != nil {
			return fail(err)
		}
		if err := m.ready(ctx, move); err != nil {
			return fail(err)
		}
		used = append(used, strings.ToLower(move.From), strings.ToLower(move.To))
		shown = append(shown, move.From+" → "+move.To)
	}
	plan, err := m.client.PlanJob("SYNO.FileStation", fmt.Sprintf("Move %d files", len(in.Moves)), riskFiles, false, len(in.Moves), map[string]any{"moves": shown},
		func(ctx context.Context, job *dsm.PhotoJob) error {
			for _, move := range in.Moves {
				if err := m.ready(ctx, move); err != nil {
					return err
				}
				if err := m.move(ctx, move); err != nil {
					return err
				}
				job.Progress(1)
			}
			return nil
		})
	if err != nil {
		return fail(err)
	}
	return nil, planWriteOutput{Plan: plan, NextStep: nextPhoto}, nil
}

func (m *fileMover) rename(ctx context.Context, file, name string) error {
	return m.client.PhotoCall(ctx, fileRename, "rename", map[string]any{"path": []string{file}, "name": []string{name}}, nil)
}

// move gives the file its new name first, because File Station can't do both at once,
// and gives the old one back if moving fails.
func (m *fileMover) move(ctx context.Context, move fileMoveItem) error {
	oldDir, newDir, name := path.Dir(move.From), path.Dir(move.To), path.Base(move.To)
	at := move.From
	if name != path.Base(move.From) {
		if taken, err := m.taken(ctx, oldDir, name, move.From); err != nil || taken {
			return errors.Join(fmt.Errorf("%s can't be renamed to %s", move.From, name), err)
		}
		if err := m.rename(ctx, move.From, name); err != nil {
			return err
		}
		at = oldDir + "/" + name
	}
	if oldDir != newDir {
		err := func() error {
			if there, err := m.info(ctx, newDir); err != nil {
				return err
			} else if there == nil {
				if err := m.client.PhotoCall(ctx, fileFolder, "create", map[string]any{"folder_path": []string{path.Dir(newDir)}, "name": []string{path.Base(newDir)}, "force_parent": false}, nil); err != nil {
					return err
				}
			}
			if at != move.From {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(fileMovePause):
				}
			}
			return m.moveFile(ctx, at, newDir)
		}()
		if err != nil {
			// Also if the job was stopped: a file must not stay between its two names.
			back, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if still, _ := m.info(back, at); still != nil && at != move.From {
				err = errors.Join(err, m.rename(back, at, path.Base(move.From)))
			}
			return err
		}
	}
	there, err := m.info(ctx, move.To)
	if err != nil {
		return err
	}
	if there == nil || move.Size != nil && there.Additional.Size != *move.Size {
		return fmt.Errorf("%s did not arrive as %s", move.From, move.To)
	}
	return nil
}
