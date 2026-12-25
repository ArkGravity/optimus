package database

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ArkGravity/optimus/internal/modules/assets/query"
)

// assertTagEvidence checks that a marshalled response row carries the tag
// evidence time and the derived tag status.
func assertTagEvidence(t *testing.T, value any, status string, observed bool) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	at, ok := body["tags_observed_at"]
	if !ok || body["tag_status"] != status || (at != nil) != observed {
		t.Fatalf("tag evidence missing or wrong: %s", raw)
	}
}

func TestSummaryCarriesTagStatus(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	assertTagEvidence(t, fromProjection(query.Database{Base: query.Base{Provider: "aliyun", TagsObservedAt: &now, TagStatus: "observed"}}), "observed", true)
	assertTagEvidence(t, fromProjection(query.Database{Base: query.Base{Provider: "aliyun", TagStatus: "unknown"}}), "unknown", false)
}
