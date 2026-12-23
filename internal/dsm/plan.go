package dsm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	planTTL         = 5 * time.Minute
	maxPendingPlans = 64
	maxUploadBytes  = 256 * 1024
)

var (
	// ErrWritesDisabled is returned when a write operation is attempted while ALLOW_WRITES is false.
	ErrWritesDisabled = errors.New("writes are disabled (set ALLOW_WRITES=true to enable)")
	// ErrPlanNotFound is returned when apply_write references an unknown or already-used plan ID.
	ErrPlanNotFound = errors.New("write plan not found or already applied")
	// ErrPlanExpired is returned when apply_write references a plan past its expiration time.
	ErrPlanExpired = errors.New("write plan has expired; call plan_write again")
)

// WritePlan describes a staged DSM write operation waiting for explicit user approval.
type WritePlan struct {
	PlanID      string         `json:"plan_id"`
	API         string         `json:"api"`
	Version     int            `json:"version"`
	Method      string         `json:"method"`
	Path        string         `json:"path"`
	Params      map[string]any `json:"params,omitempty"`
	Summary     string         `json:"summary"`
	NeedsAdmin  bool           `json:"needs_admin"`
	Destructive bool           `json:"destructive"`
	RiskNote    string         `json:"risk_note,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	ExpiresAt   time.Time      `json:"expires_at"`
}

// ApplyResult holds the redacted response from applying an approved write plan.
type ApplyResult struct {
	PlanID  string `json:"plan_id"`
	API     string `json:"api"`
	Version int    `json:"version"`
	Method  string `json:"method"`
	Data    any    `json:"data"`
}

type uploadSpec struct {
	Path          string
	Filename      string
	Content       string
	Overwrite     bool
	CreateParents bool
}

type pendingPlan struct {
	plan    WritePlan
	cgiPath string
	form    url.Values
	upload  *uploadSpec
	// webhookRef names the secret URL to add to form when applying.
	webhookRef string
	// batches replaces form when one plan needs several requests.
	batches []url.Values
}

type planStore struct {
	mu    sync.Mutex
	plans map[string]pendingPlan
	now   func() time.Time
}

func newPlanStore() *planStore {
	return &planStore{
		plans: make(map[string]pendingPlan),
		now:   time.Now,
	}
}

func (s *planStore) put(ep Endpoint, version int, cgiPath string, form url.Values, upload *uploadSpec, webhookRef string, displayParams map[string]any) (WritePlan, error) {
	return s.add(ep, version, displayParams, pendingPlan{cgiPath: cgiPath, form: cloneValues(form), upload: upload, webhookRef: webhookRef})
}

func (s *planStore) putBatches(ep Endpoint, version int, cgiPath string, batches []url.Values, displayParams map[string]any) (WritePlan, error) {
	return s.add(ep, version, displayParams, pendingPlan{cgiPath: cgiPath, batches: batches})
}

func (s *planStore) add(ep Endpoint, version int, displayParams map[string]any, item pendingPlan) (WritePlan, error) {
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return WritePlan{}, fmt.Errorf("generating plan ID: %w", err)
	}
	id := hex.EncodeToString(idBytes)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	s.pruneExpiredLocked(now)
	if len(s.plans) >= maxPendingPlans {
		return WritePlan{}, errors.New("too many pending write plans; wait for existing plans to expire or apply them")
	}

	wp := WritePlan{
		PlanID:      id,
		API:         ep.API,
		Version:     version,
		Method:      ep.Method,
		Path:        item.cgiPath,
		Params:      displayParams,
		Summary:     ep.Summary,
		NeedsAdmin:  ep.NeedsAdmin,
		Destructive: ep.Destructive,
		RiskNote:    ep.RiskNote,
		CreatedAt:   now,
		ExpiresAt:   now.Add(planTTL),
	}
	item.plan = wp
	s.plans[id] = item
	return wp, nil
}

func (s *planStore) take(planID string) (pendingPlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	item, ok := s.plans[planID]
	if !ok {
		return pendingPlan{}, ErrPlanNotFound
	}
	delete(s.plans, planID)
	if now.After(item.plan.ExpiresAt) {
		return pendingPlan{}, ErrPlanExpired
	}
	return item, nil
}

func (s *planStore) pruneExpiredLocked(now time.Time) {
	for id, item := range s.plans {
		if now.After(item.plan.ExpiresAt) {
			delete(s.plans, id)
		}
	}
}

// WritesEnabled reports whether two-step write planning and execution are enabled.
func (c *Client) WritesEnabled() bool {
	return c != nil && c.allowWrites
}

// PlanWrite validates and stages an allowlisted write operation without calling DSM.
func (c *Client) PlanWrite(_ context.Context, api string, version int, method string, params map[string]any) (WritePlan, error) {
	if !c.WritesEnabled() {
		return WritePlan{}, ErrWritesDisabled
	}

	ep, ok := LookupWrite(api, method)
	if !ok {
		if _, isRead := LookupRead(api, method); isRead {
			return WritePlan{}, fmt.Errorf("%w: %s %s is a read-only endpoint; use call_endpoint", ErrNotAllowed, api, method)
		}
		return WritePlan{}, fmt.Errorf("%w: %s %s is not in the write allowlist", ErrNotAllowed, api, method)
	}
	if containsRedactionMarker(params) {
		return WritePlan{}, fmt.Errorf("%w: a parameter contains %q; responses hide secrets this way, so writing it back would replace real values. Send the full values instead", ErrInvalidParam, redacted)
	}

	if ep.MultipartUpload {
		resolvedVersion, cgiPath, err := c.resolveVersionAndPath(ep, version)
		if err != nil {
			return WritePlan{}, err
		}
		if err := validateParams(params); err != nil {
			return WritePlan{}, err
		}
		spec, display, err := c.prepareUpload(params)
		if err != nil {
			return WritePlan{}, err
		}
		return c.plans.put(ep, resolvedVersion, cgiPath, nil, spec, "", display)
	}

	if ep.WebhookConfig {
		resolvedVersion, cgiPath, form, ref, display, err := c.prepareWebhook(ep, version, params)
		if err != nil {
			return WritePlan{}, err
		}
		redactedDisplay, _ := RedactValue(display, c.activeSecrets()).(map[string]any)
		return c.plans.put(ep, resolvedVersion, cgiPath, form, nil, ref, redactedDisplay)
	}

	resolvedVersion, cgiPath, form, err := c.prepareEndpoint(ep, version, params)
	if err != nil {
		return WritePlan{}, err
	}

	display := make(map[string]any, len(params))
	for k, v := range params {
		display[k] = v
	}
	redactedDisplay, _ := RedactValue(display, c.activeSecrets()).(map[string]any)
	return c.plans.put(ep, resolvedVersion, cgiPath, form, nil, "", redactedDisplay)
}

func (c *Client) prepareUpload(params map[string]any) (*uploadSpec, map[string]any, error) {
	destPath, ok := params["path"].(string)
	if !ok || strings.TrimSpace(destPath) == "" {
		return nil, nil, fmt.Errorf("%w: missing required parameter %q", ErrInvalidParam, "path")
	}
	destPath = strings.TrimSpace(destPath)
	if !strings.HasPrefix(destPath, "/") || strings.ContainsAny(destPath, "\\\x00") || hasDotDotSegment(destPath) {
		return nil, nil, fmt.Errorf("%w: invalid upload path %q", ErrInvalidParam, destPath)
	}

	filename, ok := params["filename"].(string)
	if !ok || strings.TrimSpace(filename) == "" {
		return nil, nil, fmt.Errorf("%w: missing required parameter %q", ErrInvalidParam, "filename")
	}
	filename = strings.TrimSpace(filename)
	if filename == "." || filename == ".." || strings.ContainsAny(filename, "/\\\x00") {
		return nil, nil, fmt.Errorf("%w: invalid upload filename %q", ErrInvalidParam, filename)
	}

	content, ok := params["content"].(string)
	if !ok {
		return nil, nil, fmt.Errorf("%w: missing required string parameter %q", ErrInvalidParam, "content")
	}
	if len(content) > maxUploadBytes {
		return nil, nil, fmt.Errorf("%w: upload content exceeds %d bytes", ErrInvalidParam, maxUploadBytes)
	}

	overwrite, err := optionalBoolParam(params, "overwrite", true)
	if err != nil {
		return nil, nil, err
	}
	createParents, err := optionalBoolParam(params, "create_parents", false)
	if err != nil {
		return nil, nil, err
	}

	spec := &uploadSpec{
		Path:          destPath,
		Filename:      filename,
		Content:       content,
		Overwrite:     overwrite,
		CreateParents: createParents,
	}

	preview := redacted
	if !isSensitiveUploadTarget(destPath, filename) {
		scrubbed, _ := RedactValue(content, c.activeSecrets()).(string)
		if len(scrubbed) > 2048 {
			scrubbed = scrubbed[:2048] + "...[truncated]"
		}
		preview = scrubbed
	}

	display := map[string]any{
		"path":           destPath,
		"filename":       filename,
		"overwrite":      overwrite,
		"create_parents": createParents,
		"content_bytes":  len(content),
		"content":        preview,
	}
	return spec, display, nil
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isSensitiveUploadTarget(destPath, filename string) bool {
	lowerPath := strings.ToLower(destPath)
	if strings.HasPrefix(lowerPath, "/secrets") || strings.Contains(lowerPath, "/secrets/") {
		return true
	}
	base := strings.ToLower(filename)
	if base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example") {
		return true
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".pem", ".key", ".p12", ".pfx", ".jks":
		return true
	}
	return false
}

func optionalBoolParam(params map[string]any, key string, def bool) (bool, error) {
	raw, exists := params[key]
	if !exists || raw == nil {
		return def, nil
	}
	switch v := raw.(type) {
	case bool:
		return v, nil
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return false, fmt.Errorf("%w: parameter %q must be boolean", ErrInvalidParam, key)
		}
		return b, nil
	default:
		return false, fmt.Errorf("%w: parameter %q must be boolean", ErrInvalidParam, key)
	}
}

// ApplyWrite executes a previously staged write plan exactly once.
func (c *Client) ApplyWrite(ctx context.Context, planID string) (ApplyResult, error) {
	if !c.WritesEnabled() {
		return ApplyResult{}, ErrWritesDisabled
	}
	if planID == "" {
		return ApplyResult{}, fmt.Errorf("%w: plan_id is required", ErrInvalidParam)
	}

	item, err := c.plans.take(planID)
	if err != nil {
		return ApplyResult{}, err
	}

	if item.webhookRef != "" {
		if err := c.resolveWebhookURL(item.form, item.webhookRef); err != nil {
			return ApplyResult{}, fmt.Errorf("nothing was sent to DSM: %w", err)
		}
	}

	c.log.Info("applying approved write plan",
		"plan_id", item.plan.PlanID,
		"api", item.plan.API,
		"version", item.plan.Version,
		"method", item.plan.Method,
	)

	var data any
	if item.batches != nil {
		data, err = c.applyBatches(ctx, item)
	} else if item.upload != nil {
		data, err = c.execAuthenticatedMultipart(ctx, item.cgiPath, item.plan.Version, item.upload)
	} else {
		data, err = c.execAuthenticatedForm(ctx, item.cgiPath, item.form)
	}
	if err != nil {
		return ApplyResult{}, err
	}

	if isNotificationAPI(item.plan.API) {
		data = redactNotification(data)
	}

	return ApplyResult{
		PlanID:  item.plan.PlanID,
		API:     item.plan.API,
		Version: item.plan.Version,
		Method:  item.plan.Method,
		Data:    data,
	}, nil
}

// containsRedactionMarker reports whether any string in params carries the
// redaction marker, as happens when a caller edits a redacted response (such
// as a compose.yaml from SYNO.Docker.Project get) and sends it back.
func containsRedactionMarker(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, redacted)
	case map[string]any:
		for _, val := range x {
			if containsRedactionMarker(val) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if containsRedactionMarker(val) {
				return true
			}
		}
	}
	return false
}
