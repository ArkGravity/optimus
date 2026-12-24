//go:build dbtest

package datapolicy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// TestHandler_StrictDecoding sends raw JSON: unknown fields and non-string
// tag values are rejected with 40002 for create, update and preview, nothing
// is persisted, a failed update keeps the old scope and a rejected preview
// runs no count.
func TestHandler_StrictDecoding(t *testing.T) {
	e := newEnv(t)
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1", "eu-west-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	h := datapolicy.NewHandler(e.svc, func(context.Context, uint64) ([]string, error) {
		return []string{"system:data_policy:read", "assets:resource:read"}, nil
	})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/p", func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, e.actor) })
	g.GET("", h.HandleList())
	g.GET("/:id", h.HandleGet())
	g.POST("", h.HandleCreate())
	g.POST("/preview", h.HandlePreview())
	g.PUT("/:id", h.HandleUpdate())

	do := func(method, path, body string) (int, int, json.RawMessage) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
		return w.Code, env.Code, env.Data
	}
	countPolicies := func() int64 {
		var n int64
		require.NoError(t, e.gdb.Model(&models.AssetAccessPolicy{}).Count(&n).Error)
		return n
	}
	prefix := `{"name":"p","subject_type":"user","subject_id":` + strconv.FormatUint(alice.ID, 10) +
		`,"kind":"resource_read","account_mode":"one","cloud_account_id":` + strconv.FormatUint(acc.ID, 10) +
		`,"families":["instance"]`

	for name, body := range map[string]string{
		"region typo":      prefix + `,"region":["us-east-1"]}`,
		"null tag value":   prefix + `,"tag_exact":{"env":null}}`,
		"number tag value": prefix + `,"tag_exact":{"env":1}}`,
		"huge subject id":  `{"name":"p","subject_type":"user","subject_id":9223372036854775808,"kind":"account_action","account_mode":"all","confirm_all_accounts":true,"action":"operate"}`,
	} {
		status, code, _ := do(http.MethodPost, "/p", body)
		require.Equal(t, http.StatusBadRequest, status, name)
		require.Equal(t, 40002, code, name)
	}
	require.Zero(t, countPolicies())

	// Legitimate empty tag values are kept.
	status, _, data := do(http.MethodPost, "/p", prefix+`,"regions":["eu-west-1"],"tag_exact":{"env":""}}`)
	require.Equal(t, http.StatusOK, status, string(data))
	var created datapolicy.PolicyView
	require.NoError(t, json.Unmarshal(data, &created))
	require.Equal(t, map[string]string{"env": ""}, created.TagExact)
	path := "/p/" + strconv.FormatUint(created.ID, 10)

	// A full-replace update with a typo is rejected; the region limit stays.
	status, code, _ := do(http.MethodPut, path, prefix+`,"region":["us-east-1"]}`)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40002, code)
	status, _, data = do(http.MethodGet, path, ``)
	require.Equal(t, http.StatusOK, status)
	var kept datapolicy.PolicyView
	require.NoError(t, json.Unmarshal(data, &kept))
	require.Equal(t, []string{"eu-west-1"}, kept.Regions)
	require.Equal(t, map[string]string{"env": ""}, kept.TagExact)

	// Preview rejects the same input before counting anything.
	status, code, _ = do(http.MethodPost, "/p/preview", `{"kind":"resource_read","account_mode":"all","families":["instance"],"bogus":1}`)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40002, code)
	require.Zero(t, e.counter.calls.Load())

	// IDs beyond bigint: 40002 in queries, 40001 in paths.
	status, code, _ = do(http.MethodGet, "/p?account_id=9223372036854775808", ``)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40002, code)
	status, code, _ = do(http.MethodGet, "/p?subject_type=user&subject_id=9223372036854775808", ``)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40002, code)
	status, code, _ = do(http.MethodGet, "/p/9223372036854775808", ``)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40001, code)
}

// TestPolicyUpdateStrictFields isolates the strict decoder on update: a body
// that carries a valid expected_updated_at succeeds (baseline), and the same
// body with one field renamed to an unknown key fails with 40002 while the
// stored row and its version stay unchanged.
func TestPolicyUpdateStrictFields(t *testing.T) {
	e := newEnv(t)
	acc := dbtest.SeedCloudAccount(t, e.gdb, e.key, "acc", "us-east-1", "eu-west-1")
	alice := dbtest.SeedUser(t, e.gdb, "alice")
	h := datapolicy.NewHandler(e.svc, func(context.Context, uint64) ([]string, error) {
		return []string{"system:data_policy:read"}, nil
	})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/p", func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, e.actor) })
	g.POST("", h.HandleCreate())
	g.PUT("/:id", h.HandleUpdate())
	do := func(method, path, body string) (int, int, json.RawMessage) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
		return w.Code, env.Code, env.Data
	}
	body := func(name, regionsKey, version string) string {
		b := `{"name":"` + name + `","subject_type":"user","subject_id":` + strconv.FormatUint(alice.ID, 10) +
			`,"kind":"resource_read","account_mode":"one","cloud_account_id":` + strconv.FormatUint(acc.ID, 10) +
			`,"families":["instance"],"` + regionsKey + `":["eu-west-1"]`
		if version != "" {
			b += `,"expected_updated_at":"` + version + `"`
		}
		return b + `}`
	}
	stored := func(id uint64) models.AssetAccessPolicy {
		var p models.AssetAccessPolicy
		require.NoError(t, e.gdb.First(&p, id).Error)
		return p
	}

	status, _, data := do(http.MethodPost, "/p", body("p", "regions", ""))
	require.Equal(t, http.StatusOK, status, string(data))
	var created datapolicy.PolicyView
	require.NoError(t, json.Unmarshal(data, &created))
	path := "/p/" + strconv.FormatUint(created.ID, 10)

	// Baseline: the valid body with the opened version succeeds.
	status, code, data := do(http.MethodPut, path, body("baseline", "regions", created.UpdatedAt.Format(time.RFC3339Nano)))
	require.Equal(t, http.StatusOK, status, string(data))
	require.Zero(t, code)
	var updated datapolicy.PolicyView
	require.NoError(t, json.Unmarshal(data, &updated))
	before := stored(created.ID)
	require.Equal(t, "baseline", before.Name)

	// Only the regions key changes (to an unknown one); the version is valid.
	status, code, _ = do(http.MethodPut, path, body("renamed", "region", updated.UpdatedAt.Format(time.RFC3339Nano)))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40002, code)
	after := stored(created.ID)
	require.Equal(t, before.Name, after.Name)
	require.Equal(t, before.Regions, after.Regions)
	require.True(t, before.UpdatedAt.Equal(after.UpdatedAt), "version unchanged")
}
