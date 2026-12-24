//go:build dbtest

package module

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestNotFoundContractParity: a row the caller may not see answers exactly
// like a row that does not exist (HTTP status, business code, message key and
// message) on the account detail, canonical asset keys, the numeric AWS VPC
// path and the legacy security group detail.
func TestNotFoundContractParity(t *testing.T) {
	gdb, closeDB := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(closeDB)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	key := dbtest.SeedCloudKey(t, gdb, "parity-key")
	visible := dbtest.SeedCloudAccount(t, gdb, key.ID, "parity-visible", "us-east-1")
	hidden := dbtest.SeedCloudAccount(t, gdb, key.ID, "parity-hidden", "us-east-1")
	now := time.Now().UTC()
	inst := models.AWSInstance{CloudAccountID: hidden.ID, Region: "us-east-1", InstanceID: "i-hidden", LastSeenAt: now}
	vpc := models.AWSVPC{CloudAccountID: hidden.ID, Region: "us-east-1", VPCID: "vpc-hidden", LastSeenAt: now}
	dbRow := models.AWSDatabase{CloudAccountID: hidden.ID, Region: "us-east-1", DBInstanceID: "db-hidden", LastSeenAt: now}
	sg := models.AWSSecurityGroup{CloudAccountID: hidden.ID, Region: "us-east-1", GroupID: "sg-hidden", InboundRules: datatypes.JSON(`[]`), OutboundRules: datatypes.JSON(`[]`), LastSeenAt: now}
	for _, row := range []any{&inst, &vpc, &dbRow, &sg} {
		require.NoError(t, gdb.Create(row).Error)
	}
	require.NoError(t, gdb.Create(&models.AWSSubnet{CloudAccountID: hidden.ID, Region: "us-east-1", VPCID: "vpc-hidden", SubnetID: "subnet-hidden", LastSeenAt: now}).Error)

	user := models.User{Username: "parity", Email: "parity@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(t, gdb.Create(&user).Error)
	role := models.Role{Code: "parity", Name: "parity"}
	require.NoError(t, gdb.Create(&role).Error)
	require.NoError(t, gdb.Create(&models.UserRole{UserID: user.ID, RoleID: role.ID}).Error)
	for _, code := range []string{permissions.PermAssetsAccountRead, permissions.PermAssetsResourceRead} {
		var p models.Permission
		require.NoError(t, gdb.Where("code = ?", code).First(&p).Error)
		require.NoError(t, gdb.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
	}
	// The caller reads one account whole and nothing on the other.
	require.NoError(t, gdb.Create(&models.AssetAccessPolicy{
		Name: "visible", UserID: &user.ID, Kind: "resource_read", AccountMode: "one", CloudAccountID: &visible.ID,
		Families: models.StringArray{"database", "firewall", "instance", "network"}, Regions: models.StringArray{},
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}).Error)

	signer := crypto.NewJWTSigner("parity-route-test-secret-at-least-32-bytes")
	token, err := signer.Sign(crypto.JWTClaims{UserID: user.ID}, time.Hour)
	require.NoError(t, err)
	m := Wire(context.Background(), Input{DB: gdb})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	gin.SetMode(gin.TestMode)
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(signer)), rbac.NewPermissionCache(gdb, time.Minute))
	type answer struct {
		Status     int
		Code       int    `json:"code"`
		Message    string `json:"message"`
		MessageKey string `json:"message_key"`
	}
	get := func(path string) answer {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(rec, req)
		var a answer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &a), rec.Body.String())
		a.Status = rec.Code
		return a
	}
	id := func(v uint64) string { return strconv.FormatUint(v, 10) }
	const missing = "922337203685477"

	pairs := map[string][2]string{
		"account detail":      {"/cloud-accounts/" + id(hidden.ID), "/cloud-accounts/" + missing},
		"canonical instance":  {"/instances/aws:instance:" + id(inst.ID), "/instances/aws:instance:" + missing},
		"canonical vpc":       {"/vpcs/aws:vpc:" + id(vpc.ID), "/vpcs/aws:vpc:" + missing},
		"canonical database":  {"/databases/aws:database:" + id(dbRow.ID), "/databases/aws:database:" + missing},
		"canonical firewall":  {"/firewalls/aws:firewall:" + id(sg.ID), "/firewalls/aws:firewall:" + missing},
		"canonical subnets":   {"/vpcs/aws:vpc:" + id(vpc.ID) + "/subnets", "/vpcs/aws:vpc:" + missing + "/subnets"},
		"numeric vpc":         {"/vpcs/" + id(vpc.ID), "/vpcs/" + missing},
		"numeric vpc subnets": {"/vpcs/" + id(vpc.ID) + "/subnets", "/vpcs/" + missing + "/subnets"},
		"legacy sg detail":    {"/security-groups/" + id(sg.ID), "/security-groups/" + missing},
	}
	for name, pair := range pairs {
		t.Run(name, func(t *testing.T) {
			invisible, absent := get(pair[0]), get(pair[1])
			require.Equal(t, http.StatusNotFound, absent.Status, "%+v", absent)
			require.NotZero(t, absent.Code)
			require.NotEmpty(t, absent.MessageKey)
			require.Equal(t, absent, invisible)
		})
	}
}
