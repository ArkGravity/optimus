package database

import (
	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
)

type Handler struct{ svc *Service }

func NewHandler(service *Service) *Handler { return &Handler{svc: service} }

func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(code string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/databases", h.List)
	read.GET("/databases/:asset_key", h.Get)
}

// List returns a page of discovered databases.
// @Summary  List databases
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    provider        query string false "cloud provider" Enums(aws,aliyun,gcp)
// @Param    project_id      query string false "GCP project"
// @Param    zone            query string false "zone"
// @Param    account_id      query int    false "filter by cloud account"
// @Param    region          query string false "filter by region"
// @Param    engine          query string false "filter by database engine"
// @Param    status          query string false "filter by database status"
// @Param    tag_key         query string false "tag key"
// @Param    tag_op          query string false "tag operator; absent keeps legacy matching (empty value tests key existence). empty and missing match only rows whose tags were observed" Enums(exists,equals,empty,missing)
// @Param    tag_value       query string false "tag value (requires tag_key; required by equals, refused by exists, empty and missing)"
// @Param    q               query string false "search database ID or endpoint"
// @Param    include_deleted query bool   false "include soft-deleted databases"
// @Param    related_to      query string false "drill-down source asset key (canonical, or a legacy AWS row ID); requires relation"
// @Param    relation        query string false "drill-down relationship group of the source; requires related_to. Lists the live readable members only (include_deleted is ignored); a hidden, deleted or absent source gives an empty page" Enums(R5.rev,R6.rev,R7.rev)
// @Param    page            query int    false "page" default(1)
// @Param    size            query int    false "page size" default(20) maximum(200)
// @Success  200 {object} response.Envelope{data=ListResponse}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/databases [get]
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

// Get returns a discovered database snapshot by canonical key or legacy AWS ID.
// @Summary  Get database
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    asset_key path string true "Canonical asset key or legacy AWS row ID"
// @Param    include_deleted query bool false "include a soft-deleted snapshot" default(false)
// @Success  200 {object} response.Envelope{data=Summary}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/databases/{asset_key} [get]
func (h *Handler) Get(c *gin.Context) {
	var input struct {
		IncludeDeleted bool `form:"include_deleted"`
	}
	if err := c.ShouldBindQuery(&input); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	result, err := h.svc.FindByKey(c.Request.Context(), c.Param("asset_key"), input.IncludeDeleted)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}
