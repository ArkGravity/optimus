//go:build dbtest

package account_test

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/internal/modules/audit"
)

// cascadeFixture is one migrated database with one account, the real
// account service (real audit recorder, real change recorder) and two users.
type cascadeFixture struct {
	env           *assetstest.Env
	repo          *account.Repo
	svc           *account.Service
	editor, other uint64
	ctx           context.Context
}

func newCascadeFixture(t *testing.T, provider string, regions ...string) *cascadeFixture {
	t.Helper()
	env := assetstest.NewEnv(t, provider, regions...)
	f := &cascadeFixture{env: env, repo: account.NewRepo(env.DB), ctx: scope.WithGrants(context.Background(), scope.System())}
	f.svc = account.NewService(f.repo, audit.NewRecorder(env.DB), nil)
	f.svc.SetChangeRecorder(changes.NewRecorder(true))
	f.editor, f.other = f.user(t, "editor"), f.user(t, "deleter")
	return f
}

func (f *cascadeFixture) user(t *testing.T, name string) uint64 {
	t.Helper()
	u := models.User{Username: name, Email: name + "@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(t, f.env.DB.Create(&u).Error)
	return u.ID
}

func (f *cascadeFixture) setRevision(t *testing.T, revision int64) {
	t.Helper()
	require.NoError(t, f.env.DB.Exec("UPDATE cloud_accounts SET scope_revision = ? WHERE id = ?", revision, f.env.Account.ID).Error)
}

func (f *cascadeFixture) accountRow(t *testing.T) models.CloudAccount {
	t.Helper()
	var row models.CloudAccount
	require.NoError(t, f.env.DB.Unscoped().First(&row, f.env.Account.ID).Error)
	return row
}

func (f *cascadeFixture) setRegions(t *testing.T, regions ...string) error {
	t.Helper()
	_, err := f.svc.Update(f.ctx, f.editor, "", "", f.env.Account.ID, account.UpdateRequest{EnabledRegions: regions})
	return err
}

// changeRows returns the account's change rows matching where, by id.
func (f *cascadeFixture) changeRows(t *testing.T, where string, args ...any) []models.AssetsChange {
	t.Helper()
	var out []models.AssetsChange
	q := f.env.DB.Where("cloud_account_id = ?", f.env.Account.ID)
	if where != "" {
		q = q.Where(where, args...)
	}
	require.NoError(t, q.Order("id").Find(&out).Error)
	return out
}

func (f *cascadeFixture) countAudit(t *testing.T, action string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.env.DB.Model(&models.AuditLog{}).Where("action = ? AND target_id = ?", action, fmt.Sprint(f.env.Account.ID)).Count(&n).Error)
	return n
}

// deletedAt reads one asset row's stored deleted_at.
func (f *cascadeFixture) deletedAt(t *testing.T, table string, id uint64) *time.Time {
	t.Helper()
	var rows []struct{ DeletedAt *time.Time }
	require.NoError(t, f.env.DB.Raw("SELECT deleted_at FROM "+table+" WHERE id = ?", id).Scan(&rows).Error)
	require.Len(t, rows, 1)
	return rows[0].DeletedAt
}

// view is the publish-visible state of units (assets, unit rows and the
// account's change rows; runs are account-wide and left out).
func (f *cascadeFixture) view(t *testing.T, units ...unitspec.Unit) []assetstest.State {
	t.Helper()
	out := make([]assetstest.State, 0, len(units))
	for _, u := range units {
		s := f.env.Snapshot(t, u)
		s.Runs = nil
		out = append(out, s)
	}
	return out
}

// liveCount counts the account's live asset rows over every asset table,
// optionally in one region.
func (f *cascadeFixture) liveCount(t *testing.T, region string) int64 {
	t.Helper()
	var total int64
	for _, table := range unitspec.Tables() {
		q := "SELECT count(*) FROM " + table + " WHERE cloud_account_id = ? AND deleted_at IS NULL"
		args := []any{f.env.Account.ID}
		if region != "" {
			q += " AND region = ?"
			args = append(args, region)
		}
		var n int64
		require.NoError(t, f.env.DB.Raw(q, args...).Scan(&n).Error)
		total += n
	}
	return total
}

func kindNative(rows []models.AssetsChange) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Kind+":"+r.NativeID)
	}
	sort.Strings(out)
	return out
}

func awsRegion(rt, region string) unitspec.Unit {
	return unitspec.Unit{Provider: "aws", ResourceType: rt, LocationType: "region", Location: region, Region: region}
}

// syncer is the real AWS engine over the awstest fixture fetcher.
type syncer struct {
	f      *cascadeFixture
	fetch  *awstest.Fetcher
	engine *assetsync.Engine
}

func (f *cascadeFixture) syncer(t *testing.T) *syncer {
	t.Helper()
	fetch := awstest.NewFetcher()
	engine := awstest.NewEngine(t, f.env, fetch)
	engine.SetChangeRecorder(changes.NewRecorder(true))
	return &syncer{f: f, fetch: fetch, engine: engine}
}

func instances(ids ...string) []models.AWSInstance {
	out := []models.AWSInstance{}
	for _, id := range ids {
		out = append(out, models.AWSInstance{InstanceID: id, State: "running"})
	}
	return out
}

// round runs one manual account round and returns its planning head ID.
func (s *syncer) round(t *testing.T, wantErr bool) uint64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err := s.engine.RunAccount(ctx, s.f.env.Account.ID, "manual", &s.f.editor)
	if wantErr {
		require.Error(t, err)
	} else {
		require.NoError(t, err)
	}
	return s.f.latestHead(t)
}

func (f *cascadeFixture) latestHead(t *testing.T) uint64 {
	t.Helper()
	var head models.AssetsSyncRun
	require.NoError(t, f.env.DB.Where("cloud_account_id = ? AND resource_type = 'planning'", f.env.Account.ID).Order("id DESC").First(&head).Error)
	return head.ID
}

func (f *cascadeFixture) unitRun(t *testing.T, head uint64, u unitspec.Unit) models.AssetsSyncRun {
	t.Helper()
	var run models.AssetsSyncRun
	require.NoError(t, f.env.DB.Where("parent_run_id = ? AND resource_type = ? AND location_type = ? AND location = ?",
		head, u.ResourceType, u.LocationType, u.Location).First(&run).Error)
	return run
}

type unitRecording struct {
	ChangeBaselineAt                     *time.Time
	ChangeGapStartedAt, ChangeGapEndedAt *time.Time
}

func (f *cascadeFixture) recording(t *testing.T, u unitspec.Unit) unitRecording {
	t.Helper()
	var rows []unitRecording
	require.NoError(t, f.env.DB.Raw(`SELECT change_baseline_at, change_gap_started_at, change_gap_ended_at FROM assets_sync_units
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		f.env.Account.ID, u.ResourceType, u.LocationType, u.Location).Scan(&rows).Error)
	require.Len(t, rows, 1)
	return rows[0]
}

func TestRegionRemovalRecordsScopeRemovedWithNewRevision(t *testing.T) {
	f := newCascadeFixture(t, "gcp", "europe-west1", "us-central1")
	f.setRevision(t, 3)
	baseline := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	global := unitspec.Unit{Provider: "gcp", ResourceType: "network", LocationType: "global", Location: "global"}
	removed := unitspec.Unit{Provider: "gcp", ResourceType: "subnet", LocationType: "region", Location: "us-central1", Region: "us-central1"}
	kept := unitspec.Unit{Provider: "gcp", ResourceType: "subnet", LocationType: "region", Location: "europe-west1", Region: "europe-west1"}
	for _, u := range []unitspec.Unit{global, removed, kept} {
		f.env.SeedUnit(t, u, &baseline, nil, nil)
	}
	lastSeen := time.Date(2026, 12, 20, 10, 0, 0, 111111000, time.UTC)
	oldDeleted := time.Date(2026, 12, 2, 0, 0, 0, 222222000, time.UTC)
	seeded := f.env.Seed(t,
		assetstest.Row{Table: "gcp_subnets", NativeID: "sub-a", Region: "us-central1", LastSeenAt: lastSeen},
		assetstest.Row{Table: "gcp_subnets", NativeID: "sub-b", Region: "us-central1", LastSeenAt: lastSeen.Add(time.Second)},
		assetstest.Row{Table: "gcp_instances", NativeID: "vm-a", Region: "us-central1", Zone: "us-central1-a", LastSeenAt: lastSeen.Add(2 * time.Second)},
		assetstest.Row{Table: "gcp_subnets", NativeID: "sub-old", Region: "us-central1", LastSeenAt: lastSeen, DeletedAt: &oldDeleted},
		assetstest.Row{Table: "gcp_networks", NativeID: "net-a", LastSeenAt: lastSeen},
		assetstest.Row{Table: "gcp_firewalls", NativeID: "fw-a", LastSeenAt: lastSeen},
		assetstest.Row{Table: "gcp_subnets", NativeID: "sub-eu", Region: "europe-west1", LastSeenAt: lastSeen},
	)
	keptView := f.view(t, global, kept)

	require.NoError(t, f.setRegions(t, "europe-west1"))
	require.EqualValues(t, 4, f.accountRow(t).ScopeRevision)

	rows := f.changeRows(t, "")
	require.Equal(t, []string{"scope_removed:sub-a", "scope_removed:sub-b", "scope_removed:vm-a"}, kindNative(rows))
	byNative := map[string]assetstest.Row{}
	for _, r := range seeded {
		byNative[r.NativeID] = r
	}
	for _, c := range rows {
		seed := byNative[c.NativeID]
		_, d, _ := unitspec.DescriptorByTable(seed.Table)
		require.Equal(t, "gcp", c.Provider)
		require.Equal(t, d.Family, c.Family)
		require.Equal(t, seed.ID, c.AssetRowID)
		require.Equal(t, "us-central1", c.Region)
		require.Equal(t, changes.EvidenceLocalScope, c.Evidence)
		require.Equal(t, changes.SourceScopeChange, c.Source)
		require.EqualValues(t, 4, c.ScopeRevision, "the new revision")
		require.Equal(t, &f.editor, c.TriggeredByUserID)
		require.Nil(t, c.RunID)
		require.Nil(t, c.RoundID)
		require.Nil(t, c.Trigger)
		require.Nil(t, c.Before)
		require.Nil(t, c.After)
		require.True(t, seed.LastSeenAt.Equal(*c.PreviousObservedAt))
		stored := f.deletedAt(t, seed.Table, seed.ID)
		require.NotNil(t, stored)
		require.True(t, stored.Equal(*c.AssetDeletedAt), "asset_deleted_at is the stored tombstone")
		require.True(t, stored.Equal(c.ObservedAt), "observed_at is the cascade time")
	}
	require.True(t, rows[0].ObservedAt.Equal(rows[2].ObservedAt), "one cascade time")
	// The earlier tombstone is not touched again.
	require.True(t, oldDeleted.Equal(*f.deletedAt(t, "gcp_subnets", byNative["sub-old"].ID)))
	// Global families and the kept region are untouched, baseline included.
	require.Equal(t, keptView[0].Assets, f.view(t, global)[0].Assets)
	require.Equal(t, keptView[0].Unit, f.view(t, global)[0].Unit)
	require.Equal(t, keptView[1].Assets, f.view(t, kept)[0].Assets)
	require.Equal(t, keptView[1].Unit, f.view(t, kept)[0].Unit)
	require.Nil(t, f.recording(t, removed).ChangeBaselineAt, "the removed region's unit restarts its baseline")
	require.EqualValues(t, 1, f.countAudit(t, "assets.cloud_account.update"))
}

func TestRegionReaddReappearsLocalScopeAndBaselinesNewIDs(t *testing.T) {
	f := newCascadeFixture(t, "aws", "us-east-1", "us-west-2")
	s := f.syncer(t)
	s.fetch.Round("instance", "us-east-1", instances("i-a", "i-b"))
	s.fetch.Round("instance", "us-west-2", instances("i-w"))
	s.round(t, false)
	require.Empty(t, f.changeRows(t, ""), "the first publish is a baseline")

	require.NoError(t, f.setRegions(t, "us-west-2"))
	removal := f.changeRows(t, "kind = ?", changes.KindScopeRemoved)
	require.Equal(t, []string{"scope_removed:i-a", "scope_removed:i-b"}, kindNative(removal))
	require.NoError(t, f.setRegions(t, "us-east-1", "us-west-2"))

	s.fetch.Round("instance", "us-east-1", instances("i-a", "i-b", "i-new"))
	s.fetch.Round("instance", "us-west-2", instances("i-w", "i-w2"))
	head := s.round(t, false)
	rows := f.changeRows(t, "round_id = ?", head)
	require.Equal(t, []string{"first_seen:i-w2", "reappeared:i-a", "reappeared:i-b"}, kindNative(rows),
		"new IDs of the re-added region are baselined; the other region still records first_seen")
	for _, c := range rows {
		if c.Kind != changes.KindReappeared {
			require.Equal(t, "us-west-2", c.Region)
			continue
		}
		require.Equal(t, changes.EvidenceLocalScope, c.Evidence)
		require.NotNil(t, c.PreviousObservedAt)
		require.True(t, removal[0].ObservedAt.Equal(*c.PreviousObservedAt), "bound to the removal")
	}
	run := f.unitRun(t, head, awsRegion("instance", "us-east-1"))
	require.True(t, run.StartedAt.Equal(*f.recording(t, awsRegion("instance", "us-east-1")).ChangeBaselineAt))
}

func TestAccountDeletionRecordsWithLockedRevision(t *testing.T) {
	f := newCascadeFixture(t, "aws", "us-east-1", "us-west-2")
	f.setRevision(t, 5)
	baseline := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	units := []unitspec.Unit{awsRegion("instance", "us-east-1"), awsRegion("network", "us-west-2")}
	for _, u := range units {
		f.env.SeedUnit(t, u, &baseline, nil, nil)
	}
	oldDeleted := time.Date(2026, 12, 2, 0, 0, 0, 333333000, time.UTC)
	seeded := f.env.Seed(t,
		assetstest.Row{Table: "aws_instances", NativeID: "i-1", Region: "us-east-1"},
		assetstest.Row{Table: "aws_vpcs", NativeID: "vpc-1", Region: "us-west-2"},
		assetstest.Row{Table: "aws_instances", NativeID: "i-old", Region: "us-east-1", DeletedAt: &oldDeleted},
	)
	unitsBefore := f.view(t, units...)

	cascaded, err := f.svc.Delete(f.ctx, f.other, "", "", f.env.Account.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, cascaded)
	rows := f.changeRows(t, "")
	require.Equal(t, []string{"account_deleted:i-1", "account_deleted:vpc-1"}, kindNative(rows))
	for _, c := range rows {
		require.Equal(t, changes.SourceAccountDelete, c.Source)
		require.Equal(t, changes.EvidenceLocalScope, c.Evidence)
		require.EqualValues(t, 5, c.ScopeRevision, "the locked account's revision")
		require.Equal(t, &f.other, c.TriggeredByUserID, "the deleter")
		require.Nil(t, c.RunID)
		table := map[string]string{"i-1": "aws_instances", "vpc-1": "aws_vpcs"}[c.NativeID]
		require.True(t, f.deletedAt(t, table, c.AssetRowID).Equal(*c.AssetDeletedAt))
	}
	require.True(t, oldDeleted.Equal(*f.deletedAt(t, "aws_instances", seeded[2].ID)))
	for i, s := range f.view(t, units...) {
		require.Equal(t, unitsBefore[i].Unit, s.Unit, "deletion changes no unit row")
	}
	require.True(t, f.accountRow(t).DeletedAt.Valid)
}

func TestAccountDeletionAuditFailureRollsBackChanges(t *testing.T) {
	f := newCascadeFixture(t, "aws", "us-east-1")
	f.env.Seed(t, assetstest.Row{Table: "aws_instances", NativeID: "i-1", Region: "us-east-1"})
	units := []unitspec.Unit{awsRegion("instance", "us-east-1")}
	before := f.view(t, units...)
	db := f.env.DB
	require.NoError(t, db.Exec(`CREATE FUNCTION fail_cascade_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit rejected'; END $$`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_cascade_audit BEFORE INSERT ON audit_logs FOR EACH ROW EXECUTE FUNCTION fail_cascade_audit()`).Error)
	t.Cleanup(func() {
		db.Exec(`DROP TRIGGER IF EXISTS fail_cascade_audit ON audit_logs`)
		db.Exec(`DROP FUNCTION IF EXISTS fail_cascade_audit()`)
	})
	_, err := f.svc.Delete(f.ctx, f.other, "", "", f.env.Account.ID)
	require.Error(t, err)
	require.Empty(t, f.changeRows(t, ""))
	require.Equal(t, before, f.view(t, units...))
	require.False(t, f.accountRow(t).DeletedAt.Valid, "the account stays alive")
	_, err = f.repo.FindByID(f.ctx, f.env.Account.ID)
	require.NoError(t, err)
}

func TestCascadeRecorderFailureRollsBack(t *testing.T) {
	setup := func(t *testing.T) (*cascadeFixture, []unitspec.Unit) {
		f := newCascadeFixture(t, "aws", "us-east-1", "us-west-2")
		f.setRevision(t, 2)
		f.env.Seed(t,
			assetstest.Row{Table: "aws_instances", NativeID: "i-1", Region: "us-east-1"},
			assetstest.Row{Table: "aws_subnets", NativeID: "subnet-1", Region: "us-east-1"},
			assetstest.Row{Table: "aws_instances", NativeID: "i-2", Region: "us-west-2"},
		)
		baseline := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		units := []unitspec.Unit{awsRegion("instance", "us-east-1"), awsRegion("network", "us-east-1"), awsRegion("instance", "us-west-2")}
		for _, u := range units {
			f.env.SeedUnit(t, u, &baseline, nil, nil)
		}
		return f, units
	}
	t.Run("removal", func(t *testing.T) {
		f, units := setup(t)
		accountBefore, before := f.accountRow(t), f.view(t, units...)
		assetstest.FailChangeInserts(t, f.env.DB, 0)
		require.Error(t, f.setRegions(t, "us-west-2"))
		require.Equal(t, accountBefore, f.accountRow(t), "regions and revision roll back")
		require.Equal(t, before, f.view(t, units...))
		require.Zero(t, f.countAudit(t, "assets.cloud_account.update"))
	})
	t.Run("deletion", func(t *testing.T) {
		f, units := setup(t)
		accountBefore, before := f.accountRow(t), f.view(t, units...)
		assetstest.FailChangeInserts(t, f.env.DB, 0)
		_, err := f.svc.Delete(f.ctx, f.other, "", "", f.env.Account.ID)
		require.Error(t, err)
		require.Equal(t, accountBefore, f.accountRow(t))
		require.Equal(t, before, f.view(t, units...))
		require.Zero(t, f.countAudit(t, "assets.cloud_account.delete"))
	})
}

func TestDisabledRemovalReaddWithoutSweep(t *testing.T) {
	f := newCascadeFixture(t, "aws", "us-east-1", "us-west-2")
	s := f.syncer(t)
	s.fetch.Round("instance", "us-east-1", instances("i-a"))
	s.fetch.Round("instance", "us-west-2", instances("i-w"))
	s.round(t, false)

	f.svc.SetChangeRecorder(changes.NewRecorder(false))
	require.NoError(t, f.setRegions(t, "us-west-2"))
	require.Empty(t, f.changeRows(t, ""), "a disabled cascade writes no rows")
	east := awsRegion("instance", "us-east-1")
	gap := f.recording(t, east)
	require.NotNil(t, gap.ChangeGapStartedAt)
	require.Nil(t, gap.ChangeBaselineAt)

	f.svc.SetChangeRecorder(changes.NewRecorder(true))
	require.NoError(t, f.setRegions(t, "us-east-1", "us-west-2"))
	s.fetch.Round("instance", "us-east-1", instances("i-a", "i-new"))
	head := s.round(t, false)
	rows := f.changeRows(t, "round_id = ?", head)
	require.Equal(t, []string{"reappeared:i-a"}, kindNative(rows), "new IDs are baselined after the gap")
	require.Equal(t, changes.EvidenceSweep, rows[0].Evidence)
	require.Nil(t, rows[0].PreviousObservedAt, "no exit bounds a reappearance across the gap")
	run := f.unitRun(t, head, east)
	after := f.recording(t, east)
	require.Nil(t, after.ChangeGapStartedAt)
	require.NotNil(t, after.ChangeGapEndedAt)
	require.True(t, run.StartedAt.Equal(*after.ChangeGapEndedAt))
	require.True(t, run.StartedAt.Equal(*after.ChangeBaselineAt))
}

// TestCascadeWhilePublishWaits holds a publish between its fetch and its
// account lock while a transaction that holds the account lock runs the
// cascade exactly as the service does, with the real change recorder.
func TestCascadeWhilePublishWaits(t *testing.T) {
	for _, mode := range []string{"removal", "deletion"} {
		t.Run(mode, func(t *testing.T) {
			f := newCascadeFixture(t, "aws", "us-east-1", "us-west-2")
			s := f.syncer(t)
			s.fetch.Round("instance", "us-east-1", instances("i-a", "i-b"))
			s.fetch.Round("instance", "us-west-2", instances("i-w"))
			s.fetch.Round("security_group", "us-east-1", []models.AWSSecurityGroup{{GroupID: "sg-a"}})
			s.round(t, false)
			require.Empty(t, f.changeRows(t, ""))
			liveRegion := "us-east-1"
			if mode == "deletion" {
				liveRegion = ""
			}
			liveBefore := f.liveCount(t, liveRegion)
			require.Positive(t, liveBefore)

			// instance/us-east-1 is the round's first unit: it stops at the barrier.
			reached, release := s.fetch.Barrier("instance")
			defer release()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- s.engine.RunAccount(ctx, f.env.Account.ID, "manual", &f.editor) }()
			select {
			case <-reached:
			case err := <-done:
				t.Fatalf("sync finished before the barrier: %v", err)
			case <-time.After(30 * time.Second):
				t.Fatal("barrier not reached")
			}
			head := f.latestHead(t)

			tx := f.env.DB.WithContext(ctx).Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			row, err := f.repo.FindByIDForUpdate(ctx, tx, f.env.Account.ID)
			require.NoError(t, err)
			release()
			require.Eventually(t, func() bool {
				var n int64
				err := f.env.DB.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
AND wait_event_type = 'Lock' AND query ILIKE '%cloud_accounts%'`).Scan(&n).Error
				return err == nil && n > 0
			}, 10*time.Second, 10*time.Millisecond, "the publish must wait on the account lock")

			recorder := changes.NewRecorder(true)
			cc := changes.CascadeContext{AccountID: row.ID, ActorID: &f.editor}
			var regions []string
			if mode == "removal" {
				regions = []string{"us-east-1"}
				n, err := f.repo.UpdateTx(ctx, tx, row.ID, map[string]any{"enabled_regions": models.StringArray{"us-west-2"}, "scope_revision": row.ScopeRevision + 1})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				cc.Source, cc.ScopeRevision, cc.Regions = changes.SourceScopeChange, row.ScopeRevision+1, regions
			} else {
				cc.Source, cc.ScopeRevision = changes.SourceAccountDelete, row.ScopeRevision
			}
			res, err := f.repo.CascadeSoftDeleteResourcesReturning(ctx, tx, row.ID, regions)
			require.NoError(t, err)
			cc.Now = res.Now
			require.NoError(t, recorder.RecordCascadeTx(ctx, tx, cc, res.Rows))
			if mode == "deletion" {
				_, err := f.repo.DeletePoliciesForAccountTx(ctx, tx, row.ID)
				require.NoError(t, err)
				n, err := f.repo.SoftDeleteTx(ctx, tx, row.ID)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			}
			require.NoError(t, tx.Commit().Error)
			select {
			case err := <-done:
				require.Error(t, err)
			case <-time.After(30 * time.Second):
				t.Fatal("the waiting publish did not finish after the cascade committed")
			}

			held := f.unitRun(t, head, awsRegion("instance", "us-east-1"))
			require.Equal(t, "failed", held.Status)
			require.EqualValues(t, errs.CodeAssetsConfig, held.ErrorCode, "the waiting publish sees the changed scope")
			require.Empty(t, f.changeRows(t, "source = ?", changes.SourceSync), "no sync rows at all")
			require.Empty(t, f.changeRows(t, "round_id = ?", head))
			exits := f.changeRows(t, "")
			require.Len(t, exits, int(liveBefore), "exactly one exit per previously live row")
			ids := map[string]bool{}
			for _, c := range exits {
				ids[fmt.Sprintf("%s:%d", c.Family, c.AssetRowID)] = true
			}
			require.Len(t, ids, int(liveBefore), "distinct assets")

			if mode == "removal" {
				// The next eligible sweep of the remaining region writes no
				// duplicate exit for the removed rows.
				next := s.round(t, false)
				require.Equal(t, "success", f.unitRun(t, next, awsRegion("instance", "us-west-2")).Status)
				require.Empty(t, f.changeRows(t, "round_id = ?", next))
				require.Len(t, f.changeRows(t, ""), int(liveBefore))
				return
			}
			require.True(t, f.accountRow(t).DeletedAt.Valid)
			list, err := f.svc.List(f.ctx, account.ListQuery{Page: 1, Size: 20})
			require.NoError(t, err)
			require.False(t, slices.ContainsFunc(list.Items, func(s account.Summary) bool { return s.ID == f.env.Account.ID }))
			require.Error(t, s.engine.RunAccount(ctx, f.env.Account.ID, "manual", &f.editor), "sync refused")
			require.Len(t, f.changeRows(t, ""), int(liveBefore))
		})
	}
}
