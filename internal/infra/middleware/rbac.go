package middleware

import (
	"log/slog"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// RequirePermission rejects requests whose authenticated user lacks the given permission code.
// Must come AFTER JWTAuth in the middleware chain.
func RequirePermission(cache *rbac.PermissionCache, code string) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetUint64(CtxKeyUserID)
		if uid == 0 {
			response.Error(c, apperr.New(apperr.CodeTokenInvalid, "auth.unauthenticated", "authentication required"))
			c.Abort()
			return
		}
		codes, err := cache.Get(c.Request.Context(), uid)
		if err != nil {
			response.Error(c, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "permission lookup failed"))
			c.Abort()
			return
		}
		for _, p := range codes {
			if p == code {
				c.Next()
				return
			}
		}
		slog.Warn("rbac denied", "user_id", uid, "required_code", code, "path", c.Request.URL.Path)
		response.Error(c, apperr.New(apperr.CodePermissionDenied, "auth.permission_denied", "permission denied"))
		c.Abort()
	}
}

// RequireActiveUser rejects requests from users that are disabled or deleted,
// even when their JWT is still valid. Must come AFTER JWTAuth.
func RequireActiveUser(cache *rbac.PermissionCache) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetUint64(CtxKeyUserID)
		if uid == 0 {
			response.Error(c, apperr.New(apperr.CodeTokenInvalid, "auth.unauthenticated", "authentication required"))
			c.Abort()
			return
		}
		active, err := cache.Active(c.Request.Context(), uid)
		if err != nil {
			response.Error(c, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "user status lookup failed"))
			c.Abort()
			return
		}
		if !active {
			response.Error(c, apperr.New(apperr.CodeAccountDisabled, "auth.account_disabled", "account is disabled"))
			c.Abort()
			return
		}
		c.Next()
	}
}
