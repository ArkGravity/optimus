//go:build dbtest

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// TestDataPolicyRoutes_Gates drives the production-mounted routes
// (mountDataPolicyRoutes with the shared permission cache).
func TestDataPolicyRoutes_Gates(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	reader := userWithCodes(t, gdb, "reader", "system:data_policy:read")
	writer := userWithCodes(t, gdb, "writer", "system:data_policy:write")
	directory := userWithCodes(t, gdb, "directory", "system:data_policy:read", "system:user:read", "system:role:read")
	admin := userWithCodes(t, gdb, "admin", "system:data_policy:read", "system:data_policy:write", "system:data_policy:delete")
	key := &models.CredentialCloudKey{Name: "k", Provider: "aws", AccessKeyIDEnc: []byte("a"), SecretAccessKeyEnc: []byte("s")}
	require.NoError(t, gdb.Create(key).Error)
	acc := &models.CloudAccount{Name: "acc", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: models.StringArray{"us-east-1"}, Enabled: true}
	require.NoError(t, gdb.Create(acc).Error)

	cache := rbac.NewPermissionCache(gdb, time.Minute)
	svc := datapolicy.NewService(datapolicy.NewRepo(gdb), account.NewRepo(gdb), scope.NewResolver(gdb), query.NewRepo(gdb), audit.NewRecorder(gdb))
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	mountDataPolicyRoutes(protected, datapolicy.NewHandler(svc, cache.Get), cache)

	do := func(uid uint64, method, path, body string) (int, int, json.RawMessage) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		return w.Code, env.Code, env.Data
	}
	const base = "/api/v1/system/data-policies"
	body := `{"name":"p","subject_type":"user","subject_id":` + strconv.FormatUint(reader, 10) +
		`,"kind":"resource_read","account_mode":"one","cloud_account_id":` + strconv.FormatUint(acc.ID, 10) +
		`,"families":["instance"]}`

	// Write-only: create returns {id}; reads are forbidden.
	status, _, data := do(writer, http.MethodPost, base, body)
	require.Equal(t, http.StatusOK, status)
	var idOnly map[string]any
	require.NoError(t, json.Unmarshal(data, &idOnly))
	require.Len(t, idOnly, 1)
	id := strconv.FormatUint(uint64(idOnly["id"].(float64)), 10)
	status, _, _ = do(writer, http.MethodGet, base+"/"+id, ``)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = do(writer, http.MethodPost, base+"/preview", `{"kind":"resource_read","account_mode":"all","families":["instance"]}`)
	require.Equal(t, http.StatusOK, status)

	// Read-only: cannot write or preview; static routes do not hit /:id.
	status, _, _ = do(reader, http.MethodPost, base, body)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = do(reader, http.MethodPost, base+"/preview", `{}`)
	require.Equal(t, http.StatusForbidden, status)
	status, _, data = do(reader, http.MethodGet, base+"/options/accounts", ``)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, string(data), `"enabled_regions":["us-east-1"]`)
	// User and role subjects are directory reads with their own codes.
	status, code, _ := do(reader, http.MethodGet, base+"/options/subjects?type=user&q=read", ``)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, 40302, code)
	status, code, _ = do(reader, http.MethodGet, base+"/options/subjects?type=role", ``)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, 40302, code)
	status, _, data = do(reader, http.MethodGet, base+"/options/subjects?type=group", ``)
	require.Equal(t, http.StatusOK, status)
	require.JSONEq(t, `[]`, string(data))
	status, _, data = do(directory, http.MethodGet, base+"/options/subjects?type=user&q=read", ``)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, string(data), `"name":"reader"`)
	status, _, data = do(directory, http.MethodGet, base+"/options/subjects?type=role&q=r-reader", ``)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, string(data), `"name":"reader"`)
	status, _, data = do(reader, http.MethodGet, base+"/effective?user_id="+strconv.FormatUint(reader, 10), ``)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, string(data), `"source":"direct"`)
	status, _, data = do(reader, http.MethodGet, base+"?subject_type=user&subject_id="+strconv.FormatUint(reader, 10), ``)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, string(data), `"id":`+id)

	// Invalid subject is 422 / 46102; delete needs its own permission.
	status, code, _ = do(admin, http.MethodPost, base, `{"name":"p","subject_type":"group","subject_id":999,"kind":"account_action","account_mode":"all","confirm_all_accounts":true,"action":"operate"}`)
	require.Equal(t, http.StatusUnprocessableEntity, status)
	require.Equal(t, 46102, code)
	status, _, _ = do(writer, http.MethodDelete, base+"/"+id, ``)
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = do(admin, http.MethodDelete, base+"/"+id, ``)
	require.Equal(t, http.StatusOK, status)
}

// TestDataPolicyRoutes_PreviewNeedsAssetRead: two editors hold the same
// non-empty data policy; only the one with assets:resource:read sees counts.
func TestDataPolicyRoutes_PreviewNeedsAssetRead(t *testing.T) {
	goose.SetBaseFS(nil)
	gdb, td := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(td)
	_, err := permissions.Register(context.Background(), gdb, permissions.All)
	require.NoError(t, err)
	withRead := userWithCodes(t, gdb, "with-read", "system:data_policy:write", "assets:resource:read")
	withoutRead := userWithCodes(t, gdb, "without-read", "system:data_policy:write")
	key := &models.CredentialCloudKey{Name: "k", Provider: "aws", AccessKeyIDEnc: []byte("a"), SecretAccessKeyEnc: []byte("s")}
	require.NoError(t, gdb.Create(key).Error)
	acc := &models.CloudAccount{Name: "acc", Provider: "aws", CloudKeyID: key.ID, EnabledRegions: models.StringArray{"us-east-1"}, Enabled: true}
	require.NoError(t, gdb.Create(acc).Error)
	require.NoError(t, gdb.Create(&models.AWSInstance{CloudAccountID: acc.ID, Region: "us-east-1", InstanceID: "i-1", LastSeenAt: time.Now()}).Error)

	cache := rbac.NewPermissionCache(gdb, time.Minute)
	svc := datapolicy.NewService(datapolicy.NewRepo(gdb), account.NewRepo(gdb), scope.NewResolver(gdb), query.NewRepo(gdb), audit.NewRecorder(gdb))
	for _, uid := range []uint64{withRead, withoutRead} {
		_, err := svc.Create(context.Background(), 0, "", "", datapolicy.PolicyInput{
			Name: "p", SubjectType: "user", SubjectID: uid, Kind: "resource_read",
			AccountMode: "one", CloudAccountID: &acc.ID, Families: []string{"instance"},
		})
		require.NoError(t, err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", func(c *gin.Context) {
		uid, _ := strconv.ParseUint(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(middleware.CtxKeyUserID, uid)
	})
	mountDataPolicyRoutes(protected, datapolicy.NewHandler(svc, cache.Get), cache)

	preview := func(uid uint64) datapolicy.PreviewResult {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/system/data-policies/preview",
			bytes.NewBufferString(`{"kind":"resource_read","account_mode":"all","families":["instance"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-User", strconv.FormatUint(uid, 10))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var env struct {
			Data datapolicy.PreviewResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		return env.Data
	}
	got := preview(withRead)
	require.NotNil(t, got.Counts.Instance)
	require.Equal(t, int64(1), *got.Counts.Instance)
	got = preview(withoutRead)
	require.NotNil(t, got.Counts.Instance)
	require.Zero(t, *got.Counts.Instance)
}
