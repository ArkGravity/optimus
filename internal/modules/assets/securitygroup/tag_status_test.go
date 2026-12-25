package securitygroup

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestSummaryCarriesTagStatus: legacy AWS security group rows carry the tag
// evidence time and the derived status in lists and details.
func TestSummaryCarriesTagStatus(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	observed := Summary{TagsObservedAt: &now}
	withTagStatus(&observed)
	unknown := Summary{}
	withTagStatus(&unknown)
	for _, test := range []struct {
		value any
		want  string
	}{
		{observed, `"tag_status":"observed"`},
		{unknown, `"tag_status":"unknown"`},
		{unknown, `"tags_observed_at":null`},
		{Detail{Summary: observed}, `"tag_status":"observed"`},
	} {
		raw, err := json.Marshal(test.value)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), test.want) {
			t.Fatalf("%s lacks %s", raw, test.want)
		}
	}
}
