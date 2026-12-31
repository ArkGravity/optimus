package related

import (
	"github.com/gin-gonic/gin"

	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Handler serves the five related routes.
type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Mount registers the related routes behind assets:resource:read. The
// group already carries the data scope middleware.
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/instances/:asset_key/related", h.InstanceRelated)
	read.GET("/vpcs/:asset_key/related", h.VPCRelated)
	read.GET("/subnets/:asset_key/related", h.SubnetRelated)
	read.GET("/firewalls/:asset_key/related", h.FirewallRelated)
	read.GET("/databases/:asset_key/related", h.DatabaseRelated)
}

// InstanceRelated returns the one-hop relationships of an instance.
// @Summary     Instance relationships
// @Description The instance is resolved exactly as its detail without include_deleted; a hidden, an absent and a soft-deleted instance all return 40401. Groups, in order: R1 vpc, R2 subnet, R3 firewall (GCP: R3.declared firewall_declared_targets and R3.service_accounts firewall_service_accounts). Every group applies the target family's data scope before counting and truncation; placeholders ({visible:false, ref}) are identical for hidden, soft-deleted and absent targets. Reverse and inferred groups list the first 20 members by name and set drill_down above 20. All groups are read in one read-only REPEATABLE READ snapshot. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path string true "canonical asset key or positive numeric AWS row ID"
// @Success     200 {object} response.Envelope{data=Response}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/instances/{asset_key}/related [get]
func (h *Handler) InstanceRelated(c *gin.Context) { h.related(c, "instance") }

// VPCRelated returns the one-hop relationships of a VPC.
// @Summary     VPC relationships
// @Description The VPC is resolved exactly as its detail without include_deleted; a hidden, an absent and a soft-deleted VPC all return 40401 (the VPC detail keeps 43009). Groups, in order: R9.rev subnets, R1.rev instances, R5.rev databases, R8.rev firewalls. Every group applies the target family's data scope before counting and truncation; placeholders ({visible:false, ref}) are identical for hidden, soft-deleted and absent targets. Reverse and inferred groups list the first 20 members by name and set drill_down above 20. All groups are read in one read-only REPEATABLE READ snapshot. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path string true "canonical asset key or positive numeric AWS row ID"
// @Success     200 {object} response.Envelope{data=Response}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/vpcs/{asset_key}/related [get]
func (h *Handler) VPCRelated(c *gin.Context) { h.related(c, "vpc") }

// SubnetRelated returns the one-hop relationships of a subnet.
// @Summary     Subnet relationships
// @Description The subnet is resolved exactly as the standalone subnet detail without include_deleted; a hidden, an absent and a soft-deleted subnet all return 40401. Groups, in order: R9 vpc, R2.rev instances, R6.rev databases. Every group applies the target family's data scope before counting and truncation; placeholders ({visible:false, ref}) are identical for hidden, soft-deleted and absent targets. Reverse and inferred groups list the first 20 members by name and set drill_down above 20. All groups are read in one read-only REPEATABLE READ snapshot. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path string true "canonical asset key or positive numeric AWS row ID"
// @Success     200 {object} response.Envelope{data=Response}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/subnets/{asset_key}/related [get]
func (h *Handler) SubnetRelated(c *gin.Context) { h.related(c, "subnet") }

// FirewallRelated returns the one-hop relationships of a firewall.
// @Summary     Firewall relationships
// @Description The firewall is resolved exactly as its detail without include_deleted; a hidden, an absent and a soft-deleted firewall all return 40401. Groups, in order: R8 vpc, R3.rev instances, R7.rev databases. Every group applies the target family's data scope before counting and truncation; placeholders ({visible:false, ref}) are identical for hidden, soft-deleted and absent targets. Reverse and inferred groups list the first 20 members by name and set drill_down above 20. All groups are read in one read-only REPEATABLE READ snapshot. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path string true "canonical asset key or positive numeric AWS row ID"
// @Success     200 {object} response.Envelope{data=Response}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/firewalls/{asset_key}/related [get]
func (h *Handler) FirewallRelated(c *gin.Context) { h.related(c, "firewall") }

// DatabaseRelated returns the one-hop relationships of a database.
// @Summary     Database relationships
// @Description The database is resolved exactly as its detail without include_deleted; a hidden, an absent and a soft-deleted database all return 40401. Groups, in order: R5 vpc, R6 subnet, R7 firewall. Every group applies the target family's data scope before counting and truncation; placeholders ({visible:false, ref}) are identical for hidden, soft-deleted and absent targets. Reverse and inferred groups list the first 20 members by name and set drill_down above 20. All groups are read in one read-only REPEATABLE READ snapshot. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path string true "canonical asset key or positive numeric AWS row ID"
// @Success     200 {object} response.Envelope{data=Response}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/databases/{asset_key}/related [get]
func (h *Handler) DatabaseRelated(c *gin.Context) { h.related(c, "database") }

// related serves one family; query parameters are ignored.
func (h *Handler) related(c *gin.Context, family string) {
	ctx := c.Request.Context()
	resp, err := h.svc.Related(ctx, scope.FromContext(ctx), family, c.Param("asset_key"))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, resp)
}
