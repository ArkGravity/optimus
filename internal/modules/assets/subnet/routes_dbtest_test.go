//go:build dbtest

package subnet_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/config"
	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// routeEnv drives the production-mounted subnet routes (module.Wire and
// MountRoutes) with JWT auth, the active-user check and a real permission
// cache over the Task 2 world.
type routeEnv struct {
	t      *testing.T
	w      *historyworld.World
	router *gin.Engine
	signer *crypto.JWTSigner
}

func newRouteEnv(t *testing.T) *routeEnv {
	t.Helper()
	w := historyworld.Build(t)
	_, err := permissions.Register(context.Background(), w.DB, permissions.All)
	require.NoError(t, err)
	m := module.Wire(context.Background(), module.Input{DB: w.DB, Config: config.AssetsConfig{ChangeRecordsEnabled: true, ChangeRetentionDays: 180}})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	signer := crypto.NewJWTSigner("subnet-routes-test-secret-at-least-32-bytes")
	cache := rbac.NewPermissionCache(w.DB, time.Minute)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(signer), middleware.RequireActiveUser(cache)), cache)
	return &routeEnv{t: t, w: w, router: router, signer: signer}
}

// user creates an enabled user with a role holding codes and the given
// resource_read policies and returns its bearer token.
func (e *routeEnv) user(name string, codes []string, policies ...models.AssetAccessPolicy) string {
	e.t.Helper()
	gdb := e.w.DB
	u := models.User{Username: name, Email: name + "@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(e.t, gdb.Create(&u).Error)
	role := models.Role{Code: "r-" + name, Name: name}
	require.NoError(e.t, gdb.Create(&role).Error)
	require.NoError(e.t, gdb.Create(&models.UserRole{UserID: u.ID, RoleID: role.ID}).Error)
	for _, code := range codes {
		var p models.Permission
		require.NoError(e.t, gdb.Where("code = ?", code).First(&p).Error)
		require.NoError(e.t, gdb.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
	}
	for i := range policies {
		p := policies[i]
		p.Name, p.UserID, p.Kind = fmt.Sprintf("%s-%d", name, i), &u.ID, "resource_read"
		if p.Regions == nil {
			p.Regions = models.StringArray{}
		}
		p.TagPresent, p.TagExact = models.StringArray{}, datatypes.JSON(`{}`)
		require.NoError(e.t, gdb.Create(&p).Error)
	}
	token, err := e.signer.Sign(crypto.JWTClaims{UserID: u.ID}, time.Hour)
	require.NoError(e.t, err)
	return token
}

type reply struct {
	Status     int
	Body       []byte
	Code       int             `json:"code"`
	MessageKey string          `json:"message_key"`
	Data       json.RawMessage `json:"data"`
}

func (e *routeEnv) get(token, path string) reply {
	e.t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	e.router.ServeHTTP(rec, req)
	var r reply
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &r), rec.Body.String())
	r.Status, r.Body = rec.Code, rec.Body.Bytes()
	return r
}

type listData struct {
	Items []map[string]any `json:"items"`
	Total int64            `json:"total"`
}

func TestSubnetRoutes(t *testing.T) {
	e := newRouteEnv(t)
	w := e.w
	// A matched pair on A so the HTTP detail carries a parent key.
	vpcID := w.SeedFor(t, w.A.ID, assetstest.Row{Table: "aws_vpcs", NativeID: "vpc-http", Region: "eu-west-1", Raw: map[string]any{"name": "vpc-http"}})[0].ID
	matchedID := w.SeedFor(t, w.A.ID, assetstest.Row{Table: "aws_subnets", NativeID: "sn-http", Region: "eu-west-1", Raw: map[string]any{"name": "sn-http", "vpc_id": "vpc-http"}})[0].ID
	matched := keyOf("aws", "subnet", matchedID)

	families := models.StringArray{"database", "firewall", "instance", "network"}
	wholeA := models.AssetAccessPolicy{AccountMode: "one", CloudAccountID: &w.A.ID, Families: families}
	partialB := models.AssetAccessPolicy{AccountMode: "one", CloudAccountID: &w.B.ID, Families: models.StringArray{"instance"}, Regions: models.StringArray{"us-east-1"}}
	noRead := e.user("no-read", []string{permissions.PermAssetsSyncRead, permissions.PermAssetsAccountRead}, wholeA)
	reader := e.user("reader", []string{permissions.PermAssetsResourceRead}, wholeA, partialB)

	// Without assets:resource:read both routes are 403.
	for _, p := range []string{"/subnets", "/subnets/" + matched, "/subnets/1"} {
		r := e.get(noRead, p)
		require.Equal(t, http.StatusForbidden, r.Status, "%s: %s", p, r.Body)
	}

	// The list holds A's subnets only (B is instance-only), orphans included.
	var wantLive, wantAll []string
	for _, a := range worldSubnets(w) {
		if a.AccountID == w.A.ID {
			wantAll = append(wantAll, a.Key())
			if !a.Deleted {
				wantLive = append(wantLive, a.Key())
			}
		}
	}
	wantLive, wantAll = append(wantLive, matched), append(wantAll, matched)
	slices.Sort(wantLive)
	slices.Sort(wantAll)
	for q, want := range map[string][]string{"": wantLive, "?include_deleted=true": wantAll} {
		r := e.get(reader, "/subnets"+q)
		require.Equal(t, http.StatusOK, r.Status, string(r.Body))
		var d listData
		require.NoError(t, json.Unmarshal(r.Data, &d))
		got := make([]string, len(d.Items))
		for i, it := range d.Items {
			got[i] = it["asset_key"].(string)
		}
		slices.Sort(got)
		require.Equal(t, want, got, q)
		require.EqualValues(t, len(want), d.Total, q)
	}
	// Tag filters reach the shared filter.
	r := e.get(reader, "/subnets?"+url.Values{"tag_key": {"env"}, "tag_op": {"equals"}, "tag_value": {"prod"}}.Encode())
	require.Equal(t, http.StatusOK, r.Status, string(r.Body))
	var tagged listData
	require.NoError(t, json.Unmarshal(r.Data, &tagged))
	require.EqualValues(t, 2, tagged.Total, "two live tagged subnets on A")
	for _, bad := range []string{"tag_op=equals&tag_key=env", "provider=azure", "size=201", "page=0", "tag_op=like&tag_key=env", "account_id=x"} {
		r := e.get(reader, "/subnets?"+bad)
		require.Equal(t, http.StatusBadRequest, r.Status, bad)
		require.Equal(t, 40002, r.Code, bad)
	}

	// Detail: parent key, unavailable parent, numeric AWS key.
	r = e.get(reader, "/subnets/"+matched)
	require.Equal(t, http.StatusOK, r.Status, string(r.Body))
	var detail map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(r.Data, &detail))
	require.Equal(t, `{"asset_key":"`+keyOf("aws", "vpc", vpcID)+`"}`, string(detail["parent"]))
	require.Equal(t, `"`+matched+`"`, string(detail["asset_key"]))
	numeric := e.get(reader, fmt.Sprintf("/subnets/%d", matchedID))
	require.Equal(t, http.StatusOK, numeric.Status)
	require.JSONEq(t, string(r.Data), string(numeric.Data))
	orphan := w.Asset(t, w.A.ID, "web-a-subnet-1") // the world's subnets carry no vpc_id
	r = e.get(reader, "/subnets/"+orphan.Key())
	require.Equal(t, http.StatusOK, r.Status, string(r.Body))
	require.NoError(t, json.Unmarshal(r.Data, &detail))
	require.Equal(t, `{"status":"unavailable"}`, string(detail["parent"]))
	gone := w.Asset(t, w.A.ID, "web-a-subnet-gone")
	require.Equal(t, http.StatusNotFound, e.get(reader, "/subnets/"+gone.Key()).Status, "deleted without include_deleted")
	require.Equal(t, http.StatusOK, e.get(reader, "/subnets/"+gone.Key()+"?include_deleted=true").Status, "whole reader with include_deleted")

	// Hidden (B has no network grant, L is ungranted) and missing keys give
	// one byte-identical 40401 envelope.
	hidden := []string{
		w.Asset(t, w.B.ID, "db-b-subnet-2").Key(),
		w.Asset(t, w.B.ID, "web-b-subnet-1").Key(),
		w.Asset(t, w.L.ID, "web-l-subnet-1").Key(),
		fmt.Sprintf("%d", w.Asset(t, w.B.ID, "web-b-subnet-1").ID),
		"aws:subnet:922337203685477",
		"922337203685477",
	}
	var first []byte
	for _, key := range hidden {
		for _, q := range []string{"", "?include_deleted=true"} {
			r := e.get(reader, "/subnets/"+key+q)
			require.Equal(t, http.StatusNotFound, r.Status, "%s: %s", key, r.Body)
			require.Equal(t, 40401, r.Code)
			require.Equal(t, "common.not_found", r.MessageKey)
			if first == nil {
				first = r.Body
			}
			require.Equal(t, string(first), string(r.Body), key)
		}
	}
	// Malformed and wrong-family keys are 40002.
	for _, key := range []string{"aws:vpc:1", "aws:subnet:0", "0", "-1", "abc", "aws:subnet:x", "azure:subnet:1"} {
		r := e.get(reader, "/subnets/"+url.PathEscape(key))
		require.Equal(t, http.StatusBadRequest, r.Status, key)
		require.Equal(t, 40002, r.Code, key)
	}
	require.Equal(t, http.StatusBadRequest, e.get(reader, "/subnets/"+matched+"?include_deleted=maybe").Status)
}
