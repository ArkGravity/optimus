package runs

import (
	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
)

type Handler struct{ svc *Service }

func NewHandler(service *Service) *Handler { return &Handler{svc: service} }

func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(code string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsSyncRead))
	read = read.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/sync-runs", h.List)
}

// List returns a page of asset synchronization runs.
// @Summary  List sync runs
// @Description Lists only runs of accounts the caller reads whole (every family, region, name and tag); runs of soft-deleted accounts are never listed.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    account_id    query int    false "filter by cloud account"
// @Param    provider      query string false "aws|aliyun|gcp"
// @Param    location_type query string false "global|region|zone"
// @Param    location      query string false "exact collection location"
// @Param    resource_type query string false "instance|network|database|security_group|subnet|firewall|planning"
// @Param    status        query string false "running|success|failed|skipped"
// @Param    started_after query string false "inclusive RFC3339 lower bound"
// @Param    page          query int    false "page" default(1)
// @Param    size          query int    false "page size" default(20) maximum(200)
// @Success  200 {object} response.Envelope{data=ListResponse}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/sync-runs [get]
func (h *Handler) List(c *gin.Context) {
	var query ListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	result, err := h.svc.List(c.Request.Context(), query)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}
