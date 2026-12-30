//go:build dbtest

package assetstest_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

const region = "us-east-1"

var networkUnit = unitspec.Unit{Provider: "aws", ResourceType: "network", LocationType: "region", Location: region, Region: region}

func TestSeedExplicitIDsAndTombstones(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	seen := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tomb := time.Date(2026, 12, 2, 11, 30, 15, 123456000, time.UTC) // non-zero microseconds
	rows := env.Seed(t,
		assetstest.Row{Table: "aws_instances", ID: 10_000_000, NativeID: "i-explicit", Region: region, LastSeenAt: seen, Raw: map[string]any{"state": "running"}},
		assetstest.Row{Table: "aws_instances", ID: 10_000_001, NativeID: "i-tomb", Region: region, LastSeenAt: seen, DeletedAt: &tomb},
		assetstest.Row{Table: "aws_vpcs", ID: 7, NativeID: "vpc-7", Region: region, LastSeenAt: seen},
		assetstest.Row{Table: "aws_subnets", ID: 7, NativeID: "subnet-7", Region: region, LastSeenAt: seen},
		assetstest.Row{Table: "aws_instances", NativeID: "i-seq", Region: region},
	)
	require.EqualValues(t, 10_000_000, rows[0].ID)
	require.NotZero(t, rows[4].ID)

	var live models.AWSInstance
	require.NoError(t, env.DB.First(&live, 10_000_000).Error)
	require.Equal(t, "i-explicit", live.InstanceID)
	require.Equal(t, "running", live.State)
	require.True(t, live.LastSeenAt.Equal(seen))

	var dead models.AWSInstance
	require.NoError(t, env.DB.Unscoped().First(&dead, 10_000_001).Error)
	require.True(t, dead.DeletedAt.Valid)
	require.True(t, dead.DeletedAt.Time.Equal(tomb), "deleted_at keeps microseconds: %s", dead.DeletedAt.Time)

	var vpc models.AWSVPC
	require.NoError(t, env.DB.First(&vpc, 7).Error)
	require.Equal(t, "vpc-7", vpc.VPCID)
	var subnet models.AWSSubnet
	require.NoError(t, env.DB.First(&subnet, 7).Error)
	require.Equal(t, "subnet-7", subnet.SubnetID)

	state := env.Snapshot(t, networkUnit)
	require.Len(t, state.Assets, 2)
	require.Equal(t, "aws_subnets", state.Assets[0]["_table"])
	require.Equal(t, "aws_vpcs", state.Assets[1]["_table"])
}

func TestAdmitReturnsHeadID(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	a := env.Admit(t, networkUnit, "manual", nil)
	require.NotZero(t, a.HeadID)
	require.NotZero(t, a.RunID)
	require.NotEqual(t, a.HeadID, a.RunID)
	require.Positive(t, a.Attempt)
	require.False(t, a.SweepAt.IsZero())
	require.Equal(t, networkUnit, a.Unit)

	var head models.AssetsSyncRun
	require.NoError(t, env.DB.First(&head, a.HeadID).Error)
	require.Equal(t, "planning", head.ResourceType)
	var child struct {
		ParentRunID uint64
		Attempt     int64
		Status      string
	}
	require.NoError(t, env.DB.Raw("SELECT parent_run_id, attempt, status FROM assets_sync_runs WHERE id = ?", a.RunID).Scan(&child).Error)
	require.Equal(t, a.HeadID, child.ParentRunID)
	require.Equal(t, a.Attempt, child.Attempt)
	require.Equal(t, "running", child.Status)
}

func TestSnapshotDetectsAnyFieldChange(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	seen := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	rows := env.Seed(t,
		assetstest.Row{Table: "aws_vpcs", ID: 7, NativeID: "vpc-7", Region: region, LastSeenAt: seen},
		assetstest.Row{Table: "aws_subnets", ID: 7, NativeID: "subnet-7", Region: region, LastSeenAt: seen},
		assetstest.Row{Table: "aws_vpcs", ID: 8, NativeID: "vpc-other-region", Region: "eu-west-1", LastSeenAt: seen},
	)
	env.SeedUnit(t, networkUnit, &seen, nil, nil)
	base := env.Snapshot(t, networkUnit)
	require.Len(t, base.Assets, 2, "the sibling region row is outside the unit")
	require.Len(t, base.Unit, 1)
	require.Equal(t, base, env.Snapshot(t, networkUnit))

	// A row outside the unit predicate is invisible to the snapshot.
	require.NoError(t, env.DB.Exec("UPDATE aws_vpcs SET last_seen_at = last_seen_at + interval '1 microsecond' WHERE id = ?", rows[2].ID).Error)
	require.Equal(t, base, env.Snapshot(t, networkUnit))

	gap := seen.Add(time.Hour)
	env.SeedUnit(t, networkUnit, &seen, &gap, nil)
	require.NotEqual(t, base, env.Snapshot(t, networkUnit), "gap field change")
	env.SeedUnit(t, networkUnit, &seen, nil, nil)
	require.Equal(t, base, env.Snapshot(t, networkUnit))

	require.NoError(t, env.DB.Exec("UPDATE aws_subnets SET last_seen_at = last_seen_at + interval '1 microsecond' WHERE id = 7").Error)
	require.NotEqual(t, base, env.Snapshot(t, networkUnit), "last_seen_at change")
}

func TestFetcherBarrier(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	f := awstest.NewFetcher()
	f.Round("instance", region, []models.AWSInstance{{InstanceID: "i-barrier"}})
	engine := awstest.NewEngine(t, env, f)
	reached, release := f.Barrier("instance")
	defer release()

	done := make(chan error, 1)
	go func() { done <- engine.RunAccount(context.Background(), env.Account.ID, "manual", nil) }()
	select {
	case <-reached:
	case err := <-done:
		t.Fatalf("sync finished before the barrier: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("barrier not reached")
	}

	// In the fetch-to-lock window no other session holds a transaction.
	var open int64
	require.NoError(t, env.DB.Raw(`SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid() AND xact_start IS NOT NULL`).Scan(&open).Error)
	require.Zero(t, open, "no publish transaction is open at the barrier")
	var count int64
	require.NoError(t, env.DB.Model(&models.AWSInstance{}).Count(&count).Error)
	require.Zero(t, count)

	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("sync did not finish after release")
	}
	var stored models.AWSInstance
	require.NoError(t, env.DB.First(&stored).Error)
	require.Equal(t, "i-barrier", stored.InstanceID)
	require.Equal(t, region, stored.Region)
}

func TestScriptRoundsFailAndRepeatLast(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region, "eu-west-1")
	f := awstest.NewFetcher()
	f.Round("instance", region, []models.AWSInstance{{InstanceID: "i-1"}})
	f.Round("instance", region, []models.AWSInstance{{InstanceID: "i-2"}})
	f.Round("instance", "eu-west-1", []models.AWSInstance{{InstanceID: "i-eu"}})
	engine := awstest.NewEngine(t, env, f)
	names := func() []string {
		var out []string
		require.NoError(t, env.DB.Model(&models.AWSInstance{}).Order("instance_id").Pluck("instance_id", &out).Error)
		return out
	}
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))
	require.Equal(t, []string{"i-1", "i-eu"}, names())
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))
	require.Equal(t, []string{"i-2", "i-eu"}, names())
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))
	require.Equal(t, []string{"i-2", "i-eu"}, names(), "the last round repeats")
	// A round queued after the last one was served replaces it at once.
	f.Fail("instance", "eu-west-1", context.DeadlineExceeded)
	require.Error(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))
	require.Error(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil), "the failure repeats")
	require.Equal(t, []string{"i-2", "i-eu"}, names(), "a failed fetch prunes nothing")
	f.Round("instance", "eu-west-1", nil)
	require.NoError(t, engine.RunAccount(context.Background(), env.Account.ID, "manual", nil))
	require.Equal(t, []string{"i-2"}, names(), "an empty round is an authoritative empty sweep")
}

func TestFailChangeInsertsAndCaptureLogs(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	a := env.Admit(t, networkUnit, "manual", nil)
	insert := func(native string) error {
		trigger := "manual"
		return env.DB.Create(&models.AssetsChange{CloudAccountID: env.Account.ID, Provider: "aws", Family: "vpc", AssetRowID: 1, NativeID: native, Region: region,
			Kind: "first_seen", Evidence: "sweep", ProjectionVersion: 1, ObservedAt: a.SweepAt, Source: "sync", ScopeRevision: 1,
			RunID: &a.RunID, RoundID: &a.HeadID, Trigger: &trigger}).Error
	}
	t.Run("fail", func(t *testing.T) {
		assetstest.FailChangeInserts(t, env.DB, 1)
		require.NoError(t, insert("vpc-a"))
		err := insert("vpc-b")
		require.Error(t, err)
		require.Contains(t, err.Error(), assetstest.FailChangeInsertsMessage)
	})
	require.NoError(t, insert("vpc-c"), "cleanup dropped the trigger")
	got := env.ChangesForRun(t, a.RunID)
	require.Len(t, got, 2)
	require.Equal(t, "vpc-a", got[0].NativeID)
	require.Equal(t, "vpc-c", got[1].NativeID)

	logger, records := assetstest.CaptureLogs(t)
	logger.With("run_id", a.RunID).WithGroup("counts").Warn("assets.sync.changes.inconsistent", "seen", 3)
	recs := records()
	require.Len(t, recs, 1)
	require.Equal(t, "assets.sync.changes.inconsistent", recs[0].Message)
	require.Equal(t, a.RunID, recs[0].Attrs["run_id"])
	require.EqualValues(t, 3, recs[0].Attrs["counts.seen"])
}

func TestAddAccountSameDB(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	b := env.AddAccount(t, "aliyun", "cn-hangzhou", "cn-shanghai")
	g := env.AddAccount(t, "gcp", "europe-west1")
	require.NotEqual(t, env.Account.ID, b.ID)
	require.Equal(t, "aliyun", b.Provider)
	require.Equal(t, models.StringArray{"cn-hangzhou", "cn-shanghai"}, b.EnabledRegions)
	require.Equal(t, assetstest.GCPProjectID, g.ProjectID)

	var accounts []models.CloudAccount
	require.NoError(t, env.DB.Order("id").Find(&accounts).Error)
	require.Len(t, accounts, 3, "every account lives in the Env's single database")
	keys := map[uint64]bool{}
	for _, a := range accounts {
		keys[a.CloudKeyID] = true
	}
	require.Len(t, keys, 3, "each account has its own cloud key")

	rows := env.SeedFor(t, b.ID, assetstest.Row{Table: "aliyun_vpcs", ID: 7, NativeID: "vpc-b", Region: "cn-hangzhou"})
	env.Seed(t, assetstest.Row{Table: "aws_vpcs", ID: 7, NativeID: "vpc-a", Region: region})
	require.EqualValues(t, 7, rows[0].ID)
	var owner uint64
	require.NoError(t, env.DB.Raw("SELECT cloud_account_id FROM aliyun_vpcs WHERE id = 7").Scan(&owner).Error)
	require.Equal(t, b.ID, owner)
	require.NoError(t, env.DB.Raw("SELECT cloud_account_id FROM aws_vpcs WHERE id = 7").Scan(&owner).Error)
	require.Equal(t, env.Account.ID, owner)
	// A soft-deleted account keeps its key name; the next account still gets
	// fresh names.
	require.NoError(t, env.DB.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", g.ID).Error)
	d := env.AddAccount(t, "aws", region)
	require.NotEqual(t, g.ID, d.ID)
}

func TestInsertChangeRejectsInvalidShape(t *testing.T) {
	env := assetstest.NewEnv(t, "aws", region)
	at := time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)
	run, round, trigger := uint64(11), uint64(10), "cron"
	valid := models.AssetsChange{CloudAccountID: env.Account.ID, Provider: "aws", Family: "instance", AssetRowID: 1, NativeID: "i-1", Region: region,
		Kind: "updated", Evidence: "sweep", ChangedFields: models.StringArray{"status"}, ProjectionVersion: 1, ObservedAt: at,
		Source: "sync", ScopeRevision: 1, RunID: &run, RoundID: &round, Trigger: &trigger}
	got := env.InsertChange(t, valid)
	require.NotZero(t, got.ID)
	require.True(t, got.ObservedAt.Equal(at))

	invalid := valid
	invalid.ChangedFields = models.StringArray{}
	_, err := env.TryInsertChange(invalid)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ck_assets_changes_updated")
	var stored int64
	require.NoError(t, env.DB.Raw("SELECT count(*) FROM assets_changes").Scan(&stored).Error)
	require.EqualValues(t, 1, stored, "the helper never repairs an invalid row")
}
