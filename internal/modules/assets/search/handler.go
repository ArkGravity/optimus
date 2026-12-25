package search

import (
	"github.com/gin-gonic/gin"

	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

type Handler struct{ svc *Service }

func NewHandler(service *Service) *Handler { return &Handler{svc: service} }

func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(code string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/search", h.Search)
}

// Search returns one page of one family's matching assets.
// @Summary  Search assets in one family
// @Description Exactly one of q, ip and cidr, or none with tag_key (match=filters). In auto mode q resolves to a full provider:family:id asset key, an IP, a canonical CIDR (host bits set is refused), a single k=v tag pair, else text; bare numbers are text. Structured filters always AND. Soft-deleted rows are never returned.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    family     query string true  "public resource family" Enums(instance,vpc,subnet,firewall,database)
// @Param    q          query string false "search text, at most 128 characters; whitespace-only counts as absent"
// @Param    q_mode     query string false "how q is read; only with a non-empty q" Enums(auto,text) default(auto)
// @Param    ip         query string false "exact IP address (instance and database addresses; VPC and subnet blocks containing it; firewalls never match)"
// @Param    cidr       query string false "canonical CIDR; matches addresses or blocks within it (firewalls never match)"
// @Param    tag_key    query string false "tag key"
// @Param    tag_op     query string false "tag operator; absent keeps legacy matching (empty value tests key existence). empty and missing match only rows whose tags were observed" Enums(exists,equals,empty,missing)
// @Param    tag_value  query string false "tag value (requires tag_key; required by equals, refused by exists, empty and missing)"
// @Param    provider   query string false "cloud provider" Enums(aws,aliyun,gcp)
// @Param    account_id query int    false "cloud account ID"
// @Param    project_id query string false "GCP project; matches only accounts the caller reads in detail"
// @Param    region     query string false "region"
// @Param    page       query int    false "page" default(1)
// @Param    size       query int    false "page size" default(10) maximum(50)
// @Success  200 {object} response.Envelope{data=SearchResponse}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/search [get]
func (h *Handler) Search(c *gin.Context) {
	var input SearchQuery
	if err := c.ShouldBindQuery(&input); err != nil {
		response.Error(c, validationError("invalid query parameters"))
		return
	}
	result, err := h.svc.Search(c.Request.Context(), scope.FromContext(c.Request.Context()), input)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}
