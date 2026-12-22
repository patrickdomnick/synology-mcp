package dsm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxImageBytes bounds a preview image. DSM's largest preview is well below this.
const maxImageBytes = 8 << 20

// photoAdditional asks Synology Photos for what a search result needs.
const photoAdditional = `["thumbnail","resolution","address","person"]`

// photoCatalog lists the reads allowed in Synology Photos. Only the Shared Space
// (SYNO.FotoTeam) is here: a personal library is visible to its owner alone.
var photoCatalog = []Endpoint{
	{
		API: "SYNO.FotoTeam.Browse.Folder", Method: "list", MinVersion: 1, MaxVersion: 2, DefaultVersion: 2,
		Path: "entry.cgi", Category: "photos",
		Summary:    "List the subfolders of a Synology Photos Shared Space folder",
		Pagination: &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 200, MaxLimit: 1000, ResultKey: "list"},
		Params: []Param{
			{Name: "id", Type: "integer", Required: true, Description: "Folder ID. Get the root with method get and id 0."},
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of folders to skip."},
			{Name: "limit", Type: "integer", Default: "200", Description: "Maximum number of folders."},
		},
	},
	{
		API: "SYNO.FotoTeam.Browse.Folder", Method: "get", MinVersion: 1, MaxVersion: 2, DefaultVersion: 2,
		Path: "entry.cgi", Category: "photos",
		Summary: "Get one Synology Photos Shared Space folder by ID (0 is the root)",
		Params:  []Param{{Name: "id", Type: "integer", Required: true, Description: "Folder ID, 0 for the root."}},
	},
	{
		API: "SYNO.FotoTeam.Browse.Item", Method: "list", MinVersion: 1, MaxVersion: 7, DefaultVersion: 7,
		Path: "entry.cgi", Category: "photos",
		Summary:    "List Shared Space photos and videos by time range or folder",
		Pagination: &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 500, ResultKey: "list"},
		Params: []Param{
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of items to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of items."},
			{Name: "folder_id", Type: "integer", Description: "Only items directly in this folder."},
			{Name: "start_time", Type: "integer", Description: "Taken from, as local time in Unix seconds."},
			{Name: "end_time", Type: "integer", Description: "Taken until, as local time in Unix seconds."},
			{Name: "additional", Type: "json_array", Default: photoAdditional, Description: "Extra fields to include."},
		},
	},
	{
		API: "SYNO.FotoTeam.Browse.Item", Method: "get", MinVersion: 1, MaxVersion: 7, DefaultVersion: 7,
		Path: "entry.cgi", Category: "photos",
		Summary: "Get Shared Space photos or videos by ID, with place, people and camera data",
		Params: []Param{
			{Name: "id", Type: "json_array", Required: true, Description: "Item IDs, such as [12]."},
			{Name: "additional", Type: "json_array", Default: `["thumbnail","resolution","address","person","exif","description","tag"]`, Description: "Extra fields to include."},
		},
	},
	{
		API: "SYNO.FotoTeam.Browse.Item", Method: "count", MinVersion: 1, MaxVersion: 7, DefaultVersion: 7,
		Path: "entry.cgi", Category: "photos",
		Summary: "Count Shared Space photos and videos, all or in one folder",
		Params:  []Param{{Name: "folder_id", Type: "integer", Description: "Only items directly in this folder."}},
	},
	{
		API: "SYNO.FotoTeam.Search.Search", Method: "list_item", MinVersion: 1, MaxVersion: 7, DefaultVersion: 7,
		Path: "entry.cgi", Category: "photos",
		Summary:    "Search Shared Space photos by keyword (place, person, folder, file name, tag)",
		Pagination: &PaginationSpec{OffsetParam: "offset", LimitParam: "limit", DefaultLimit: 50, MaxLimit: 500, ResultKey: "list"},
		Params: []Param{
			{Name: "keyword", Type: "string", Required: true, JSONQuote: true, Description: "Word to search for."},
			{Name: "offset", Type: "integer", Default: "0", Description: "Number of items to skip."},
			{Name: "limit", Type: "integer", Default: "50", Description: "Maximum number of items."},
			{Name: "start_time", Type: "integer", Description: "Taken from, as local time in Unix seconds."},
			{Name: "end_time", Type: "integer", Description: "Taken until, as local time in Unix seconds."},
			{Name: "additional", Type: "json_array", Default: photoAdditional, Description: "Extra fields to include."},
		},
	},
	{
		API: "SYNO.FotoTeam.Search.Filter", Method: "list", MinVersion: 1, MaxVersion: 4, DefaultVersion: 4,
		Path: "entry.cgi", Category: "photos",
		Summary: "List the places, people and months that Shared Space photos have",
		Params: []Param{{Name: "setting", Type: "json_object",
			Default:     `{"item_type":true,"time":true,"geocoding":true,"person":true,"general_tag":true}`,
			Description: "Which kinds of values to list."}},
	},
}

// PhotoPreview fetches the preview image of one Shared Space item. The size is
// sm, m or xl. It is a fixed read: nothing in the request can change data.
func (c *Client) PhotoPreview(ctx context.Context, unitID int64, cacheKey, size string) ([]byte, string, error) {
	if unitID <= 0 || cacheKey == "" || !slices.Contains([]string{"sm", "m", "xl"}, size) {
		return nil, "", fmt.Errorf("%w: preview needs a unit, its cache key and size sm, m or xl", ErrInvalidParam)
	}
	form := url.Values{
		"api":       {"SYNO.FotoTeam.Thumbnail"},
		"version":   {"2"},
		"method":    {"get"},
		"id":        {strconv.FormatInt(unitID, 10)},
		"cache_key": {strconv.Quote(cacheKey)},
		"type":      {`"unit"`},
		"size":      {strconv.Quote(size)},
	}
	var usedGen uint64
	for attempt := 0; attempt < 2; attempt++ {
		sid, token, gen, err := c.ensureSession(ctx, usedGen)
		if err != nil {
			return nil, "", err
		}
		usedGen = gen
		callForm := cloneValues(form)
		callForm.Set("_sid", sid.Reveal())
		secrets := []string{c.password.Reveal(), sid.Reveal(), token.Reveal(), c.mcpToken.Reveal()}
		img, mime, err := c.doImage(ctx, callForm, token.Reveal(), secrets)
		var apiErr *APIError
		if attempt == 0 && errors.As(err, &apiErr) && isSessionExpiredCode(apiErr.Code) {
			c.log.Info("dsm session expired, re-authenticating", "code", apiErr.Code)
			continue
		}
		return img, mime, err
	}
	return nil, "", errors.New("unexpected retry exhaustion")
}

func (c *Client) doImage(ctx context.Context, form url.Values, synoToken string, secrets []string) ([]byte, string, error) {
	u := *c.baseURL
	u.Path = strings.TrimRight(c.baseURL.Path, "/") + "/webapi/entry.cgi"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, "", RedactError(err, secrets...)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if synoToken != "" {
		req.Header.Set("X-SYNO-TOKEN", synoToken)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", RedactError(err, secrets...)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", RedactError(err, secrets...)
	}
	if len(body) > maxImageBytes {
		return nil, "", fmt.Errorf("preview image exceeded %d bytes", maxImageBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}
	// Go by the bytes, not by the header: only a real image leaves this function.
	if mime := http.DetectContentType(body); strings.HasPrefix(mime, "image/") {
		return body, mime, nil
	}
	var envelope struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.Error != nil {
		return nil, "", &APIError{Code: envelope.Error.Code, Message: describeDSMError(envelope.Error.Code)}
	}
	return nil, "", errors.New("upstream returned no image")
}
