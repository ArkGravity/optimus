//go:build dbtest

package integration_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

func TestAssetsScopeSummaryHTTP(t *testing.T) {
	r, gdb := setupServer(t)
	adminToken := login(t, r, "admin", "S3cret-Pass!")

	// The seeded admin holds the initial policies.
	rec := assetsRequest(t, r, adminToken, http.MethodGet, "/api/v1/assets/scope", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, map[string]any{
		"has_read_grant": true, "families": []any{"database", "firewall", "instance", "network"}, "can_create_account": true,
	}, bodyMap(t, rec)["data"])

	// An active user with no role and no function codes still reads its summary.
	hash, err := crypto.HashPassword("Plain-Pass!", 4)
	require.NoError(t, err)
	user := models.User{Username: "scope-plain", Email: "scope-plain@example.com", PasswordHash: hash, Status: "enabled"}
	require.NoError(t, gdb.Create(&user).Error)
	token := login(t, r, user.Username, "Plain-Pass!")
	summary := func() map[string]any {
		t.Helper()
		rec := assetsRequest(t, r, token, http.MethodGet, "/api/v1/assets/scope", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return bodyMap(t, rec)["data"].(map[string]any)
	}
	require.Equal(t, map[string]any{"has_read_grant": false, "families": []any{}, "can_create_account": false}, summary())

	key := dbtest.SeedCloudKey(t, gdb, "scope-summary")
	account := dbtest.SeedCloudAccount(t, gdb, key.ID, "scope-summary", "us-east-1")
	policy := models.AssetAccessPolicy{
		Name: "scope summary instance", UserID: &user.ID, Kind: "resource_read", AccountMode: "one",
		CloudAccountID: &account.ID, Families: models.StringArray{"instance"},
		Regions: models.StringArray{}, TagPresent: models.StringArray{}, TagExact: datatypes.JSON("{}"),
	}
	require.NoError(t, gdb.Create(&policy).Error)
	require.Equal(t, map[string]any{"has_read_grant": true, "families": []any{"instance"}, "can_create_account": false}, summary())

	// Revoking the grant takes effect on the very next request.
	require.NoError(t, gdb.Delete(&policy).Error)
	require.Equal(t, map[string]any{"has_read_grant": false, "families": []any{}, "can_create_account": false}, summary())

	// Disabling the user rejects the still-valid token.
	rec = assetsRequest(t, r, adminToken, http.MethodPut, fmt.Sprintf("/api/v1/users/%d/status", user.ID), map[string]any{"status": "disabled"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = assetsRequest(t, r, token, http.MethodGet, "/api/v1/assets/scope", nil)
	require.EqualValues(t, apperr.CodeAccountDisabled, bodyMap(t, rec)["code"])
}
