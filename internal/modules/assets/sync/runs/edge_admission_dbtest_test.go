//go:build dbtest

package runs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestEdgeChildAdmissionAtHead30 writes real edge children after the 00030
// widening, through the repository only, so it holds for any plan layout.
func TestEdgeChildAdmissionAtHead30(t *testing.T) {
	ctx := context.Background()
	f := newExpiryFixture(t)
	head := f.openHead("network_edge/region/us-east-1/us-east-1")

	req := f.unitRequest(head, "us-east-1")
	req.ResourceType = "network_edge"
	run, err := f.repo.InsertUnit(ctx, req)
	require.NoError(t, err)
	require.NoError(t, f.gdb.Transaction(func(tx *gorm.DB) error {
		return f.repo.FinishUnitSuccessTx(ctx, tx, run.ID, run.Attempt, 3, 0)
	}))
	row := f.row(run.ID)
	require.Equal(t, "network_edge", row.ResourceType)
	require.Equal(t, "success", row.Status)
	require.EqualValues(t, 3, row.ItemsSeen)

	unplanned := f.unitRequest(head, "us-east-1")
	unplanned.ResourceType = "route"
	before := f.children(head.ID)
	_, err = f.repo.InsertUnit(ctx, unplanned)
	require.ErrorIs(t, err, ErrAdmissionRefused)
	require.Equal(t, before, f.children(head.ID))
}
