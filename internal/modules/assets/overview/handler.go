package overview

import (
	"context"
	"log/slog"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
)

// overviewService is the handler's seam; *Service implements it.
type overviewService interface {
	Get(ctx context.Context, q Query, codes history.CallerCodes) (*Response, error)
}

var _ overviewService = (*Service)(nil)

// Handler serves the overview route.
type Handler struct {
	svc         overviewService
	permissions history.PermissionLookup
	logger      *slog.Logger
}

func NewHandler(svc overviewService) *Handler { return &Handler{svc: svc} }

// SetPermissionLookup wires the permission cache used to resolve the sync
// tile and item sync gates. Without it no caller sees either.
func (h *Handler) SetPermissionLookup(lookup history.PermissionLookup) { h.permissions = lookup }

// SetLogger sets the handler's logger; slog.Default() is used otherwise.
func (h *Handler) SetLogger(logger *slog.Logger) { h.logger = logger }

// Mount registers GET /overview behind assets:resource:read.
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/overview", h.Get)
}

// Get returns the asset overview.
// @Summary     Asset overview
// @Description Every tile is read in one read-only REPEATABLE READ transaction at one as_of under the caller's data scope; provider narrows every tile, and an explicit empty or unknown provider is 40002. accounts.in_read_scope counts live accounts covered by at least one read grant (action grants never count). counts holds live rows of live accounts per (family, provider, region; global rows have region ""), each family filtered by its own policy family; families outside the scope are absent. tag_gaps has one row per (family, provider) in counts; unknown and untagged are present only for supported pairs. counts and tag_gaps are arrays when counts_mode is inline and null when it is separate. sync is null unless the caller holds assets:sync:read and assets:resource:read; otherwise whole_account_accounts counts the live accounts read whole and summary covers exactly those (null when there are none). recent_changes holds the newest 10 readable changes of [as_of - 24h, as_of] and by_kind counts every readable change in that window. Deleted accounts are hidden for everyone. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       provider query string false "cloud provider (narrows every tile)" Enums(aws,aliyun,gcp)
// @Success     200 {object} response.Envelope{data=Response}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/overview [get]
func (h *Handler) Get(c *gin.Context) {
	var q Query
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	codes := history.ResolveCallerCodes(c.Request.Context(), h.permissions, h.logger,
		c.GetUint64(middleware.CtxKeyUserID), "assets.overview.permission_lookup_failed")
	resp, err := h.svc.Get(c.Request.Context(), q, codes)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, resp)
}
