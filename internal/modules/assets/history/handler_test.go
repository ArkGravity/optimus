package history

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// recordingHandler keeps every log record with its attributes.
type recordingHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

// handlerRouter mounts h behind a stand-in for JWT auth and the scope
// middleware: user 5, whole-account grant on account 7. It returns the
// permission codes the mount asked for.
func handlerRouter(h *Handler) (*gin.Engine, *[]string) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1/assets", func(c *gin.Context) {
		c.Set(middleware.CtxKeyUserID, uint64(5))
		c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), wholeAccount(7)))
		c.Next()
	})
	var required []string
	h.Mount(group, func(code string) gin.HandlerFunc {
		required = append(required, code)
		return func(c *gin.Context) { c.Next() }
	})
	return router, &required
}

func serve(t *testing.T, router *gin.Engine, path string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	if rec.Code == http.StatusOK {
		require.Zero(t, env.Code)
	} else {
		env.Data = map[string]any{"code": float64(env.Code)}
	}
	return rec.Code, env.Data
}

func TestHandlerOptionalLookup(t *testing.T) {
	fake := &fakeReader{asOf: testAsOf, page: ChangePage{Rows: []ChangeRow{syncRow(1, 7, "aws", "instance")}}}
	h := NewHandler(NewService(fake, FactsConfig{}))
	logs := &recordingHandler{}
	h.SetLogger(slog.New(logs))
	calls := 0
	h.SetPermissionLookup(func(_ context.Context, userID uint64) ([]string, error) {
		calls++
		require.EqualValues(t, 5, userID)
		return nil, errors.New("permission cache down: secret detail")
	})
	router, required := handlerRouter(h)
	require.NotEmpty(t, *required)
	for _, code := range *required {
		require.Equal(t, permissions.PermAssetsResourceRead, code)
	}

	status, data := serve(t, router, "/api/v1/assets/changes")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 1, calls, "one lookup per request")
	item := data["items"].([]any)[0].(map[string]any)
	require.Contains(t, item, "sync")
	require.Nil(t, item["sync"], "a failed lookup holds no codes")

	status, _ = serve(t, router, "/api/v1/assets/instances/aws:instance:42/changes")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 2, calls)
	require.Equal(t, []CallerCodes{{}}, fake.codes, "the timeline gets CallerCodes{}")

	logs.mu.Lock()
	require.Len(t, logs.records, 2)
	for _, r := range logs.records {
		require.Equal(t, slog.LevelWarn, r.Level)
		require.Equal(t, "assets.history.permission_lookup_failed", r.Message)
		r.Attrs(func(a slog.Attr) bool {
			require.NotContains(t, a.Value.String(), "secret detail", "the error text is never logged")
			return true
		})
	}
	logs.mu.Unlock()

	// Control: a working lookup with both codes keeps sync.
	h.SetPermissionLookup(func(context.Context, uint64) ([]string, error) {
		calls++
		return []string{permissions.PermAssetsSyncRead, permissions.PermAssetsResourceRead}, nil
	})
	status, data = serve(t, router, "/api/v1/assets/changes")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 3, calls)
	require.NotNil(t, data["items"].([]any)[0].(map[string]any)["sync"])
	status, _ = serve(t, router, "/api/v1/assets/databases/aws:database:42/changes")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, CallerCodes{SyncRead: true, ResourceRead: true}, fake.codes[1])

	// Without any lookup the caller holds no codes and nothing is logged.
	h.SetPermissionLookup(nil)
	status, data = serve(t, router, "/api/v1/assets/changes")
	require.Equal(t, http.StatusOK, status)
	require.Nil(t, data["items"].([]any)[0].(map[string]any)["sync"])
	require.Len(t, logs.records, 2)
}

func TestHandlerRoutesFamilies(t *testing.T) {
	fake := &fakeReader{asOf: testAsOf}
	router, _ := handlerRouter(NewHandler(NewService(fake, FactsConfig{})))
	for path, want := range map[string]string{
		"/instances/1/changes":              "instance/1",
		"/vpcs/aws:vpc:2/changes":           "vpc/aws:vpc:2",
		"/subnets/aliyun:subnet:3/changes":  "subnet/aliyun:subnet:3",
		"/firewalls/gcp:firewall:4/changes": "firewall/gcp:firewall:4",
		"/databases/5/changes":              "database/5",
	} {
		fake.keys = nil
		status, _ := serve(t, router, "/api/v1/assets"+path)
		require.Equal(t, http.StatusOK, status, path)
		require.Equal(t, []string{want}, fake.keys, path)
	}
}

func TestHandlerBindsExplicitEmptyValues(t *testing.T) {
	// Gin binds ?region= as a non-nil pointer to "", which the parse refuses.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/x?region=&size=", nil)
	var q ListQuery
	require.NoError(t, c.ShouldBindQuery(&q))
	require.NotNil(t, q.Region)
	require.Empty(t, *q.Region)
	require.NotNil(t, q.Size)
	require.Nil(t, q.Kind)

	fake := &fakeReader{asOf: testAsOf}
	router, _ := handlerRouter(NewHandler(NewService(fake, FactsConfig{})))
	for _, path := range []string{"/changes?region=", "/changes?kind=", "/changes?size=", "/changes?account_id=", "/vpcs/1/changes?size=", "/vpcs/1/changes?cursor="} {
		status, data := serve(t, router, "/api/v1/assets"+path)
		require.Equal(t, http.StatusBadRequest, status, path)
		require.EqualValues(t, 40002, data["code"], path)
	}
	require.Zero(t, fake.readTx)
}
