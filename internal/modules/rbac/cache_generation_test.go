package rbac_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

func TestPermissionCache_StaleLoadDoesNotRefill(t *testing.T) {
	cache := rbac.NewPermissionCache(nil, time.Minute)
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	cache.SetLoaderForTest(func(ctx context.Context, uid uint64) ([]string, bool, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return []string{"old:code"}, true, nil
		}
		return []string{"new:code"}, true, nil
	})

	done := make(chan []string, 1)
	go func() {
		codes, _ := cache.Get(context.Background(), 7)
		done <- codes
	}()
	<-started
	cache.InvalidateAll() // revocation lands while the first load is in flight
	close(release)
	first := <-done
	require.Equal(t, []string{"new:code"}, first, "a load from an older generation must not be served")

	codes, err := cache.Get(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, []string{"new:code"}, codes)
	require.EqualValues(t, 2, calls.Load(), "the fresh result is cached; the stale one never was")
}

func TestPermissionCache_InvalidateUserBumpsGeneration(t *testing.T) {
	cache := rbac.NewPermissionCache(nil, time.Minute)
	var calls atomic.Int32
	cache.SetLoaderForTest(func(ctx context.Context, uid uint64) ([]string, bool, error) {
		calls.Add(1)
		return []string{"a"}, true, nil
	})
	_, _ = cache.Get(context.Background(), 1)
	_, _ = cache.Get(context.Background(), 1)
	require.EqualValues(t, 1, calls.Load())
	cache.InvalidateUser(2)
	_, _ = cache.Get(context.Background(), 1)
	require.EqualValues(t, 2, calls.Load())
}

func TestPermissionCache_InactiveUserHasNoCodes(t *testing.T) {
	cache := rbac.NewPermissionCache(nil, time.Minute)
	cache.SetLoaderForTest(func(ctx context.Context, uid uint64) ([]string, bool, error) {
		return nil, false, nil
	})
	codes, err := cache.Get(context.Background(), 1)
	require.NoError(t, err)
	require.Empty(t, codes)
	active, err := cache.Active(context.Background(), 1)
	require.NoError(t, err)
	require.False(t, active)
}

func TestPermissionCache_RepeatedInvalidationReturnsError(t *testing.T) {
	cache := rbac.NewPermissionCache(nil, time.Minute)
	var churn atomic.Bool
	churn.Store(true)
	cache.SetLoaderForTest(func(ctx context.Context, uid uint64) ([]string, bool, error) {
		if churn.Load() {
			cache.InvalidateAll() // revocation lands during every load
		}
		return []string{"revoked:code"}, true, nil
	})
	codes, err := cache.Get(context.Background(), 1)
	require.Error(t, err)
	require.Empty(t, codes)
	active, err := cache.Active(context.Background(), 1)
	require.Error(t, err)
	require.False(t, active)

	churn.Store(false)
	codes, err = cache.Get(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{"revoked:code"}, codes)
}

func TestPermissionCache_OldLoadCannotOverwriteNewerEntry(t *testing.T) {
	cache := rbac.NewPermissionCache(nil, time.Minute)
	var calls atomic.Int32
	cache.SetLoaderForTest(func(ctx context.Context, uid uint64) ([]string, bool, error) {
		if calls.Add(1) == 1 {
			return []string{"old"}, true, nil
		}
		return []string{"new"}, true, nil
	})
	var hooked atomic.Bool
	cache.SetBeforePublishForTest(func() {
		// Between the first load and its publish an invalidation lands and a
		// newer load publishes its entry.
		if hooked.CompareAndSwap(false, true) {
			cache.InvalidateUser(1)
			got, err := cache.Get(context.Background(), 1)
			require.NoError(t, err)
			require.Equal(t, []string{"new"}, got)
		}
	})
	codes, err := cache.Get(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{"new"}, codes, "the old-generation load must not be returned")
	cache.SetBeforePublishForTest(nil)
	codes, err = cache.Get(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{"new"}, codes, "the old load must not have overwritten the newer entry")
}
