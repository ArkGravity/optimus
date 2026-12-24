package advisorylock

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCloudKeyLockKeyIsDeterministicAndSignedSafe(t *testing.T) {
	require.Equal(t, cloudKeyLockKey(42), cloudKeyLockKey(42))
	require.NotEqual(t, cloudKeyLockKey(42), cloudKeyLockKey(43))
	require.GreaterOrEqual(t, cloudKeyLockKey(math.MaxUint64), int64(0))
}

func TestApplicationLockKeyIsDeterministicDistinctAndSignedSafe(t *testing.T) {
	require.Equal(t, applicationLockKey(42), applicationLockKey(42))
	require.NotEqual(t, applicationLockKey(42), applicationLockKey(43))
	require.NotEqual(t, applicationLockKey(42), cloudKeyLockKey(42))
	require.GreaterOrEqual(t, applicationLockKey(math.MaxUint64), int64(0))
}

func TestSeedLockKeyIsDeterministicDistinctAndSignedSafe(t *testing.T) {
	require.Equal(t, seedLockKey(), seedLockKey())
	require.NotEqual(t, seedLockKey(), cloudKeyLockKey(0))
	require.NotEqual(t, seedLockKey(), applicationLockKey(0))
	require.GreaterOrEqual(t, seedLockKey(), int64(0))
}
