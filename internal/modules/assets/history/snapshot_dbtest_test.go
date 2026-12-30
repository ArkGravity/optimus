//go:build dbtest

package history_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// readState is everything one request reads inside its ReadTx.
type readState struct {
	first, cursorPage history.ChangePage
	timeline          history.TimelinePage
	facts             history.HistoryFacts
}

func TestReadTxSnapshotAndClock(t *testing.T) {
	w := historyworld.Build(t)
	target := w.Asset(t, w.A.ID, "web-a-instance-1")
	tagged := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance}, TagExact: map[string]string{"env": "prod"}}}}
	cfg := history.FactsConfig{RecordingEnabled: true, RetentionDays: 180}
	f := w.Window(5)
	f.Family = "instance"
	ctx := context.Background()
	session, logs := captured(w.DB)
	repo := history.NewRepo(session)

	read := func(tx *gorm.DB, asOf time.Time, s *readState) {
		t.Helper()
		var err error
		s.first, err = repo.ListChangesTx(ctx, tx, tagged, asOf, f)
		require.NoError(t, err)
		require.True(t, s.first.HasOlder)
		cf := f
		cf.Cursor, _ = s.first.CursorTuples()
		s.cursorPage, err = repo.ListChangesTx(ctx, tx, tagged, asOf, cf)
		require.NoError(t, err)
		require.True(t, s.cursorPage.HasNewer, "the probe ran")
		s.timeline, err = repo.TimelineTx(ctx, tx, tagged, bothCodes, asOf, "instance", target.Key(), firstPage(100))
		require.NoError(t, err)
		s.facts, err = repo.FactsTx(ctx, tx, cfg, asOf)
		require.NoError(t, err)
	}

	var before, after readState
	var asOf time.Time
	logs.take()
	require.NoError(t, repo.ReadTx(ctx, func(tx *gorm.DB, at time.Time) error {
		asOf = at
		var iso, ro, jit string
		require.NoError(t, tx.Raw("SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only'), current_setting('jit')").Row().Scan(&iso, &ro, &jit))
		require.Equal(t, "repeatable read", iso)
		require.Equal(t, "on", ro)
		require.Equal(t, "off", jit)

		first, err := repo.ListChangesTx(ctx, tx, tagged, at, f)
		require.NoError(t, err)
		require.NotEmpty(t, first.Rows)
		read(tx, at, &before)
		require.Equal(t, first, before.first)

		// A second session prunes a row of the page, hides the asset behind
		// its tags and removes the Goose row, and commits.
		pruned := before.first.Rows[0].ID
		require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE id = ?", pruned).Error)
		require.NoError(t, w.DB.Exec(`UPDATE aws_instances SET tags = '{"env":"dev"}' WHERE id = ?`, target.ID).Error)
		require.NoError(t, w.DB.Exec("DELETE FROM goose_db_version WHERE version_id = 28").Error)

		read(tx, at, &after)
		return nil
	}))
	require.Equal(t, before, after, "every read observes the snapshot")
	require.NotNil(t, before.facts.SchemaInstalledOn)
	requireInstant(t, asOf.Add(-180*24*time.Hour), after.facts.RetentionHorizon, "retention_horizon")

	sqls := logs.take()
	require.NotEmpty(t, sqls)
	require.True(t, strings.Contains(sqls[0], "clock_timestamp()"), "the clock is the first statement: %s", sqls[0])
	require.Contains(t, sqls[1], "SET LOCAL jit = off")

	// Outside the snapshot the commit is visible.
	_, err := timeline(t, w.DB, tagged, bothCodes, "instance", target.Key(), firstPage(100))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	page, _ := list(t, w.DB, tagged, f)
	require.NotEqual(t, before.first.Rows, page.Rows)
	fresh, _ := facts(t, w.DB, cfg)
	require.Nil(t, fresh.SchemaInstalledOn)
}
