package gcp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPlanDiscoversAuthoritativeZonesBeforeAnyCollection(t *testing.T) {
	key, private := fixtureKey(t)
	calls := 0
	transport, tokens := fixtureTransport(t, private, func(r *http.Request) (int, string) {
		calls++
		require.True(t, strings.HasSuffix(r.URL.Path, "/zones"))
		if calls == 1 {
			return 200, `{"items":[{"name":"us-central1-a","region":"https://www.googleapis.com/compute/v1/projects/target-project/regions/us-central1","status":"UP"},{"name":"us-central1-b","region":"projects/target-project/regions/us-central1","status":"DOWN"}],"nextPageToken":"next"}`
		}
		return 200, `{"items":[{"name":"europe-west1-b","region":"projects/target-project/regions/europe-west1"},{"name":"asia-east1-a","region":"projects/target-project/regions/asia-east1"}]}`
	})
	plan, err := New(Options{Transport: transport, RequestTimeout: time.Second}).Plan(context.Background(), models.CloudAccount{Provider: "gcp", ProjectID: "target-project", EnabledRegions: models.StringArray{"us-central1", "europe-west1"}}, key)
	require.NoError(t, err)
	require.Empty(t, plan.ExternalAccountID)
	require.Len(t, plan.Units, 9)
	require.Equal(t, 2, calls)
	require.Equal(t, 1, *tokens)
	counts := map[string]int{}
	zones := []string{}
	for _, unit := range plan.Units {
		counts[unit.ResourceType]++
		if unit.ResourceType == "instance" {
			zones = append(zones, unit.Zone)
			require.Equal(t, "zone", unit.LocationType)
		}
	}
	require.Equal(t, map[string]int{"network": 1, "firewall": 1, "subnet": 2, "database": 2, "instance": 3}, counts)
	require.ElementsMatch(t, []string{"us-central1-a", "us-central1-b", "europe-west1-b"}, zones)
}
func TestPlanFailsClosedForBrokenZoneCatalog(t *testing.T) {
	for _, body := range []string{`{"items":[{"name":"us-central1-a","region":"projects/foreign/regions/us-central1"}]}`, `{"items":[{"name":"us-central1-a","region":"projects/target-project/regions/europe-west1"}]}`, `{"items":[null]}`, `{"nextPageToken":"again"}`} {
		t.Run(body, func(t *testing.T) {
			key, private := fixtureKey(t)
			transport, _ := fixtureTransport(t, private, func(*http.Request) (int, string) { return 200, body })
			plan, err := New(Options{Transport: transport}).Plan(context.Background(), models.CloudAccount{Provider: "gcp", ProjectID: "target-project", EnabledRegions: models.StringArray{"us-central1"}}, key)
			require.Error(t, err)
			require.Empty(t, plan.Units)
		})
	}
	key, private := fixtureKey(t)
	calls := 0
	transport, _ := fixtureTransport(t, private, func(*http.Request) (int, string) {
		calls++
		if calls == 1 {
			return 200, `{"items":[{"name":"us-central1-a","region":"projects/target-project/regions/us-central1"}],"nextPageToken":"p2"}`
		}
		return 403, `{"error":{"code":403,"message":"secret","errors":[{"reason":"accessNotConfigured"}]}}`
	})
	plan, err := New(Options{Transport: transport}).Plan(context.Background(), models.CloudAccount{Provider: "gcp", ProjectID: "target-project", EnabledRegions: models.StringArray{"us-central1"}}, key)
	require.Error(t, err)
	require.Empty(t, plan.Units)
	require.NotContains(t, err.Error(), "secret")
}

func TestFetchDefersPublishAndFailsClosedForUnsupportedFamilies(t *testing.T) {
	key, private := fixtureKey(t)
	calls := 0
	transport, tokens := fixtureTransport(t, private, func(r *http.Request) (int, string) {
		calls++
		require.True(t, strings.HasSuffix(r.URL.Path, "/zones/us-central1-a/instances"))
		return 200, `{}`
	})
	p := New(Options{Transport: transport})
	unit := assetsync.Unit{ResourceType: "instance", LocationType: "zone", Location: "us-central1-a", Region: "us-central1", Zone: "us-central1-a", Scope: account.Scope{Provider: "gcp", ProjectID: "target-project"}}
	snapshot, err := p.Fetch(context.Background(), unit, key)
	require.NoError(t, err)
	require.True(t, snapshot.Complete)
	require.NotNil(t, snapshot.Publish)
	require.Equal(t, 1, calls)
	require.Equal(t, 1, *tokens)
	for _, kind := range []string{"database", "firewall"} {
		unit.ResourceType = kind
		snapshot, err := p.Fetch(context.Background(), unit, key)
		require.Error(t, err)
		require.False(t, snapshot.Complete)
		require.Nil(t, snapshot.Publish)
	}
	require.Equal(t, 1, calls)
	for _, mutate := range []func(*assetsync.Unit){func(u *assetsync.Unit) { u.Scope.Provider = "aws" }, func(u *assetsync.Unit) { u.Scope.ProjectID = "../bad" }, func(u *assetsync.Unit) { u.Zone = "europe-west1-a" }, func(u *assetsync.Unit) { u.LocationType = "region" }} {
		bad := unit
		bad.ResourceType = "instance"
		mutate(&bad)
		snapshot, err := p.Fetch(context.Background(), bad, key)
		require.Error(t, err)
		require.False(t, snapshot.Complete)
	}
}

// dryRunTx makes a dry-run session look like a transaction to scope locks.
type dryRunTx struct{ gorm.ConnPool }

func (dryRunTx) Commit() error   { return nil }
func (dryRunTx) Rollback() error { return nil }

// dryRunTimes runs publish against a dry-run gorm session, which builds every
// statement without a database, and returns each time value it binds except
// gorm's own soft-delete timestamp. The scope lock reads a matching account.
func dryRunTimes(t *testing.T, unit assetsync.Unit, publish func(context.Context, *gorm.DB) (assetsync.Stats, error)) []time.Time {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 dbname=dry-run"}), &gorm.Config{DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true})
	require.NoError(t, err)
	var times []time.Time
	capture := func(tx *gorm.DB) {
		vars := tx.Statement.Vars
		if strings.Contains(tx.Statement.SQL.String(), `SET "deleted_at"=$1`) {
			vars = vars[1:]
		}
		for _, v := range vars {
			switch value := v.(type) {
			case time.Time:
				times = append(times, value)
			case *time.Time:
				if value != nil {
					times = append(times, *value)
				}
			}
		}
	}
	scope := unit.Scope
	lockAccount := func(tx *gorm.DB) {
		capture(tx)
		if row, ok := tx.Statement.Dest.(*models.CloudAccount); ok {
			*row = models.CloudAccount{ID: scope.AccountID, Provider: scope.Provider, ProjectID: scope.ProjectID, CloudKeyID: scope.CloudKeyID, ExternalAccountID: scope.ExternalAccountID, ScopeRevision: scope.Revision, Enabled: true, EnabledRegions: models.StringArray{unit.Region}}
		}
	}
	callbacks := db.Callback()
	require.NoError(t, callbacks.Create().After("gorm:create").Register("test:capture_create", capture))
	require.NoError(t, callbacks.Query().After("gorm:query").Register("test:capture_query", lockAccount))
	require.NoError(t, callbacks.Update().After("gorm:update").Register("test:capture_update", capture))
	require.NoError(t, callbacks.Delete().After("gorm:delete").Register("test:capture_delete", capture))
	require.NoError(t, callbacks.Raw().After("gorm:raw").Register("test:capture_raw", capture))
	require.NoError(t, callbacks.Row().After("gorm:row").Register("test:capture_row", capture))
	tx := db.Session(&gorm.Session{})
	tx.Statement.ConnPool = dryRunTx{db.ConnPool}
	_, err = publish(context.Background(), tx)
	require.NoError(t, err)
	return times
}

// requireFencedSweep asserts Fetch copied the admitted token and sweep time
// and that its publisher binds no time other than that sweep time.
func requireFencedSweep(t *testing.T, unit assetsync.Unit, snapshot assetsync.Snapshot) {
	t.Helper()
	require.Equal(t, unit.Attempt, snapshot.Attempt)
	require.True(t, unit.SweepAt.Equal(snapshot.SweepAt))
	times := dryRunTimes(t, unit, snapshot.Publish)
	require.NotEmpty(t, times, "the publisher prunes by its sweep start")
	for _, bound := range times {
		require.True(t, bound.Equal(unit.SweepAt), "publisher bound %s, want the fenced sweep %s", bound, unit.SweepAt)
	}
}

// fencedSweepAt is far from the host clock, so any time.Now() is detected.
var fencedSweepAt = time.Date(2001, 2, 3, 4, 5, 6, 789012000, time.UTC)

func TestFetchUsesFencedSweep(t *testing.T) {
	key, private := fixtureKey(t)
	transport, _ := fixtureTransport(t, private, func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/zones/us-central1-a/instances") {
			return 200, `{"items":[{"id":"123","name":"vm","zone":"zones/us-central1-a"}]}`
		}
		return 200, `{}`
	})
	p := New(Options{Transport: transport})
	scope := account.Scope{AccountID: 7, CloudKeyID: 3, Provider: "gcp", ProjectID: "target-project", Enabled: true, Revision: 1}
	units := []assetsync.Unit{
		{ResourceType: "instance", LocationType: "zone", Location: "us-central1-a", Region: "us-central1", Zone: "us-central1-a"},
		{ResourceType: "network", LocationType: "global", Location: "global"},
		{ResourceType: "firewall", LocationType: "global", Location: "global"},
		{ResourceType: "subnet", LocationType: "region", Location: "us-central1", Region: "us-central1"},
		{ResourceType: "database", LocationType: "region", Location: "us-central1", Region: "us-central1"},
	}
	for _, unit := range units {
		t.Run(unit.ResourceType, func(t *testing.T) {
			unit.Scope, unit.Attempt, unit.SweepAt = scope, 41, fencedSweepAt
			snapshot, err := p.Fetch(context.Background(), unit, key)
			require.NoError(t, err)
			requireFencedSweep(t, unit, snapshot)
		})
	}
}
