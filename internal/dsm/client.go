package dsm

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patrickdomnick/synology-mcp/internal/config"
)

const (
	maxResponseBytes = 4 << 20 // 4 MiB safety cap on upstream DSM responses
	discoveryTTL     = 15 * time.Minute
)

var (
	// ErrNotAllowed is returned when a caller requests an (api, method) pair not in the read-only allowlist.
	ErrNotAllowed = errors.New("endpoint is not in the read-only allowlist")
	// ErrInvalidParam is returned when a parameter name, value, or API version is invalid or reserved.
	ErrInvalidParam = errors.New("invalid endpoint parameter or version")
	// ErrAuthFailed is returned when DSM authentication fails and further login attempts are halted.
	ErrAuthFailed = errors.New("DSM authentication failed")
)

var reservedParamKeys = map[string]struct{}{
	"api":                 {},
	"version":             {},
	"method":              {},
	"_sid":                {},
	"account":             {},
	"passwd":              {},
	"password":            {},
	"otp_code":            {},
	"device_id":           {},
	"format":              {},
	"enable_syno_token":   {},
	"enable_device_token": {},
}

// APIError represents an error envelope returned by DSM.
type APIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("DSM API error %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("DSM API error %d", e.Code)
}

func describeDSMError(code int) string {
	switch code {
	case 100:
		return "unknown error"
	case 101:
		return "no parameter of API, method or version"
	case 102:
		return "requested API does not exist"
	case 103:
		return "requested method does not exist"
	case 104:
		return "requested version does not support this functionality"
	case 105:
		return "logged in session does not have permission"
	case 106:
		return "session timeout"
	case 107:
		return "session interrupted by duplicate login"
	case 114:
		return "missing required parameter"
	case 117:
		return "need manager rights for operation"
	case 119:
		return "SID not found or invalid"
	case 400:
		return "no such account or incorrect password"
	case 401:
		return "disabled account"
	case 402:
		return "permission denied"
	case 403:
		return "2-factor authentication code required"
	case 404:
		return "failed to authenticate 2-factor authentication code"
	case 406:
		return "enforced 2-factor authentication"
	case 407:
		return "blocked IP source (auto-block)"
	case 408:
		return "expired password cannot change"
	case 409:
		return "expired password"
	case 410:
		return "password must be changed"
	default:
		return ""
	}
}

func isSessionExpiredCode(code int) bool {
	return code == 106 || code == 107 || code == 119
}

func isAuthFailureCode(code int) bool {
	return code >= 400 && code <= 410
}

// CallResult holds the redacted response from a read-only DSM endpoint call.
type CallResult struct {
	API     string `json:"api"`
	Version int    `json:"version"`
	Method  string `json:"method"`
	Data    any    `json:"data"`
}

// Client communicates with a Synology DSM instance over HTTPS using strictly
// allowlisted endpoints.
type Client struct {
	baseURL     *url.URL
	username    config.Secret
	password    config.Secret
	mcpToken    config.Secret
	allowWrites bool
	httpClient  *http.Client
	log         *slog.Logger
	plans       *planStore
	jobs        photoJobs
	webhookURL  func(ref string) (config.Secret, error)

	authMu      sync.Mutex
	sid         config.Secret
	synoToken   config.Secret
	sessionGen  uint64
	authFailed  bool
	authFailErr error

	discMu       sync.RWMutex
	discovered   map[string]DiscoveredAPI
	discoveredAt time.Time
}

// NewClient creates a DSM client from loaded configuration.
func NewClient(cfg *config.Config, log *slog.Logger) (*Client, error) {
	if cfg == nil || cfg.UpstreamURL == nil {
		return nil, errors.New("SYNOLOGY_URL is not configured")
	}
	if cfg.UpstreamURL.Scheme != "https" {
		return nil, errors.New("SYNOLOGY_URL must use https")
	}
	username := cfg.UpstreamSecrets["synology_username"]
	password := cfg.UpstreamSecrets["synology_password"]
	if username == "" || password == "" {
		return nil, errors.New("synology_username and synology_password are required")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(cfg.UpstreamCA) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(cfg.UpstreamCA) {
			return nil, errors.New("upstream_ca.pem contains no valid PEM certificates")
		}
		tlsCfg.RootCAs = pool
	}

	tr := &http.Transport{
		TLSClientConfig:     tlsCfg,
		MaxIdleConns:        10,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}

	httpClient := &http.Client{
		Transport: tr,
		Timeout:   30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("upstream redirects are refused")
		},
	}

	baseCopy := *cfg.UpstreamURL
	baseCopy.RawQuery = ""
	baseCopy.Fragment = ""

	return &Client{
		baseURL:     &baseCopy,
		username:    username,
		password:    password,
		mcpToken:    cfg.Token,
		allowWrites: cfg.AllowWrites,
		httpClient:  httpClient,
		log:         log,
		plans:       newPlanStore(),
		webhookURL:  cfg.WebhookURL,
	}, nil
}

// Discover queries SYNO.API.Info for every API installed on the NAS and caches the result.
func (c *Client) Discover(ctx context.Context) (map[string]DiscoveredAPI, error) {
	c.discMu.RLock()
	if c.discovered != nil && time.Since(c.discoveredAt) < discoveryTTL {
		cp := copyDiscovered(c.discovered)
		c.discMu.RUnlock()
		return cp, nil
	}
	c.discMu.RUnlock()

	form := url.Values{
		"api":     {"SYNO.API.Info"},
		"version": {"1"},
		"method":  {"query"},
		"query":   {"all"},
	}
	rawData, err := c.doRaw(ctx, "query.cgi", form, "", c.activeSecrets())
	if err != nil {
		return nil, err
	}

	var parsed map[string]struct {
		Path          string `json:"path"`
		MinVersion    int    `json:"minVersion"`
		MaxVersion    int    `json:"maxVersion"`
		RequestFormat string `json:"requestFormat"`
	}
	if err := json.Unmarshal(rawData, &parsed); err != nil {
		return nil, fmt.Errorf("decoding SYNO.API.Info response: %w", err)
	}

	out := make(map[string]DiscoveredAPI, len(parsed))
	for name, info := range parsed {
		out[name] = DiscoveredAPI{
			Name:          name,
			Path:          cleanCGIPath(info.Path, "entry.cgi"),
			MinVersion:    info.MinVersion,
			MaxVersion:    info.MaxVersion,
			RequestFormat: info.RequestFormat,
		}
	}

	c.discMu.Lock()
	c.discovered = out
	c.discoveredAt = time.Now()
	c.discMu.Unlock()

	return copyDiscovered(out), nil
}

func (c *Client) cachedDiscovery(api string) (DiscoveredAPI, bool) {
	c.discMu.RLock()
	defer c.discMu.RUnlock()
	if c.discovered == nil {
		return DiscoveredAPI{}, false
	}
	d, ok := c.discovered[api]
	return d, ok
}

func copyDiscovered(src map[string]DiscoveredAPI) map[string]DiscoveredAPI {
	out := make(map[string]DiscoveredAPI, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// Call executes an allowlisted read-only DSM endpoint.
func (c *Client) Call(ctx context.Context, api string, version int, method string, params map[string]any) (CallResult, error) {
	ep, ok := LookupRead(api, method)
	if !ok {
		if _, isWrite := LookupWrite(api, method); isWrite {
			return CallResult{}, fmt.Errorf("%w: %s %s is a write operation; use plan_write and apply_write", ErrNotAllowed, api, method)
		}
		return CallResult{}, fmt.Errorf("%w: %s %s", ErrNotAllowed, api, method)
	}

	resolvedVersion, cgiPath, form, err := c.prepareEndpoint(ep, version, params)
	if err != nil {
		return CallResult{}, err
	}

	if ep.Unauthenticated {
		rawData, err := c.doRaw(ctx, cgiPath, form, "", c.activeSecrets())
		if err != nil {
			return CallResult{}, err
		}
		data, err := c.decodeData(rawData)
		if err != nil {
			return CallResult{}, err
		}
		return CallResult{API: api, Version: resolvedVersion, Method: method, Data: data}, nil
	}

	data, err := c.execAuthenticatedForm(ctx, cgiPath, form)
	if err != nil {
		return CallResult{}, err
	}
	if isNotificationAPI(api) {
		data = redactNotification(data)
	}
	return CallResult{API: api, Version: resolvedVersion, Method: method, Data: data}, nil
}

func (c *Client) resolveVersionAndPath(ep Endpoint, version int) (int, string, error) {
	if version == 0 {
		version = ep.DefaultVersion
	}
	if version < ep.MinVersion || version > ep.MaxVersion {
		return 0, "", fmt.Errorf("%w: version %d outside catalogued range %d..%d for %s", ErrInvalidParam, version, ep.MinVersion, ep.MaxVersion, ep.API)
	}

	cgiPath := cleanCGIPath(ep.Path, "entry.cgi")
	if disc, ok := c.cachedDiscovery(ep.API); ok {
		if version < disc.MinVersion || version > disc.MaxVersion {
			return 0, "", fmt.Errorf("%w: version %d outside NAS range %d..%d for %s", ErrInvalidParam, version, disc.MinVersion, disc.MaxVersion, ep.API)
		}
		if disc.Path != "" {
			cgiPath = cleanCGIPath(disc.Path, cgiPath)
		}
	}
	return version, cgiPath, nil
}

func (c *Client) prepareEndpoint(ep Endpoint, version int, params map[string]any) (int, string, url.Values, error) {
	if err := validateParams(params); err != nil {
		return 0, "", nil, err
	}

	resolvedVersion, cgiPath, err := c.resolveVersionAndPath(ep, version)
	if err != nil {
		return 0, "", nil, err
	}

	form, err := buildFormValues(ep, resolvedVersion, params)
	if err != nil {
		return 0, "", nil, err
	}
	return resolvedVersion, cgiPath, form, nil
}

func (c *Client) execAuthenticatedForm(ctx context.Context, cgiPath string, form url.Values) (any, error) {
	rawData, err := c.execAuthenticatedRaw(ctx, cgiPath, form)
	if err != nil {
		return nil, err
	}
	return c.decodeData(rawData)
}

// execAuthenticatedRaw returns the answer as it is. Only decodeData removes secrets.
func (c *Client) execAuthenticatedRaw(ctx context.Context, cgiPath string, form url.Values) (json.RawMessage, error) {
	var usedGen uint64
	for attempt := 0; attempt < 2; attempt++ {
		sid, token, gen, err := c.ensureSession(ctx, usedGen)
		if err != nil {
			return nil, err
		}
		usedGen = gen

		callForm := cloneValues(form)
		callForm.Set("_sid", sid.Reveal())

		secrets := []string{c.password.Reveal(), sid.Reveal(), token.Reveal(), c.mcpToken.Reveal()}
		rawData, err := c.doRaw(ctx, cgiPath, callForm, token.Reveal(), secrets)
		if err != nil {
			var apiErr *APIError
			if attempt == 0 && errors.As(err, &apiErr) && isSessionExpiredCode(apiErr.Code) {
				c.log.Info("dsm session expired, re-authenticating", "code", apiErr.Code)
				continue
			}
			return nil, err
		}
		return rawData, nil
	}
	return nil, errors.New("unexpected retry exhaustion")
}

func (c *Client) decodeData(rawData json.RawMessage) (any, error) {
	var decoded any
	if len(rawData) > 0 && string(rawData) != "null" {
		if err := json.Unmarshal(rawData, &decoded); err != nil {
			return nil, fmt.Errorf("decoding DSM data: %w", err)
		}
	}
	return RedactValue(decoded, c.activeSecrets()), nil
}

func validateParams(params map[string]any) error {
	for k := range params {
		if _, reserved := reservedParamKeys[strings.ToLower(strings.TrimSpace(k))]; reserved {
			return fmt.Errorf("%w: parameter %q is managed by the client", ErrInvalidParam, k)
		}
	}
	return nil
}

func buildFormValues(ep Endpoint, version int, params map[string]any) (url.Values, error) {
	form := url.Values{
		"api":     {ep.API},
		"version": {strconv.Itoa(version)},
		"method":  {ep.Method},
	}

	paramSpecs := make(map[string]Param, len(ep.Params))
	for _, p := range ep.Params {
		paramSpecs[p.Name] = p
		if _, exists := params[p.Name]; !exists && p.Default != "" {
			form.Set(p.Name, p.Default)
		}
	}

	for k, v := range params {
		if v == nil {
			continue
		}
		s, err := formatParamValue(v)
		if err != nil {
			return nil, fmt.Errorf("%w: parameter %q: %v", ErrInvalidParam, k, err)
		}
		if spec, ok := paramSpecs[k]; ok && spec.JSONQuote {
			if len(s) < 2 || !strings.HasPrefix(s, `"`) || !strings.HasSuffix(s, `"`) {
				s = strconv.Quote(s)
			}
		}
		form.Set(k, s)
	}

	for _, p := range ep.Params {
		if p.Required && strings.TrimSpace(form.Get(p.Name)) == "" {
			return nil, fmt.Errorf("%w: missing required parameter %q", ErrInvalidParam, p.Name)
		}
	}
	return form, nil
}

func formatParamValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		if math.Trunc(x) == x && !math.IsInf(x, 0) && !math.IsNaN(x) {
			return strconv.FormatInt(int64(x), 10), nil
		}
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case json.Number:
		return x.String(), nil
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
}

func cloneValues(in url.Values) url.Values {
	out := make(url.Values, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func cleanCGIPath(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "/\\?") || strings.Contains(raw, "..") {
		return fallback
	}
	cleaned := path.Base(raw)
	if cleaned == "." || cleaned == ".." || !strings.HasSuffix(cleaned, ".cgi") {
		return fallback
	}
	return cleaned
}

func (c *Client) ensureSession(ctx context.Context, needNewerThan uint64) (config.Secret, config.Secret, uint64, error) {
	c.authMu.Lock()
	defer c.authMu.Unlock()

	if c.authFailed {
		return "", "", 0, c.authFailErr
	}
	if c.sid != "" && c.sessionGen > needNewerThan {
		return c.sid, c.synoToken, c.sessionGen, nil
	}

	// Clear stale session before logging in again.
	c.sid = ""
	c.synoToken = ""

	form := url.Values{
		"api":               {"SYNO.API.Auth"},
		"version":           {"7"},
		"method":            {"login"},
		"account":           {c.username.Reveal()},
		"passwd":            {c.password.Reveal()},
		"format":            {"sid"},
		"enable_syno_token": {"yes"},
	}
	rawData, err := c.doRaw(ctx, "entry.cgi", form, "", c.activeSecretsLocked())
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && isAuthFailureCode(apiErr.Code) {
			c.authFailed = true
			c.authFailErr = fmt.Errorf("%w: %s (further login attempts halted to avoid DSM auto-block)", ErrAuthFailed, apiErr.Error())
			c.log.Error("dsm login failed; halting further attempts", "code", apiErr.Code)
			return "", "", 0, c.authFailErr
		}
		return "", "", 0, err
	}

	var loginData struct {
		SID       string `json:"sid"`
		SynoToken string `json:"synotoken"`
	}
	if err := json.Unmarshal(rawData, &loginData); err != nil || loginData.SID == "" {
		return "", "", 0, errors.New("DSM login response did not include a session ID")
	}

	c.sid = config.Secret(loginData.SID)
	c.synoToken = config.Secret(loginData.SynoToken)
	c.sessionGen++
	c.log.Info("dsm session established")
	return c.sid, c.synoToken, c.sessionGen, nil
}

// Close signs out of any active DSM session.
func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.authMu.Lock()
	sid := c.sid
	token := c.synoToken
	c.sid = ""
	c.synoToken = ""
	c.authMu.Unlock()

	if sid == "" {
		return nil
	}
	form := url.Values{
		"api":     {"SYNO.API.Auth"},
		"version": {"7"},
		"method":  {"logout"},
		"_sid":    {sid.Reveal()},
	}
	secrets := []string{c.password.Reveal(), sid.Reveal(), token.Reveal(), c.mcpToken.Reveal()}
	_, err := c.doRaw(ctx, "entry.cgi", form, token.Reveal(), secrets)
	if err != nil {
		return RedactError(err, secrets...)
	}
	c.log.Info("dsm session closed")
	return nil
}

func (c *Client) activeSecretsLocked() []string {
	return []string{c.password.Reveal(), c.sid.Reveal(), c.synoToken.Reveal(), c.mcpToken.Reveal()}
}

func (c *Client) activeSecrets() []string {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	return c.activeSecretsLocked()
}

func (c *Client) execAuthenticatedMultipart(ctx context.Context, cgiPath string, version int, spec *uploadSpec) (any, error) {
	var usedGen uint64
	for attempt := 0; attempt < 2; attempt++ {
		sid, token, gen, err := c.ensureSession(ctx, usedGen)
		if err != nil {
			return nil, err
		}
		usedGen = gen

		rawData, err := c.doMultipart(ctx, cgiPath, version, spec, sid.Reveal(), token.Reveal())
		if err != nil {
			var apiErr *APIError
			if attempt == 0 && errors.As(err, &apiErr) && isSessionExpiredCode(apiErr.Code) {
				c.log.Info("dsm session expired, re-authenticating", "code", apiErr.Code)
				continue
			}
			return nil, err
		}
		return c.decodeData(rawData)
	}
	return nil, errors.New("unexpected retry exhaustion")
}

func (c *Client) doMultipart(ctx context.Context, cgiPath string, version int, spec *uploadSpec, sid, synoToken string) (json.RawMessage, error) {
	secrets := []string{c.password.Reveal(), sid, synoToken, c.mcpToken.Reveal()}
	var bodyBuf bytes.Buffer
	mw := multipart.NewWriter(&bodyBuf)
	// DSM SYNO.FileStation.Upload requires all form fields before the file part.
	fields := []struct{ k, v string }{
		{"api", "SYNO.FileStation.Upload"},
		{"version", strconv.Itoa(version)},
		{"method", "upload"},
		{"path", spec.Path},
		{"create_parents", strconv.FormatBool(spec.CreateParents)},
		{"overwrite", strconv.FormatBool(spec.Overwrite)},
		{"_sid", sid},
	}
	for _, f := range fields {
		if err := mw.WriteField(f.k, f.v); err != nil {
			return nil, RedactError(err, secrets...)
		}
	}
	part, err := mw.CreateFormFile("file", spec.Filename)
	if err != nil {
		return nil, RedactError(err, secrets...)
	}
	if _, err := io.WriteString(part, spec.Content); err != nil {
		return nil, RedactError(err, secrets...)
	}
	if err := mw.Close(); err != nil {
		return nil, RedactError(err, secrets...)
	}

	u := *c.baseURL
	u.Path = strings.TrimRight(c.baseURL.Path, "/") + "/webapi/" + cgiPath

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &bodyBuf)
	if err != nil {
		return nil, RedactError(err, secrets...)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if synoToken != "" {
		req.Header.Set("X-SYNO-TOKEN", synoToken)
	}
	if sid != "" {
		req.Header.Set("Cookie", "id="+sid)
	}
	return c.executeEnvelopeRequest(req, secrets)
}

func (c *Client) doRaw(ctx context.Context, cgiPath string, form url.Values, synoToken string, secrets []string) (json.RawMessage, error) {
	u := *c.baseURL
	u.Path = strings.TrimRight(c.baseURL.Path, "/") + "/webapi/" + cgiPath

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, RedactError(err, secrets...)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if synoToken != "" {
		req.Header.Set("X-SYNO-TOKEN", synoToken)
	}
	return c.executeEnvelopeRequest(req, secrets)
}

func (c *Client) executeEnvelopeRequest(req *http.Request, secrets []string) (json.RawMessage, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, RedactError(err, secrets...)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, RedactError(err, secrets...)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("upstream response exceeded %d bytes", maxResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.New("upstream returned invalid JSON")
	}
	if !envelope.Success {
		code := 0
		if envelope.Error != nil {
			code = envelope.Error.Code
		}
		return nil, &APIError{Code: code, Message: describeDSMError(code)}
	}
	return envelope.Data, nil
}
