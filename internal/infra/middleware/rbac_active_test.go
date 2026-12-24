package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

func TestRequireActiveUser_AnonymousAndLookupError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// An unreachable database makes every lookup fail without needing Docker.
	gdb, err := gorm.Open(postgres.Open("host=127.0.0.1 port=1 user=x dbname=x sslmode=disable connect_timeout=1"),
		&gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	cache := rbac.NewPermissionCache(gdb, time.Minute)
	for name, tc := range map[string]struct {
		uid  uint64
		want int
		code string
	}{
		"anonymous":    {0, http.StatusUnauthorized, ""},
		"lookup error": {5, http.StatusInternalServerError, `"code":10001`},
	} {
		t.Run(name, func(t *testing.T) {
			r := gin.New()
			r.Use(func(c *gin.Context) {
				if tc.uid != 0 {
					c.Set(middleware.CtxKeyUserID, tc.uid)
				}
				c.Next()
			})
			r.GET("/u", middleware.RequireActiveUser(cache), func(c *gin.Context) { c.Status(200) })
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/u", nil))
			require.Equal(t, tc.want, rec.Code)
			require.Contains(t, rec.Body.String(), tc.code)
		})
	}
}
