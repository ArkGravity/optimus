package aliyun

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// fixtureUnit carries an admitted token and sweep time, as the engine passes
// them, so direct publisher calls have a prune boundary.
func fixtureUnit(kind string) assetsync.Unit {
	return assetsync.Unit{Attempt: 1, SweepAt: time.Now().UTC().Truncate(time.Microsecond), Key: kind + "/cn-hangzhou", ResourceType: kind, LocationType: "region", Location: "cn-hangzhou", Region: "cn-hangzhou", Scope: account.Scope{AccountID: 1, CloudKeyID: 1, Provider: "aliyun", ExternalAccountID: "1234567890123456", Enabled: true, Revision: 1}}
}

func TestFetchCompletesOnlySupportedSuccessfulUnits(t *testing.T) {
	for _, kind := range []string{"instance", "network", "database", "security_group"} {
		t.Run(kind, func(t *testing.T) {
			transport := instanceFixture(t, nil)
			if kind == "database" {
				transport = databaseFixture(t, nil)
			}
			if kind == "security_group" {
				transport = firewallFixture(t, nil)
			}
			if kind == "network" {
				transport = networkFixture(t, nil)
			}
			snapshot, err := New(Options{Transport: transport}).Fetch(context.Background(), fixtureUnit(kind), fixtureKey())
			if err != nil || !snapshot.Complete || snapshot.Publish == nil {
				t.Fatalf("snapshot=%+v err=%v", snapshot, err)
			}
		})
	}
	for _, kind := range []string{"unknown"} {
		t.Run(kind, func(t *testing.T) {
			transport := fixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-acs-action") != "GetCallerIdentity" {
					t.Error("unsupported resource called SDK")
				}
				_, _ = w.Write([]byte(`{"AccountId":"1234567890123456"}`))
			})
			snapshot, err := New(Options{Transport: transport}).Fetch(context.Background(), fixtureUnit(kind), fixtureKey())
			if err == nil || snapshot.Complete || snapshot.Publish != nil {
				t.Fatalf("unsupported complete %+v %v", snapshot, err)
			}
		})
	}
}

func TestFreshUnitIdentityRejectsRotatedAccountBeforeResourceCalls(t *testing.T) {
	calls := 0
	p := New(Options{Transport: fixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("x-acs-action") != "GetCallerIdentity" {
			t.Fatal("resource called before fresh identity verification")
		}
		id := "1234567890123456"
		if strings.Contains(r.Header.Get("Authorization"), "rotated-id") {
			id = "9999999999999999"
		}
		_, _ = w.Write([]byte(`{"AccountId":"` + id + `"}`))
	})})
	plan, err := p.Plan(context.Background(), models.CloudAccount{EnabledRegions: []string{"cn-hangzhou"}}, fixtureKey())
	if err != nil {
		t.Fatal(err)
	}
	rotated := fixtureKey()
	rotated.AccessKeyID = "rotated-id"
	unit := fixtureUnit("instance")
	unit.Scope.ExternalAccountID = plan.ExternalAccountID
	snapshot, err := p.Fetch(context.Background(), unit, rotated)
	biz, ok := apperr.AsBiz(err)
	if !ok || biz.Code != errs.CodeAssetsIdentityMismatch || snapshot.Complete || snapshot.Publish != nil || calls != 2 {
		t.Fatalf("snapshot=%+v calls=%d err=%v", snapshot, calls, err)
	}
}

func TestFetchFailedIdentityStopsAndFailedResourcesNeverPublish(t *testing.T) {
	for _, action := range []string{"GetCallerIdentity", "DescribeInstances", "DescribeNetworkInterfaces", "DescribeVpcs", "DescribeVSwitches"} {
		t.Run(action, func(t *testing.T) {
			override := func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("x-acs-action") != action {
					return false
				}
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"Code":"Forbidden","Message":"synthetic-secret raw body"}`))
				return true
			}
			kind := "instance"
			transport := instanceFixture(t, override)
			if action == "DescribeVpcs" || action == "DescribeVSwitches" {
				kind = "network"
				transport = networkFixture(t, override)
			}
			snapshot, err := New(Options{Transport: transport}).Fetch(context.Background(), fixtureUnit(kind), fixtureKey())
			if err == nil || snapshot.Complete || snapshot.Publish != nil || strings.Contains(err.Error(), "synthetic") {
				t.Fatalf("unsafe snapshot %+v %v", snapshot, err)
			}
			if (action == "GetCallerIdentity") != errors.Is(err, assetsync.ErrIdentityVerification) {
				t.Fatalf("identity sentinel %v", err)
			}
		})
	}
}

func TestResourceCancellationAndSecondPageTimeoutNeverPublish(t *testing.T) {
	for _, action := range []string{"DescribeInstances", "DescribeInstances/page-two", "DescribeNetworkInterfaces", "DescribeVpcs", "DescribeVSwitches"} {
		for _, deadline := range []bool{false, true} {
			t.Run(action+map[bool]string{false: "/cancel", true: "/timeout"}[deadline], func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				override := func(_ http.ResponseWriter, r *http.Request) bool {
					_ = r.ParseForm()
					target := strings.Split(action, "/")[0]
					if r.Header.Get("x-acs-action") != target || (strings.HasSuffix(action, "/page-two") && r.FormValue("PageNumber") != "2") {
						return false
					}
					if !deadline {
						cancel()
					}
					<-r.Context().Done()
					return true
				}
				kind := "instance"
				transport := instanceFixture(t, override)
				if action == "DescribeVpcs" || action == "DescribeVSwitches" {
					kind = "network"
					transport = networkFixture(t, override)
				}
				snapshot, err := New(Options{Transport: transport, RequestTimeout: 100 * time.Millisecond}).Fetch(ctx, fixtureUnit(kind), fixtureKey())
				want := context.Canceled
				if deadline {
					want = context.DeadlineExceeded
				}
				if !errors.Is(err, want) || snapshot.Complete || snapshot.Publish != nil {
					t.Fatalf("unsafe canceled snapshot %+v %v", snapshot, err)
				}
			})
		}
	}
}

func TestDatabaseAndFirewallFreshIdentityGuardPrecedesProductCalls(t *testing.T) {
	for _, kind := range []string{"database", "security_group"} {
		t.Run(kind, func(t *testing.T) {
			p := New(Options{Transport: fixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "GetCallerIdentity", r.Header.Get("x-acs-action"))
				_, _ = w.Write([]byte(`{"AccountId":"9999999999999999"}`))
			})})
			snapshot, err := p.Fetch(context.Background(), fixtureUnit(kind), fixtureKey())
			biz, ok := apperr.AsBiz(err)
			require.True(t, ok)
			require.Equal(t, errs.CodeAssetsIdentityMismatch, biz.Code)
			require.False(t, snapshot.Complete)
			require.Nil(t, snapshot.Publish)
		})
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
	for _, kind := range []string{"instance", "network", "database", "security_group"} {
		t.Run(kind, func(t *testing.T) {
			var transport http.RoundTripper
			switch kind {
			case "instance":
				transport = instanceFixture(t, nil)
			case "network":
				transport = networkFixture(t, nil)
			case "database":
				transport = databaseFixture(t, nil)
			default:
				transport = firewallFixture(t, nil)
			}
			unit := fixtureUnit(kind)
			unit.Attempt, unit.SweepAt = 41, fencedSweepAt
			snapshot, err := New(Options{Transport: transport}).Fetch(context.Background(), unit, fixtureKey())
			require.NoError(t, err)
			requireFencedSweep(t, unit, snapshot)
		})
	}
}
