//go:build dbtest

package module

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	asseterrs "github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// Manual busy, disabled and unavailable requests answer from the handler and
// never create a round: no assets_sync_runs row is written by the real engine.
func TestManualDuplicateCreatesNoRound(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(teardown)
	key := dbtest.SeedCloudKey(t, gdb, "manual-dup-key")
	row := dbtest.SeedCloudAccount(t, gdb, key.ID, "manual-dup-account", "us-east-1")
	engine := assetsync.NewProviderEngine(gdb, runs.NewRepo(gdb), nil, nil, 0, 0)

	wholeRead := scope.Grants{
		Read:    []scope.ReadGrant{{AccountID: row.ID, Families: []scope.Family{scope.FamilyDatabase, scope.FamilyFirewall, scope.FamilyInstance, scope.FamilyNetwork}}},
		Actions: []scope.ActionGrant{{AccountID: row.ID, Action: scope.ActionOperate}},
	}
	operate := scope.Grants{Actions: []scope.ActionGrant{{AccountID: row.ID, Action: scope.ActionOperate}}}
	disabled := &account.Detail{Summary: account.Summary{Enabled: false}}
	cases := map[string]struct {
		grants scope.Grants
		detail *account.Detail
		busy   bool
		status int
		code   apperr.Code
	}{
		"busy":        {wholeRead, enabledAccount("us-east-1"), true, http.StatusConflict, asseterrs.CodeAssetsSyncBusy},
		"disabled":    {wholeRead, disabled, false, http.StatusUnprocessableEntity, asseterrs.CodeAssetsCloudAccountDisabled},
		"unavailable": {operate, disabled, false, http.StatusConflict, asseterrs.CodeAssetsSyncUnavailable},
		// Busy without detail access gets the same neutral answer.
		"busy unavailable": {operate, enabledAccount("us-east-1"), true, http.StatusConflict, asseterrs.CodeAssetsSyncUnavailable},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.busy {
				require.True(t, engine.TryLock(row.ID))
				defer engine.Unlock(row.ID)
			}
			svc := &fakeAccountSyncService{detail: tc.detail}
			c, rec, cancel := testContext(t)
			defer cancel()
			c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), tc.grants))
			newManualSyncTrigger(context.Background(), svc, engine, nil, &workerGroup{}, assetsync.DefaultAccountTimeout)(c, row.ID)
			var env response.Envelope
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Equal(t, int(tc.code), env.Code)
			require.Zero(t, svc.auditCalls)
			var n int64
			require.NoError(t, gdb.Model(&models.AssetsSyncRun{}).Count(&n).Error)
			require.Zero(t, n, "no round is created")
		})
	}
}
