//go:build dbtest

package usergroup_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/modules/usergroup"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

type envelope struct {
	Code       int             `json:"code"`
	Data       json.RawMessage `json:"data"`
	MessageKey string          `json:"message_key"`
}

func TestHandler_UserGroupRoutes(t *testing.T) {
	svc, gdb, actor := newSvc(t)
	member := dbtest.SeedUser(t, gdb, "frank")
	// Member additions need system:user:read (see the route tests).
	h := usergroup.NewHandler(svc, func(context.Context, uint64) ([]string, error) {
		return []string{"system:user_group:read", "system:user:read"}, nil
	})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/system/user-groups", func(c *gin.Context) { c.Set(middleware.CtxKeyUserID, actor) })
	g.GET("", h.HandleList())
	g.GET("/:id", h.HandleGet())
	g.POST("", h.HandleCreate())
	g.PUT("/:id", h.HandleUpdate())
	g.PUT("/:id/members", h.HandleSetMembers())
	g.DELETE("/:id", h.HandleDelete())

	do := func(method, path, body string) (int, envelope) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env envelope
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
		return w.Code, env
	}

	status, env := do(http.MethodPost, "/system/user-groups", `{"code":"x"}`)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, 40002, env.Code)

	status, env = do(http.MethodPost, "/system/user-groups", `{"code":"dba","name":"DBA"}`)
	require.Equal(t, http.StatusOK, status)
	var d usergroup.Detail
	require.NoError(t, json.Unmarshal(env.Data, &d))
	base := "/system/user-groups/" + strconv.FormatUint(d.ID, 10)

	status, env = do(http.MethodPost, "/system/user-groups", `{"code":"dba","name":"again"}`)
	require.Equal(t, http.StatusConflict, status)
	require.Equal(t, 46001, env.Code)
	require.Equal(t, "user_group.exists", env.MessageKey)

	status, _ = do(http.MethodPut, base+"/members", `{}`)
	require.Equal(t, http.StatusBadRequest, status)
	status, env = do(http.MethodPut, base+"/members", `{"user_ids":[`+strconv.FormatUint(member.ID, 10)+`]}`)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &d))
	require.Equal(t, []usergroup.Member{{ID: member.ID, Username: "frank"}}, d.Members)

	status, env = do(http.MethodGet, "/system/user-groups", ``)
	require.Equal(t, http.StatusOK, status)
	var list []usergroup.Summary
	require.NoError(t, json.Unmarshal(env.Data, &list))
	require.Len(t, list, 1)
	require.Equal(t, int64(1), list[0].MemberCount)

	status, _ = do(http.MethodGet, "/system/user-groups/abc", ``)
	require.Equal(t, http.StatusBadRequest, status)
	status, _ = do(http.MethodDelete, base, ``)
	require.Equal(t, http.StatusOK, status)
	status, _ = do(http.MethodGet, base, ``)
	require.Equal(t, http.StatusNotFound, status)
	status, _ = do(http.MethodPut, base, `{"name":"y"}`)
	require.Equal(t, http.StatusNotFound, status)
}
