package perf

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDecideOverviewVariant(t *testing.T) {
	scopes := func(d time.Duration) map[string]time.Duration {
		return map[string]time.Duration{
			"System()":                    d,
			"all accounts, both codes":    d,
			"all accounts, resource only": d,
			"A1 conditional":              d,
		}
	}
	within5k, within50k := scopes(120*time.Millisecond), scopes(900*time.Millisecond)

	t.Run("every scope within budget at both sizes is inline", func(t *testing.T) {
		v, err := DecideOverviewVariant(within5k, within50k)
		require.NoError(t, err)
		require.Equal(t, OverviewInline, v)
	})
	t.Run("one 50k scope at 1.5 s + 1 ms is separate", func(t *testing.T) {
		at50k := scopes(900 * time.Millisecond)
		at50k["all accounts, both codes"] = 1500*time.Millisecond + time.Millisecond
		v, err := DecideOverviewVariant(within5k, at50k)
		require.NoError(t, err)
		require.Equal(t, OverviewSeparate, v)
	})
	t.Run("a 50k scope at exactly 1.5 s is inline", func(t *testing.T) {
		at50k := scopes(900 * time.Millisecond)
		at50k["System()"] = 1500 * time.Millisecond
		v, err := DecideOverviewVariant(within5k, at50k)
		require.NoError(t, err)
		require.Equal(t, OverviewInline, v)
	})
	t.Run("one 5k scope at 301 ms fails the gate", func(t *testing.T) {
		at5k := scopes(120 * time.Millisecond)
		at5k["A1 conditional"] = 301 * time.Millisecond
		_, err := DecideOverviewVariant(at5k, within50k)
		require.Error(t, err)
		require.Contains(t, err.Error(), "A1 conditional")
	})
	t.Run("missing sizes fail", func(t *testing.T) {
		_, err := DecideOverviewVariant(nil, within50k)
		require.Error(t, err)
		_, err = DecideOverviewVariant(within5k, nil)
		require.Error(t, err)
	})
}
