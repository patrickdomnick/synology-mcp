package dsm

import (
	"encoding/json"
	"fmt"
)

const (
	// DefaultMaxBytes caps response JSON payloads returned by call_endpoint.
	DefaultMaxBytes = 64 * 1024
	// MaxAllowedBytes is the upper bound callers may request for max_bytes.
	MaxAllowedBytes = 256 * 1024
)

// LimitResult reports the possibly truncated payload and item counts.
type LimitResult struct {
	Data          any    `json:"data"`
	Truncated     bool   `json:"truncated"`
	TotalItems    int    `json:"total_items,omitempty"`
	ReturnedItems int    `json:"returned_items,omitempty"`
	Hint          string `json:"hint,omitempty"`
}

var preferredListKeys = []string{
	"items", "files", "packages", "shares", "users", "groups",
	"tasks", "logs", "process", "images", "containers", "disks",
	"volumes", "storagePools", "links", "favorites", "certificates", "network",
}

// ClampMaxBytes clamps requested maxBytes to [1024, MaxAllowedBytes], defaulting to DefaultMaxBytes.
func ClampMaxBytes(maxBytes int) int {
	if maxBytes <= 0 {
		return DefaultMaxBytes
	}
	if maxBytes < 1024 {
		return 1024
	}
	if maxBytes > MaxAllowedBytes {
		return MaxAllowedBytes
	}
	return maxBytes
}

// LimitSize ensures the JSON-marshaled representation of data stays within maxBytes.
func LimitSize(data any, maxBytes int) LimitResult {
	maxBytes = ClampMaxBytes(maxBytes)
	if encodedSize(data) <= maxBytes {
		return LimitResult{Data: data}
	}

	if arr, ok := data.([]any); ok {
		kept := fitSlicePrefix(arr, maxBytes, func(prefix []any) any { return prefix })
		return LimitResult{
			Data:          arr[:kept],
			Truncated:     true,
			TotalItems:    len(arr),
			ReturnedItems: kept,
			Hint:          fmt.Sprintf("Response exceeded %d bytes; returned %d of %d items. Use offset/limit or increase max_bytes.", maxBytes, kept, len(arr)),
		}
	}

	if m, ok := data.(map[string]any); ok {
		if key, arr, ok := dominantSliceKey(m); ok {
			kept := fitSlicePrefix(arr, maxBytes, func(prefix []any) any {
				return cloneWithSlice(m, key, prefix)
			})
			candidate := cloneWithSlice(m, key, arr[:kept])
			if encodedSize(candidate) <= maxBytes {
				return LimitResult{
					Data:          candidate,
					Truncated:     true,
					TotalItems:    len(arr),
					ReturnedItems: kept,
					Hint:          fmt.Sprintf("Response exceeded %d bytes; truncated %q to %d of %d items. Use offset/limit or increase max_bytes.", maxBytes, key, kept, len(arr)),
				}
			}
		}
	}

	// Fallback for large non-slice objects or single oversized items:
	// progressively compact strings and slices until it fits.
	compacted := compactToFit(data, maxBytes)
	return LimitResult{
		Data:      compacted,
		Truncated: true,
		Hint:      fmt.Sprintf("Response exceeded %d bytes and was compacted to fit. Narrow the query or increase max_bytes.", maxBytes),
	}
}

func encodedSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return maxInt
	}
	return len(b)
}

const maxInt = int(^uint(0) >> 1)

func dominantSliceKey(m map[string]any) (string, []any, bool) {
	for _, key := range preferredListKeys {
		if arr, ok := m[key].([]any); ok && len(arr) > 0 {
			return key, arr, true
		}
	}
	bestKey := ""
	var bestArr []any
	for k, v := range m {
		if arr, ok := v.([]any); ok && len(arr) > len(bestArr) {
			bestKey = k
			bestArr = arr
		}
	}
	if bestKey != "" {
		return bestKey, bestArr, true
	}
	return "", nil, false
}

func cloneWithSlice(m map[string]any, key string, slice []any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	out[key] = slice
	return out
}

func fitSlicePrefix(arr []any, maxBytes int, build func([]any) any) int {
	lo, hi := 0, len(arr)
	best := 0
	for lo <= hi {
		mid := lo + (hi-lo)/2
		if encodedSize(build(arr[:mid])) <= maxBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func compactToFit(v any, maxBytes int) any {
	strLimit := 1024
	sliceLimit := 20
	for attempt := 0; attempt < 8; attempt++ {
		c := shrinkValue(v, strLimit, sliceLimit)
		if encodedSize(c) <= maxBytes {
			return c
		}
		strLimit = max(32, strLimit/2)
		sliceLimit = max(1, sliceLimit/2)
	}
	return map[string]any{"truncated": true}
}

func shrinkValue(v any, maxStr, maxSlice int) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = shrinkValue(val, maxStr, maxSlice)
		}
		return out
	case []any:
		limit := min(len(x), maxSlice)
		out := make([]any, limit)
		for i := 0; i < limit; i++ {
			out[i] = shrinkValue(x[i], maxStr, maxSlice)
		}
		return out
	case string:
		if len(x) > maxStr {
			return x[:maxStr] + "...[truncated]"
		}
		return x
	default:
		return v
	}
}
