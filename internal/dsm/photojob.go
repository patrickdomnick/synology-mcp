package dsm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	// photoPlanTTL is longer than for other plans: a plan can cover thousands of
	// photos, and people look at such a plan before they approve it.
	photoPlanTTL = 30 * time.Minute
	// photoJobWait is how long apply_write waits before it leaves a job running.
	photoJobWait = 40 * time.Second
	photoJobMax  = 24 * time.Hour
)

// photoCalls are the DSM methods photo jobs may use, with their version. They are not
// in the catalogue: several of them can do more than the photo tools offer, and
// plan_write would pass any parameter on.
var photoCalls = map[string]int{
	"SYNO.FotoTeam.Browse.Item list":           7,
	"SYNO.FotoTeam.Browse.Item get":            7,
	"SYNO.FotoTeam.Search.Search list_item":    7,
	"SYNO.FotoTeam.Browse.Folder list":         2,
	"SYNO.FotoTeam.Browse.Folder get":          2,
	"SYNO.FotoTeam.Browse.Person list":         1,
	"SYNO.FotoTeam.Browse.GeneralTag list":     2,
	"SYNO.Foto.Browse.Album list":              4,
	"SYNO.FotoTeam.Browse.Item set":            7,
	"SYNO.FotoTeam.Browse.Item add_tag":        7,
	"SYNO.FotoTeam.Browse.Item remove_tag":     7,
	"SYNO.FotoTeam.Browse.GeneralTag create":   2,
	"SYNO.FotoTeam.Browse.Folder create":       1,
	"SYNO.FotoTeam.Browse.Folder rename":       1,
	"SYNO.FotoTeam.Browse.Person set":          1,
	"SYNO.FotoTeam.Browse.Person merge":        2,
	"SYNO.FotoTeam.Browse.Person show":         1,
	"SYNO.FotoTeam.BackgroundTask.File move":   1,
	"SYNO.FotoTeam.BackgroundTask.File delete": 1,
	"SYNO.Foto.BackgroundTask.Info get_status": 1,
	"SYNO.Foto.Browse.NormalAlbum create":      1,
	"SYNO.Foto.Browse.NormalAlbum add_item":    1,
	"SYNO.Foto.Browse.NormalAlbum delete_item": 1,
	"SYNO.Foto.Browse.Album set_name":          1,
	"SYNO.Foto.Browse.Album delete":            1,
	"SYNO.Foto.Sharing.Passphrase set_shared":  1,
	"SYNO.Foto.Sharing.Passphrase update":      1,
	"SYNO.Foto.Sharing.Misc list_user_group":   1,
	"SYNO.FileStation.MD5 start":               2,
	"SYNO.FileStation.MD5 status":              2,
	"SYNO.FileStation.List getinfo":            2,
	"SYNO.FileStation.List list":               2,
	"SYNO.FileStation.CopyMove start":          3,
	"SYNO.FileStation.CopyMove status":         3,
	"SYNO.FileStation.Rename rename":           2,
	"SYNO.FileStation.CreateFolder create":     2,
}

// photoReads are the methods in photoCalls that change nothing, except for CopyMove.
var photoReads = []string{"list", "get", "list_item", "list_user_group", "get_status", "start", "status", "getinfo"}

// PhotoJob is one approved change to the photo library. It may outlive the request
// that started it.
type PhotoJob struct {
	mu      sync.Mutex
	id      string
	summary string
	total   int
	done    int
	notes   map[string]int
	result  map[string]any
	err     error
	started time.Time
	ended   time.Time
	cancel  context.CancelFunc
	finish  chan struct{}
}

// Progress adds n finished items.
func (j *PhotoJob) Progress(n int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.done += n
}

// Note counts something the user should know about, such as a skipped item.
func (j *PhotoJob) Note(what string, n int) {
	if n <= 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.notes[what] += n
}

// Set stores a result, such as the ID of a new album.
func (j *PhotoJob) Set(key string, value any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.result[key] = value
}

// PhotoJobStatus is what is known about a job.
type PhotoJobStatus struct {
	JobID   string         `json:"job_id"`
	Summary string         `json:"summary"`
	State   string         `json:"state"`
	Total   int            `json:"total"`
	Done    int            `json:"done"`
	Notes   map[string]int `json:"notes,omitempty"`
	Result  map[string]any `json:"result,omitempty"`
	Error   string         `json:"error,omitempty"`
	Started time.Time      `json:"started"`
	Seconds int            `json:"seconds"`
	Hint    string         `json:"hint,omitempty"`
}

func (j *PhotoJob) status() PhotoJobStatus {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := PhotoJobStatus{JobID: j.id, Summary: j.summary, State: "running", Total: j.total, Done: j.done, Started: j.started.UTC()}
	end := time.Now()
	if !j.ended.IsZero() {
		end = j.ended
		s.State = "done"
		if j.err != nil {
			s.State, s.Error = "failed", j.err.Error()
			if errors.Is(j.err, context.Canceled) {
				s.State = "stopped"
			}
			s.Hint = "What was done before stays done."
		}
	} else {
		s.Hint = "It goes on by itself. Ask photo_job for progress; a restart of this server stops it."
	}
	s.Seconds = int(end.Sub(j.started).Seconds())
	s.Notes, s.Result = map[string]int{}, map[string]any{}
	for k, v := range j.notes {
		s.Notes[k] = v
	}
	for k, v := range j.result {
		s.Result[k] = v
	}
	return s
}

// PhotoWork carries out an approved plan.
type PhotoWork func(ctx context.Context, job *PhotoJob) error

type photoJobs struct {
	mu   sync.Mutex
	last *PhotoJob
}

// PlanPhotoJob stages a change to the photo library. Nothing runs before ApplyWrite.
func (c *Client) PlanPhotoJob(summary, risk string, destructive bool, total int, display map[string]any, work PhotoWork) (WritePlan, error) {
	return c.PlanJob("Synology Photos", summary, risk, destructive, total, display, work)
}

// PlanJob stages a change that takes several requests. Photo and file jobs share one
// queue: only one runs at a time.
func (c *Client) PlanJob(api, summary, risk string, destructive bool, total int, display map[string]any, work PhotoWork) (WritePlan, error) {
	if !c.WritesEnabled() {
		return WritePlan{}, ErrWritesDisabled
	}
	shown, _ := RedactValue(display, c.activeSecrets()).(map[string]any)
	return c.plans.add(Endpoint{API: api, Method: "job", Summary: summary, Destructive: destructive, RiskNote: risk}, 0, shown,
		pendingPlan{job: work, total: total, ttl: photoPlanTTL})
}

// startPhotoJob runs one job at a time and waits a little, so that short ones are
// finished when the answer arrives.
func (c *Client) startPhotoJob(ctx context.Context, item pendingPlan) (PhotoJobStatus, error) {
	c.jobs.mu.Lock()
	if last := c.jobs.last; last != nil {
		select {
		case <-last.finish:
		default:
			c.jobs.mu.Unlock()
			return PhotoJobStatus{}, fmt.Errorf("another photo job is still running (%s); plan this again when it is done", last.id)
		}
	}
	id := make([]byte, 4)
	if _, err := rand.Read(id); err != nil {
		c.jobs.mu.Unlock()
		return PhotoJobStatus{}, err
	}
	run, cancel := context.WithTimeout(context.Background(), photoJobMax)
	job := &PhotoJob{id: hex.EncodeToString(id), summary: item.plan.Summary, total: item.total, notes: map[string]int{},
		result: map[string]any{}, started: time.Now(), cancel: cancel, finish: make(chan struct{})}
	c.jobs.last = job
	c.jobs.mu.Unlock()

	go func() {
		defer cancel()
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("internal error: %v", r)
				}
			}()
			return item.job(run, job)
		}()
		// A request that was under way when the job was stopped fails with its own
		// error, which need not mention the stop.
		if err != nil && errors.Is(run.Err(), context.Canceled) {
			err = context.Canceled
		}
		job.mu.Lock()
		job.err, job.ended = err, time.Now()
		job.mu.Unlock()
		c.log.Info("photo job ended", "job_id", job.id, "failed", err != nil)
		close(job.finish)
	}()
	select {
	case <-job.finish:
	case <-ctx.Done():
	case <-time.After(photoJobWait):
	}
	return job.status(), nil
}

// PhotoJobStatus reports the latest job; stop ends it after the current request.
func (c *Client) PhotoJobStatus(stop bool) (PhotoJobStatus, bool) {
	c.jobs.mu.Lock()
	job := c.jobs.last
	c.jobs.mu.Unlock()
	if job == nil {
		return PhotoJobStatus{}, false
	}
	if stop {
		job.cancel()
		select {
		case <-job.finish:
		case <-time.After(10 * time.Second):
		}
	}
	return job.status(), true
}

// PhotoCall sends one of the fixed photo requests. Parameters are sent as JSON.
func (c *Client) PhotoCall(ctx context.Context, api, method string, params map[string]any, out any) error {
	version, ok := photoCalls[api+" "+method]
	if !ok {
		return fmt.Errorf("%w: %s %s", ErrNotAllowed, api, method)
	}
	if !c.WritesEnabled() && (!slices.Contains(photoReads, method) || api == "SYNO.FileStation.CopyMove") {
		return ErrWritesDisabled
	}
	form := url.Values{"api": {api}, "version": {strconv.Itoa(version)}, "method": {method}}
	for name, value := range params {
		text, err := json.Marshal(value)
		if err != nil {
			return err
		}
		form.Set(name, string(text))
	}
	raw, err := c.execAuthenticatedRaw(ctx, "entry.cgi", form)
	if err != nil {
		return fmt.Errorf("%s %s: %w", api, method, err)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}
