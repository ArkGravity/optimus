//go:build dbtest

package history_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// covEnv is one AWS account with one live instance in eu-west-1.
type covEnv struct {
	*assetstest.Env
	key  string
	unit unitspec.Unit
}

func newCovEnv(t *testing.T) *covEnv {
	t.Helper()
	env := assetstest.NewEnv(t, "aws", "eu-west-1", "us-east-1")
	row := env.Seed(t, assetstest.Row{Table: "aws_instances", NativeID: "i-cov", Region: "eu-west-1", Raw: map[string]any{"name": "cov", "availability_zone": "eu-west-1a"}})[0]
	return &covEnv{
		Env:  env,
		key:  resource.AssetKey{Provider: "aws", Family: "instance", ID: row.ID}.String(),
		unit: unitspec.Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "eu-west-1", Region: "eu-west-1"},
	}
}

var covUnitRef = history.UnitRef{ResourceType: "instance", LocationType: "region", Location: "eu-west-1"}

// coverage reads the timeline under System() with both codes and returns
// its coverage, after checking that AssetFactsTx reports the same facts.
func (e *covEnv) coverage(t *testing.T) history.UnitCoverage {
	t.Helper()
	return readCoverage(t, e.DB, "instance", e.key)
}

func readCoverage(t *testing.T, gdb *gorm.DB, family, key string) history.UnitCoverage {
	t.Helper()
	page, err := timeline(t, gdb, scope.System(), bothCodes, family, key, firstPage(20))
	require.NoError(t, err)
	require.NotNil(t, page.Coverage)
	repo := history.NewRepo(gdb)
	require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, asOf time.Time) error {
		earliest, cov, err := repo.AssetFactsTx(context.Background(), tx, scope.System(), bothCodes, asOf, family, key)
		if err != nil {
			return err
		}
		require.Equal(t, page.EarliestRetainedAt, earliest, "AssetFactsTx agrees on the oldest entry")
		require.Equal(t, page.Coverage, cov, "AssetFactsTx agrees on the coverage")
		return nil
	}))
	return *page.Coverage
}

// facts reads the history facts in their own ReadTx.
func facts(t *testing.T, gdb *gorm.DB, cfg history.FactsConfig) (history.HistoryFacts, time.Time) {
	t.Helper()
	repo := history.NewRepo(gdb)
	var out history.HistoryFacts
	var at time.Time
	require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, asOf time.Time) error {
		at = asOf
		var err error
		out, err = repo.FactsTx(context.Background(), tx, cfg, asOf)
		return err
	}))
	return out, at
}

func instant(t time.Time) *history.Instant {
	i := history.Instant(t)
	return &i
}


func requireInstant(t *testing.T, want time.Time, got *history.Instant, msg string) {
	t.Helper()
	require.NotNil(t, got, msg)
	require.True(t, want.Equal(time.Time(*got)), "%s: want %s, got %s", msg, want, time.Time(*got))
}

// requireCoverage compares every field, nil fields included; instants by
// value.
func requireCoverage(t *testing.T, want, got history.UnitCoverage) {
	t.Helper()
	require.Equal(t, want.Unit, got.Unit)
	require.Equal(t, want.UnitKnown, got.UnitKnown)
	require.Equal(t, want.BaselineRunID, got.BaselineRunID)
	for _, f := range []struct {
		name      string
		want, got *history.Instant
	}{
		{"baseline_at", want.BaselineAt, got.BaselineAt},
		{"gap_open_since", want.GapOpenSince, got.GapOpenSince},
		{"previous_gap_ended_at", want.PreviousGapEndedAt, got.PreviousGapEndedAt},
	} {
		if f.want == nil {
			require.Nil(t, f.got, f.name)
			continue
		}
		requireInstant(t, time.Time(*f.want), f.got, f.name)
	}
}

func (e *covEnv) setBaselineRun(t *testing.T, runID uint64) {
	t.Helper()
	require.NoError(t, e.DB.Exec(`UPDATE assets_sync_units SET change_baseline_run_id = ? WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		runID, e.Account.ID, e.unit.ResourceType, e.unit.LocationType, e.unit.Location).Error)
}

var (
	covBaseline = time.Date(2026, 12, 1, 8, 0, 0, 123456000, time.UTC)
	covGapStart = time.Date(2026, 12, 10, 1, 2, 3, 456789000, time.UTC)
	covGapEnd   = time.Date(2026, 12, 5, 4, 5, 6, 987654000, time.UTC)
)

func TestUnitCoverageMissingUnitRow(t *testing.T) {
	e := newCovEnv(t)
	// A unit row of another location does not match.
	e.SeedUnit(t, unitspec.Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: "us-east-1", Region: "us-east-1"}, &covBaseline, nil, nil)
	want, err := unitspec.UnitFor("aws", "aws_instances", "eu-west-1", "eu-west-1a")
	require.NoError(t, err)
	got := e.coverage(t)
	require.Equal(t, history.UnitCoverage{Unit: history.UnitRef{ResourceType: want.ResourceType, LocationType: want.LocationType, Location: want.Location}}, got)
	require.Equal(t, covUnitRef, got.Unit)
}

func TestCoverageRecordingOffBeforeAnyDisabledWrite(t *testing.T) {
	e := newCovEnv(t)
	e.SeedUnit(t, e.unit, &covBaseline, nil, nil)
	e.setBaselineRun(t, 12)
	f, asOf := facts(t, e.DB, history.FactsConfig{RecordingEnabled: false, RetentionDays: 30})
	require.False(t, f.RecordingEnabled, "the disabled configuration is reported")
	require.Equal(t, 30, f.RetentionDays)
	requireInstant(t, asOf.Add(-30*24*time.Hour), f.RetentionHorizon, "retention_horizon")
	// Switching recording off opens no gap by itself.
	requireCoverage(t, history.UnitCoverage{Unit: covUnitRef, UnitKnown: true, BaselineAt: instant(covBaseline), BaselineRunID: ptr(uint64(12))}, e.coverage(t))
}

func TestCoverageGapAfterFirstDisabledWrite(t *testing.T) {
	e := newCovEnv(t)
	e.SeedUnit(t, e.unit, &covBaseline, nil, nil)
	e.setBaselineRun(t, 12)
	cascade := func(enabled bool, at time.Time) {
		t.Helper()
		require.NoError(t, e.DB.Transaction(func(tx *gorm.DB) error {
			return changes.NewRecorder(enabled).RecordCascadeTx(context.Background(), tx, changes.CascadeContext{
				AccountID: e.Account.ID, Source: changes.SourceScopeChange, ScopeRevision: 2, Regions: []string{"eu-west-1"}, Now: at,
			}, nil)
		}))
	}
	// The first disabled write opens the gap at its time and resets the
	// baseline.
	first := time.Date(2026, 12, 20, 10, 11, 12, 345678000, time.UTC)
	cascade(false, first)
	want := history.UnitCoverage{Unit: covUnitRef, UnitKnown: true, GapOpenSince: instant(first)}
	requireCoverage(t, want, e.coverage(t))

	// A later disabled write keeps the start.
	cascade(false, first.Add(time.Hour))
	requireCoverage(t, want, e.coverage(t))

	// Re-enabling, before any recovery sweep: the configuration and an
	// enabled cascade write leave the open gap as it was.
	f, _ := facts(t, e.DB, history.FactsConfig{RecordingEnabled: true, RetentionDays: 180})
	require.True(t, f.RecordingEnabled)
	cascade(true, first.Add(2*time.Hour))
	requireCoverage(t, want, e.coverage(t))
}

func TestUnitCoverageResetWithEarlierEvents(t *testing.T) {
	e := newCovEnv(t)
	e.SeedUnit(t, e.unit, &covBaseline, nil, nil)
	e.setBaselineRun(t, 11)
	ref := changeRef{e.Account.ID, "aws", "instance", 0}
	k, err := resource.ParseAssetKey(e.key, "instance")
	require.NoError(t, err)
	ref.rowID = k.ID
	var before []uint64
	for i := range 3 {
		c := addChange(t, e.Env, ref, covBaseline.Add(time.Duration(i+1)*time.Hour), "i-cov", "eu-west-1")
		before = append(before, c.ID)
	}
	// A reset (region removal) and a new baseline later on.
	reset := time.Date(2026, 12, 15, 0, 0, 0, 1000, time.UTC)
	e.SeedUnit(t, e.unit, &reset, nil, nil)
	e.setBaselineRun(t, 22)
	requireCoverage(t, history.UnitCoverage{Unit: covUnitRef, UnitKnown: true, BaselineAt: instant(reset), BaselineRunID: ptr(uint64(22))}, e.coverage(t))

	page, err := timeline(t, e.DB, scope.System(), bothCodes, "instance", e.key, firstPage(20))
	require.NoError(t, err)
	require.ElementsMatch(t, before, timelineIDs(page), "rows from before the reset are still returned")
	for _, r := range page.Rows {
		require.True(t, r.ObservedAt.Before(reset))
	}
}

func TestUnitCoverageRecovery(t *testing.T) {
	e := newCovEnv(t)
	e.SeedUnit(t, e.unit, &covBaseline, nil, &covGapEnd)
	e.setBaselineRun(t, 12)
	requireCoverage(t, history.UnitCoverage{Unit: covUnitRef, UnitKnown: true, BaselineAt: instant(covBaseline), BaselineRunID: ptr(uint64(12)),
		PreviousGapEndedAt: instant(covGapEnd)}, e.coverage(t))
}

func TestUnitCoverageOverlappingGaps(t *testing.T) {
	e := newCovEnv(t)
	e.SeedUnit(t, e.unit, nil, &covGapStart, &covGapEnd)
	requireCoverage(t, history.UnitCoverage{Unit: covUnitRef, UnitKnown: true, GapOpenSince: instant(covGapStart), PreviousGapEndedAt: instant(covGapEnd)}, e.coverage(t))
}

func TestUnitCoverageGCPZoneAndGlobal(t *testing.T) {
	env := assetstest.NewEnv(t, "gcp", "us-central1")
	rows := env.Seed(t,
		assetstest.Row{Table: "gcp_instances", NativeID: "vm-1", Region: "us-central1", Zone: "us-central1-b", Raw: map[string]any{"name": "vm-1"}},
		assetstest.Row{Table: "gcp_firewalls", NativeID: "fw-1", Region: "", Raw: map[string]any{"name": "fw-1"}},
	)
	instKey := resource.AssetKey{Provider: "gcp", Family: "instance", ID: rows[0].ID}.String()
	fwKey := resource.AssetKey{Provider: "gcp", Family: "firewall", ID: rows[1].ID}.String()
	zoneRef := history.UnitRef{ResourceType: "instance", LocationType: "zone", Location: "us-central1-b"}
	globalRef := history.UnitRef{ResourceType: "firewall", LocationType: "global", Location: "global"}
	requireCoverage(t, history.UnitCoverage{Unit: zoneRef}, readCoverage(t, env.DB, "instance", instKey))
	requireCoverage(t, history.UnitCoverage{Unit: globalRef}, readCoverage(t, env.DB, "firewall", fwKey))

	// Another zone of the region does not match; the asset's zone does.
	env.SeedUnit(t, unitspec.Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: "us-central1-c", Region: "us-central1", Zone: "us-central1-c"}, &covGapStart, nil, nil)
	requireCoverage(t, history.UnitCoverage{Unit: zoneRef}, readCoverage(t, env.DB, "instance", instKey))
	env.SeedUnit(t, unitspec.Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: "us-central1-b", Region: "us-central1", Zone: "us-central1-b"}, &covBaseline, nil, nil)
	env.SeedUnit(t, unitspec.Unit{Provider: "gcp", ResourceType: "firewall", LocationType: "global", Location: "global"}, nil, &covGapStart, nil)
	requireCoverage(t, history.UnitCoverage{Unit: zoneRef, UnitKnown: true, BaselineAt: instant(covBaseline)}, readCoverage(t, env.DB, "instance", instKey))
	requireCoverage(t, history.UnitCoverage{Unit: globalRef, UnitKnown: true, GapOpenSince: instant(covGapStart)}, readCoverage(t, env.DB, "firewall", fwKey))
}

func TestFactsSchemaInstalledOn(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "eu-west-1")
	var rows int64
	require.NoError(t, env.DB.Raw("SELECT count(*) FROM goose_db_version WHERE version_id = 28 AND is_applied").Scan(&rows).Error)
	require.EqualValues(t, 1, rows)
	// Goose stores a timezone-free timestamp; its date is reported as is,
	// whatever the session time zone.
	require.NoError(t, env.DB.Exec("UPDATE goose_db_version SET tstamp = '2026-12-30 23:59:59.5' WHERE version_id = 28").Error)
	cfg := history.FactsConfig{RecordingEnabled: true, RetentionDays: 180}
	repo := history.NewRepo(env.DB)
	for _, zone := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago", "UTC"} {
		require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, asOf time.Time) error {
			require.NoError(t, tx.Exec("SET LOCAL TIME ZONE '"+zone+"'").Error)
			f, err := repo.FactsTx(context.Background(), tx, cfg, asOf)
			require.NoError(t, err)
			require.Equal(t, ptr("2026-12-30"), f.SchemaInstalledOn, zone)
			return nil
		}))
	}
	f, _ := facts(t, env.DB, cfg)
	require.Equal(t, ptr("2026-12-30"), f.SchemaInstalledOn)

	require.NoError(t, env.DB.Exec("DELETE FROM goose_db_version WHERE version_id = 28").Error)
	f, _ = facts(t, env.DB, cfg)
	require.Nil(t, f.SchemaInstalledOn)
}

func TestFactsRetention(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", "eu-west-1")
	for _, enabled := range []bool{true, false} {
		f, asOf := facts(t, env.DB, history.FactsConfig{RecordingEnabled: enabled, RetentionDays: 180})
		require.Equal(t, enabled, f.RecordingEnabled)
		require.Equal(t, 180, f.RetentionDays)
		requireInstant(t, asOf.Add(-180*24*time.Hour), f.RetentionHorizon, "retention_horizon")

		f, _ = facts(t, env.DB, history.FactsConfig{RecordingEnabled: enabled, RetentionDays: 0})
		require.Equal(t, enabled, f.RecordingEnabled)
		require.Zero(t, f.RetentionDays)
		require.Nil(t, f.RetentionHorizon)
		require.NotNil(t, f.SchemaInstalledOn)
	}
}
