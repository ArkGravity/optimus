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
