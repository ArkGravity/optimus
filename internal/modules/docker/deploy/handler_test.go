package deploy_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/docker/deploy"
)

func TestHandler_RejectsBadInputBeforeRunner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := deploy.NewHandler(nil)
	r := gin.New()
	r.GET("/apps/:id/deployments", h.HandleList())
	r.GET("/apps/:id/deployments/:depId", h.HandleGet())
	r.POST("/apps/:id/deployments", h.HandleCreate())
	r.DELETE("/apps/:id", h.HandleDeleteApp())

	cases := []struct {
		method, path, body string
		status, code       int
	}{
		{http.MethodGet, "/apps/x/deployments", "", http.StatusBadRequest, 40001},
		{http.MethodGet, "/apps/1/deployments/0", "", http.StatusBadRequest, 40001},
		{http.MethodPost, "/apps/1/deployments", `{"action":"restart"}`, http.StatusBadRequest, 40002},
		{http.MethodPost, "/apps/1/deployments", `{"action":"up","commit_sha":"main"}`, http.StatusBadRequest, 40002},
		{http.MethodDelete, "/apps/1?mode=nuke", "", http.StatusBadRequest, 40002},
		{http.MethodDelete, "/apps/0", "", http.StatusBadRequest, 40001},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, tc.path)
		var env struct {
			Code int `json:"code"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		require.Equal(t, tc.code, env.Code, tc.path)
	}
}
