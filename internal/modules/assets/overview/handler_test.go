package overview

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
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// recordingService is a fake overviewService that records the codes and
// queries it received.
type recordingService struct {
	codes   []history.CallerCodes
	queries []Query
}

func (s *recordingService) Get(_ context.Context, q Query, codes history.CallerCodes) (*Response, error) {
	s.codes = append(s.codes, codes)
	s.queries = append(s.queries, q)
	return &Response{CountsMode: "inline", Counts: []CountRow{}, TagGaps: []TagGapRow{}}, nil
}

// recordingLog keeps every log record with its attributes.
type recordingLog struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recordingLog) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingLog) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *recordingLog) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingLog) WithGroup(string) slog.Handler      { return h }

// overviewRouter mounts h behind a stand-in for JWT auth and the scope
// middleware (user 5) and returns the codes the mount asked for.
func overviewRouter(h *Handler) (*gin.Engine, *[]string) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1/assets", func(c *gin.Context) {
		c.Set(middleware.CtxKeyUserID, uint64(5))
		c.Request = c.Request.WithContext(scope.WithGrants(c.Request.Context(), wholeGrants(7)))
		c.Next()
	})
	var required []string
	h.Mount(group, func(code string) gin.HandlerFunc {
		required = append(required, code)
		return func(c *gin.Context) { c.Next() }
	})
	return router, &required
}

func serveOverview(t *testing.T, router *gin.Engine, path string) (int, int) {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	return rec.Code, env.Code
}

// TestOverviewHandlerCodes checks how the handler resolves the caller's
// codes. A caller holding only assets:sync:read never reaches the handler:
// the route answers 403, which TestOverviewRouteProviderBinding covers.
func TestOverviewHandlerCodes(t *testing.T) {
	svc := &recordingService{}
	h := NewHandler(svc)
	logs := &recordingLog{}
	h.SetLogger(slog.New(logs))
	router, required := overviewRouter(h)
	require.Equal(t, []string{permissions.PermAssetsResourceRead}, *required)

	cases := []struct {
		name   string
		lookup history.PermissionLookup
		want   history.CallerCodes
	}{
		{"resource read only", func(context.Context, uint64) ([]string, error) {
			return []string{permissions.PermAssetsResourceRead}, nil
		}, history.CallerCodes{ResourceRead: true}},
		{"both codes", func(context.Context, uint64) ([]string, error) {
			return []string{permissions.PermAssetsSyncRead, permissions.PermAssetsResourceRead}, nil
		}, history.CallerCodes{SyncRead: true, ResourceRead: true}},
		{"failed lookup", func(_ context.Context, userID uint64) ([]string, error) {
			require.EqualValues(t, 5, userID)
			return []string{permissions.PermAssetsSyncRead, permissions.PermAssetsResourceRead}, errors.New("permission cache down: secret detail")
		}, history.CallerCodes{}},
	}
	for i, c := range cases {
		h.SetPermissionLookup(c.lookup)
		status, code := serveOverview(t, router, "/api/v1/assets/overview?provider=gcp")
		require.Equal(t, http.StatusOK, status, c.name)
		require.Zero(t, code, c.name)
		require.Len(t, svc.codes, i+1, c.name)
		require.Equal(t, c.want, svc.codes[i], c.name)
		require.Equal(t, "gcp", *svc.queries[i].Provider, c.name)
	}

	logs.mu.Lock()
	defer logs.mu.Unlock()
	require.Len(t, logs.records, 1, "only the failed lookup logs")
	r := logs.records[0]
	require.Equal(t, slog.LevelWarn, r.Level)
	require.Equal(t, "assets.overview.permission_lookup_failed", r.Message)
	r.Attrs(func(a slog.Attr) bool {
		require.NotContains(t, a.Value.String(), "secret detail", "the error text is never logged")
		return true
	})
}

func TestOverviewHandlerBindsAbsentProvider(t *testing.T) {
	svc := &recordingService{}
	router, _ := overviewRouter(NewHandler(svc))
	status, _ := serveOverview(t, router, "/api/v1/assets/overview")
	require.Equal(t, http.StatusOK, status)
	require.Nil(t, svc.queries[0].Provider, "an absent provider binds as nil")
	require.Equal(t, history.CallerCodes{}, svc.codes[0], "without a lookup the caller holds no codes")

	status, _ = serveOverview(t, router, "/api/v1/assets/overview?provider=")
	require.Equal(t, http.StatusOK, status, "the fake service accepts it; the real one refuses")
	require.NotNil(t, svc.queries[1].Provider, "an explicit empty provider binds as a non-nil pointer")
	require.Empty(t, *svc.queries[1].Provider)
}
