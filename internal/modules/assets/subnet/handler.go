package subnet

import (
	"github.com/gin-gonic/gin"

	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/vpc"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Mount registers the read-only subnet routes in a nested resource-read
// group. The subnet timeline (/subnets/:asset_key/changes) is mounted by the
// history handler. No route writes audit rows.
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(code string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/subnets", h.List)
	read.GET("/subnets/:asset_key", h.Get)
}

// List returns a page of subnets, orphaned subnets included.
// @Summary     List subnets
// @Description Standalone subnet list under the network data scope. Unlike the nested VPC subnet list it includes subnets whose parent VPC is absent, deleted or hidden, and it accepts the tag filters. project_id filters only accounts the caller reads in detail and is blank otherwise; include_deleted reveals deleted rows only on accounts the caller reads whole.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       provider        query string false "cloud provider" Enums(aws,aliyun,gcp)
// @Param       account_id      query int    false "filter by cloud account"
// @Param       project_id      query string false "GCP project"
// @Param       region          query string false "filter by region"
// @Param       zone            query string false "zone"
// @Param       q               query string false "match subnet name or native ID"
// @Param       tag_key         query string false "tag key"
// @Param       tag_op          query string false "tag operator; absent keeps legacy matching (empty value tests key existence). empty and missing match only rows whose tags were observed" Enums(exists,equals,empty,missing)
// @Param       tag_value       query string false "tag value (requires tag_key; required by equals, refused by exists, empty and missing)"
// @Param       include_deleted query bool   false "include soft-deleted snapshots"
// @Param       related_to      query string false "drill-down source asset key (canonical, or a legacy AWS row ID); requires relation"
// @Param       relation        query string false "drill-down relationship group of the source; requires related_to. Lists the live readable members only (include_deleted is ignored); a hidden, deleted or absent source gives an empty page" Enums(R9.rev)
// @Param       page            query int    false "page" default(1) minimum(1)
// @Param       size            query int    false "page size" default(20) minimum(1) maximum(200)
// @Success     200 {object} response.Envelope{data=ListResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/subnets [get]
func (h *Handler) List(c *gin.Context) {
	var q vpc.ListQuery
	var r RelationQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, validation("invalid query parameters"))
		return
	}
	if err := c.ShouldBindQuery(&r); err != nil {
		response.Error(c, validation("invalid query parameters"))
		return
	}
	result, err := h.svc.ListWithRelation(c.Request.Context(), q, r)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}

// Get returns one subnet and its parent VPC.
// @Summary     Get subnet
// @Description The subnet projection plus parent: {"asset_key"} only when the parent VPC is live, network-readable and matched by full identity (same provider and live account; AWS vpc_id and region, Aliyun native_ref and region, GCP exact global native_ref), else {"status":"unavailable"} (hidden, absent, deleted, another region or account, Shared VPC host). A malformed or wrong-family key is 40002; a hidden or missing subnet is 40401.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key       path  string true  "Canonical asset key or legacy AWS row ID"
// @Param       include_deleted query bool   false "include a soft-deleted snapshot" default(false)
// @Success     200 {object} response.Envelope{data=Detail}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/subnets/{asset_key} [get]
func (h *Handler) Get(c *gin.Context) {
	var input struct {
		IncludeDeleted bool `form:"include_deleted"`
	}
	if err := c.ShouldBindQuery(&input); err != nil {
		response.Error(c, validation("invalid query parameters"))
		return
	}
	result, err := h.svc.FindByKey(c.Request.Context(), c.Param("asset_key"), input.IncludeDeleted)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}
