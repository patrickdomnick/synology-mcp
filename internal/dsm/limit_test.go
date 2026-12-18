package dsm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLimitSizePassthrough(t *testing.T) {
	in := map[string]any{"items": []any{map[string]any{"id": 1}, map[string]any{"id": 2}}}
	res := LimitSize(in, 4096)
	if res.Truncated {
		t.Fatalf("unexpected truncation: %+v", res)
	}
}

func TestLimitSizeTruncatesDominantSlice(t *testing.T) {
	items := make([]any, 100)
	for i := range items {
		items[i] = map[string]any{
			"id":   i,
			"text": strings.Repeat("a", 80),
		}
	}
	in := map[string]any{"total": 100, "items": items}
	res := LimitSize(in, 2048)
	if !res.Truncated {
		t.Fatal("expected truncation")
	}
	if res.TotalItems != 100 || res.ReturnedItems <= 0 || res.ReturnedItems >= 100 {
		t.Errorf("unexpected counts: total=%d returned=%d", res.TotalItems, res.ReturnedItems)
	}
	b, err := json.Marshal(res.Data)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 2048 {
		t.Errorf("marshaled size %d exceeded 2048", len(b))
	}
}

func TestLimitSizeTruncatesTopLevelArrayAndLargeObject(t *testing.T) {
	arr := make([]any, 60)
	for i := range arr {
		arr[i] = strings.Repeat("x", 100)
	}
	res := LimitSize(arr, 1500)
	if !res.Truncated || res.ReturnedItems >= 60 {
		t.Fatalf("expected array truncation, got %+v", res)
	}
	if b, _ := json.Marshal(res.Data); len(b) > 1500 {
		t.Errorf("array marshaled size %d exceeded 1500", len(b))
	}

	huge := map[string]any{
		"blob": strings.Repeat("z", 10000),
		"meta": map[string]any{"detail": strings.Repeat("q", 5000)},
	}
	res2 := LimitSize(huge, 1024)
	if !res2.Truncated {
		t.Fatal("expected fallback compaction")
	}
	if b, _ := json.Marshal(res2.Data); len(b) > 1024 {
		t.Errorf("compacted marshaled size %d exceeded 1024", len(b))
	}
}
