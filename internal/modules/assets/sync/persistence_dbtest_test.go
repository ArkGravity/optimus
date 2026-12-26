//go:build dbtest

package sync

import (
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

const driverSecret = "driver-secret-text"

// Real persistence failures, not failpoints: the database rejects a write and
// the raw driver error reaches the engine. They store 10002 "asset
// persistence failed" without driver text (Codex I3).
func TestPersistenceFailuresStoreDatabaseError(t *testing.T) {
	t.Run("publisher write inside the transaction", func(t *testing.T) {
		env := newSettleEnv(t)
		first := env.seed("a", "b")
		before := instanceStates(t, env.gdb)
		fenceBefore := readFence(t, env.gdb, env.unit())
		require.NoError(t, env.gdb.Exec(`CREATE FUNCTION reject_instance_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION '`+driverSecret+`'; END $$`).Error)
		require.NoError(t, env.gdb.Exec(`CREATE TRIGGER reject_instance_write BEFORE INSERT ON aws_instances FOR EACH ROW EXECUTE FUNCTION reject_instance_write()`).Error)
		env.ids = []string{"a", "c"}
		err := env.run()
		requireCode(t, err, apperr.CodeDBError)
		require.NotContains(t, err.Error(), driverSecret)
		run := unitRun(t, env.gdb, "instance")
		require.NotEqual(t, first.ID, run.ID)
		requireStored(t, run, apperr.CodeDBError, "asset persistence failed")
		require.EqualValues(t, 1, env.publishes.Load(), "the publisher ran and its write failed")
		require.Equal(t, before, instanceStates(t, env.gdb), "the transaction rolled back")
		require.Equal(t, fenceBefore, readFence(t, env.gdb, env.unit()), "the fence did not advance")
		require.NotContains(t, env.logs.String(), driverSecret)
	})
	t.Run("planning write", func(t *testing.T) {
		env := newSettleEnv(t)
		env.ids = []string{"a"}
		require.NoError(t, env.gdb.Exec(`CREATE FUNCTION reject_plan_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN IF NEW.planned_units IS NOT NULL AND OLD.planned_units IS NULL THEN RAISE EXCEPTION '`+driverSecret+`'; END IF; RETURN NEW; END $$`).Error)
		require.NoError(t, env.gdb.Exec(`CREATE TRIGGER reject_plan_write BEFORE UPDATE ON assets_sync_runs FOR EACH ROW EXECUTE FUNCTION reject_plan_write()`).Error)
		err := env.run()
		requireCode(t, err, apperr.CodeDBError)
		require.NotContains(t, err.Error(), driverSecret)
		var head models.AssetsSyncRun
		require.NoError(t, env.gdb.Where("resource_type = 'planning'").Order("id DESC").First(&head).Error)
		requireStored(t, head, apperr.CodeDBError, "asset persistence failed")
		require.NotNil(t, head.CloseReason)
		require.Equal(t, runs.ClosePlanningFailed, *head.CloseReason)
		require.Zero(t, env.publishes.Load())
		require.NotContains(t, env.logs.String(), driverSecret)
	})
}
