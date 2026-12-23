package dsm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
)

const (
	// MaxPhotoDateItems bounds one plan for changing dates.
	MaxPhotoDateItems = 500
	// photoDateBatch stays below the 100 that Photos' own web app sends at once, so
	// that a busy NAS answers before the client gives up.
	photoDateBatch = 25
)

// photoDateWrite is not in the catalogue on purpose: the same DSM method also changes
// ratings, descriptions and places, and plan_write passes parameters on as given.
var photoDateWrite = Endpoint{
	API: "SYNO.FotoTeam.Browse.Item", Method: "set", MinVersion: 1, MaxVersion: 7, DefaultVersion: 7,
	Path: "entry.cgi", Category: "photos", Write: true, Destructive: true,
	RiskNote: "Replaces the date taken, and Synology Photos may write it into the files too. There is no undo; the old dates are listed here so that they can be set again.",
}

// PlanPhotoDate stages setting the date taken of Shared Space items, without calling
// DSM. unix is the camera's local time as if it were UTC, the way Photos stores it.
func (c *Client) PlanPhotoDate(ids []int64, unix int64, summary string, display map[string]any) (WritePlan, error) {
	if !c.WritesEnabled() {
		return WritePlan{}, ErrWritesDisabled
	}
	if len(ids) == 0 || len(ids) > MaxPhotoDateItems {
		return WritePlan{}, fmt.Errorf("%w: between 1 and %d photos at once", ErrInvalidParam, MaxPhotoDateItems)
	}
	ep := photoDateWrite
	ep.Summary = summary
	version, cgiPath, err := c.resolveVersionAndPath(ep, 0)
	if err != nil {
		return WritePlan{}, err
	}
	var forms []url.Values
	for batch := range slices.Chunk(ids, photoDateBatch) {
		list, err := json.Marshal(batch)
		if err != nil {
			return WritePlan{}, err
		}
		forms = append(forms, url.Values{
			"api":     {ep.API},
			"version": {strconv.Itoa(version)},
			"method":  {ep.Method},
			"id":      {string(list)},
			"time":    {strconv.FormatInt(unix, 10)},
		})
	}
	shown, _ := RedactValue(display, c.activeSecrets()).(map[string]any)
	return c.plans.putBatches(ep, version, cgiPath, forms, shown)
}

// applyBatches sends the requests one after the other and stops at the first that fails.
func (c *Client) applyBatches(ctx context.Context, item pendingPlan) (any, error) {
	refused := []any{}
	for i, form := range item.batches {
		data, err := c.execAuthenticatedForm(ctx, item.cgiPath, form)
		if err != nil {
			return nil, fmt.Errorf("request %d of %d failed, the ones before it were applied and this one may have been: %w", i+1, len(item.batches), err)
		}
		if m, ok := data.(map[string]any); ok {
			if list, ok := m["error_list"].([]any); ok {
				refused = append(refused, list...)
			}
		}
	}
	if len(refused) > 0 {
		list, err := json.Marshal(refused)
		if err != nil {
			return nil, errors.New("Synology Photos refused some of the items")
		}
		if len(list) > 1000 {
			list = append(list[:1000], "…"...)
		}
		return nil, fmt.Errorf("Synology Photos refused %d items, the others were changed: %s", len(refused), list)
	}
	return map[string]any{"requests": len(item.batches), "refused": 0}, nil
}
