//go:build dbtest

package policyrows_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy/policyrows"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// The cascade binds the locked IDs as one array parameter, so a subject with
// more policies than the protocol's 65,535 bind parameters is still deleted.
func TestDeleteTx_ManyPolicies(t *testing.T) {
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(td)
	u := dbtest.SeedUser(t, gdb, "many")
	other := dbtest.SeedUser(t, gdb, "other")
	const n = 65600
	require.NoError(t, gdb.Exec(`INSERT INTO asset_access_policies (name, user_id, kind, account_mode, families)
		SELECT 'p', ?, 'resource_read', 'all', '{instance}' FROM generate_series(1, ?)`, u.ID, n).Error)
	require.NoError(t, gdb.Exec(`INSERT INTO asset_access_policies (name, user_id, kind, account_mode, families)
		VALUES ('keep', ?, 'resource_read', 'all', '{instance}')`, other.ID).Error)

	var deleted []uint64
	require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
		var err error
		deleted, err = policyrows.DeleteTx(tx, policyrows.ByUser, u.ID)
		return err
	}))
	require.Len(t, deleted, n)
	for i := 1; i < len(deleted); i++ {
		require.Less(t, deleted[i-1], deleted[i])
	}
	var left int64
	require.NoError(t, gdb.Table("asset_access_policies").Count(&left).Error)
	require.Equal(t, int64(1), left)
}
