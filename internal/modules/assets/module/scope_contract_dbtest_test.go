//go:build dbtest

package module

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// scopeEnv drives the production-mounted asset routes with JWT auth, the RBAC
// cache and the per-request scope middleware.
type scopeEnv struct {
	t      *testing.T
	gdb    *gorm.DB
	signer *crypto.JWTSigner
	router *gin.Engine
}

func newScopeEnv(t *testing.T) *scopeEnv {
	t.Helper()
	gdb, closeDB := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(closeDB)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	signer := crypto.NewJWTSigner("scope-contract-test-secret-at-least-32-bytes")
	m := Wire(context.Background(), Input{DB: gdb})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	gin.SetMode(gin.TestMode)
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(signer)), rbac.NewPermissionCache(gdb, time.Minute))
	return &scopeEnv{t: t, gdb: gdb, signer: signer, router: router}
}

// user creates an enabled user holding a fresh role with codes and returns
// the user ID and a bearer token.
func (e *scopeEnv) user(name string, codes ...string) (uint64, string) {
	e.t.Helper()
	u := models.User{Username: name, Email: name + "@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(e.t, e.gdb.Create(&u).Error)
	role := models.Role{Code: "r-" + name, Name: name}
	require.NoError(e.t, e.gdb.Create(&role).Error)
	require.NoError(e.t, e.gdb.Create(&models.UserRole{UserID: u.ID, RoleID: role.ID}).Error)
	for _, code := range codes {
		var p models.Permission
		require.NoError(e.t, e.gdb.Where("code = ?", code).First(&p).Error)
		require.NoError(e.t, e.gdb.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
	}
	token, err := e.signer.Sign(crypto.JWTClaims{UserID: u.ID}, time.Hour)
	require.NoError(e.t, err)
	return u.ID, token
}

// readPolicy stores a resource_read policy; account nil means all accounts.
func (e *scopeEnv) readPolicy(userID uint64, account *uint64, families []string, regions ...string) {
	e.t.Helper()
	mode := "one"
	if account == nil {
		mode = "all"
	}
	if regions == nil {
		regions = []string{}
	}
	require.NoError(e.t, e.gdb.Create(&models.AssetAccessPolicy{
		Name: "p", UserID: &userID, Kind: "resource_read", AccountMode: mode, CloudAccountID: account,
		Families: models.StringArray(families), Regions: models.StringArray(regions),
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}).Error)
}

func (e *scopeEnv) get(token, path string) (int, map[string]any) {
	e.t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	e.router.ServeHTTP(rec, req)
	var body struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Data
}

// names lists a family and returns the sorted names and the total.
func (e *scopeEnv) names(token, path string) ([]string, int) {
	e.t.Helper()
	status, data := e.get(token, path)
	require.Equal(e.t, http.StatusOK, status, path)
	out := []string{}
	for _, it := range data["items"].([]any) {
		row := it.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" {
			name, _ = row["db_instance_id"].(string)
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out, int(data["total"].(float64))
}

var allFamilyNames = []string{"database", "firewall", "instance", "network"}

// TestTwoRegionsRemainPartial: two regional grants on one account each match
// their own rows, but together they are not a whole-account read: sync runs
// stay hidden and the account detail is not found.
func TestTwoRegionsRemainPartial(t *testing.T) {
	e := newScopeEnv(t)
	key := dbtest.SeedCloudKey(t, e.gdb, "two-regions")
	acct := dbtest.SeedCloudAccount(t, e.gdb, key.ID, "two-regions", "us-east-1", "eu-west-1")
	now := time.Now().UTC()
	for _, row := range []any{
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "us-east-1", InstanceID: "i-east", Name: "east", LastSeenAt: now},
		&models.AWSInstance{CloudAccountID: acct.ID, Region: "eu-west-1", InstanceID: "i-west", Name: "west", LastSeenAt: now},
		&models.AWSDatabase{CloudAccountID: acct.ID, Region: "us-east-1", DBInstanceID: "db-east", LastSeenAt: now},
		&models.AWSDatabase{CloudAccountID: acct.ID, Region: "eu-west-1", DBInstanceID: "db-west", LastSeenAt: now},
		&models.AssetsSyncRun{CloudAccountID: acct.ID, Provider: "aws", LocationType: "region", Location: "us-east-1", ScopeRevision: 1, Region: "us-east-1", ResourceType: "instance", Status: "succeeded", Trigger: "manual", StartedAt: now},
	} {
		require.NoError(t, e.gdb.Create(row).Error)
	}
	uid, token := e.user("two-regions", permissions.PermAssetsResourceRead, permissions.PermAssetsAccountRead, permissions.PermAssetsSyncRead)
	e.readPolicy(uid, &acct.ID, []string{"database", "instance"}, "us-east-1")
	e.readPolicy(uid, &acct.ID, []string{"database", "instance"}, "eu-west-1")

	names, total := e.names(token, "/instances")
	require.Equal(t, []string{"east", "west"}, names)
	require.Equal(t, 2, total)
	names, total = e.names(token, "/databases")
	require.Equal(t, []string{"db-east", "db-west"}, names)
	require.Equal(t, 2, total)

	_, total = e.names(token, "/sync-runs")
	require.Zero(t, total, "two regional grants are not a whole-account read")
	status, _ := e.get(token, "/cloud-accounts/"+uintStr(acct.ID))
	require.Equal(t, http.StatusNotFound, status)
	status, data := e.get(token, "/cloud-accounts")
	require.Equal(t, http.StatusOK, status)
	items := data["items"].([]any)
	require.Len(t, items, 1)
	require.Equal(t, true, items[0].(map[string]any)["limited"])
}

// TestAllAccountsFutureAccount: an all-accounts policy covers an account
// created after the policy on the very next request; a one-account policy
// does not.
func TestAllAccountsFutureAccount(t *testing.T) {
	e := newScopeEnv(t)
	key := dbtest.SeedCloudKey(t, e.gdb, "future")
	first := dbtest.SeedCloudAccount(t, e.gdb, key.ID, "first", "us-east-1")
	now := time.Now().UTC()
	require.NoError(t, e.gdb.Create(&models.AWSInstance{CloudAccountID: first.ID, Region: "us-east-1", InstanceID: "i-first", Name: "first", LastSeenAt: now}).Error)
	allUID, allToken := e.user("all-accounts", permissions.PermAssetsResourceRead, permissions.PermAssetsAccountRead)
	oneUID, oneToken := e.user("one-account", permissions.PermAssetsResourceRead, permissions.PermAssetsAccountRead)
	e.readPolicy(allUID, nil, allFamilyNames)
	e.readPolicy(oneUID, &first.ID, allFamilyNames)

	names, _ := e.names(allToken, "/instances")
	require.Equal(t, []string{"first"}, names)
	names, _ = e.names(oneToken, "/instances")
	require.Equal(t, []string{"first"}, names)

	later := dbtest.SeedCloudAccount(t, e.gdb, key.ID, "later", "us-east-1")
	require.NoError(t, e.gdb.Create(&models.AWSInstance{CloudAccountID: later.ID, Region: "us-east-1", InstanceID: "i-later", Name: "later", LastSeenAt: now}).Error)

	names, total := e.names(allToken, "/instances")
	require.Equal(t, []string{"first", "later"}, names)
	require.Equal(t, 2, total)
	status, data := e.get(allToken, "/cloud-accounts/"+uintStr(later.ID))
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "later", data["name"])

	names, total = e.names(oneToken, "/instances")
	require.Equal(t, []string{"first"}, names)
	require.Equal(t, 1, total)
	status, _ = e.get(oneToken, "/cloud-accounts/"+uintStr(later.ID))
	require.Equal(t, http.StatusNotFound, status)
}

func uintStr(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
