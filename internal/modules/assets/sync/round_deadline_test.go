package sync

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

func TestRoundDeadlineIgnoresHostSkew(t *testing.T) {
	hostNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	timeout := 15 * time.Minute
	for _, skew := range []time.Duration{-time.Hour, 0, time.Hour} {
		dbStart := hostNow.Add(skew)
		head := runs.Head{ID: 1, StartedAt: dbStart, ExpiresAt: dbStart.Add(timeout + runs.ExpiryMargin)}
		require.Equal(t, hostNow.Add(timeout), roundDeadline(hostNow, head), "skew %s", skew)
	}
}
