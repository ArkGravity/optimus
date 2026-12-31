package history

import (
	"context"
	"log/slog"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
)

// PermissionLookup returns the user's function permission codes from the
// shared RBAC permission cache.
type PermissionLookup func(ctx context.Context, userID uint64) ([]string, error)

// Handler serves the history routes.
type Handler struct {
	svc         *Service
	permissions PermissionLookup
	logger      *slog.Logger
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// SetPermissionLookup wires the permission cache used to resolve the
// sync-only facts gate. Without it no caller sees sync or coverage facts.
func (h *Handler) SetPermissionLookup(lookup PermissionLookup) { h.permissions = lookup }

// SetLogger sets the handler's logger; slog.Default() is used otherwise.
func (h *Handler) SetLogger(logger *slog.Logger) { h.logger = logger }

// Mount registers the change list and the five asset timelines behind
// assets:resource:read.
func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc) {
	read := group.Group("", requirePermission(permissions.PermAssetsResourceRead))
	read.GET("/changes", h.List)
	read.GET("/instances/:asset_key/changes", h.InstanceTimeline)
	read.GET("/vpcs/:asset_key/changes", h.VPCTimeline)
	read.GET("/subnets/:asset_key/changes", h.SubnetTimeline)
	read.GET("/firewalls/:asset_key/changes", h.FirewallTimeline)
	read.GET("/databases/:asset_key/changes", h.DatabaseTimeline)
}

// List returns one page of readable asset change records.
// @Summary     List asset change records
// @Description A change row is returned exactly when its asset (provider:family:asset_row_id) is readable by the family detail with include_deleted=true: the account is live, the caller's data scope admits the current asset row (region, name and tag conditions on the current row), and soft-deleted assets only under a whole-account read. Display order is observed_at DESC, id DESC; the window [since, until] is inclusive. sync is set only for sync rows when the caller holds assets:sync:read and assets:resource:read and has a whole-account read of the row's account. A cursor outside the window returns an empty page with null cursors. Explicit empty values are refused. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       since      query string false "window start, RFC 3339 (default: until - 7 days)" format(date-time)
// @Param       until      query string false "window end, RFC 3339 (default: as_of; at most as_of + 5 minutes; until - since at most 31 days)" format(date-time)
// @Param       provider   query string false "cloud provider" Enums(aws,aliyun,gcp)
// @Param       account_id query int    false "cloud account ID (1..MaxInt64)" minimum(1)
// @Param       family     query string false "asset family" Enums(instance,vpc,subnet,firewall,database)
// @Param       kind       query string false "comma list of change kinds: first_seen, updated, missing_sweep, reappeared, scope_removed, account_deleted (account_deleted never matches)"
// @Param       source     query string false "change source (account_delete never matches)" Enums(sync,scope_change,account_delete)
// @Param       region     query string false "exact region; global matches rows without a region"
// @Param       field      query string false "Projection v1 field of the selected family (requires family); matches updated rows that changed it"
// @Param       cursor     query string false "opaque keyset cursor from older_cursor or newer_cursor"
// @Param       direction  query string false "seek direction relative to cursor" Enums(older,newer) default(older)
// @Param       size       query int    false "page size" minimum(1) maximum(100) default(50)
// @Success     200 {object} response.Envelope{data=ListResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/changes [get]
func (h *Handler) List(c *gin.Context) {
	var q ListQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, validation("invalid query parameters"))
		return
	}
	resp, err := h.svc.List(c.Request.Context(), q, h.callerCodes(c))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, resp)
}

// InstanceTimeline returns one page of an instance's change timeline.
// @Summary     Instance change timeline
// @Description The instance is resolved exactly as its detail with include_deleted=true; a hidden and an absent instance both return 40401. earliest_retained_at is the oldest retained entry of this asset; coverage is set only for callers holding assets:sync:read and assets:resource:read with a whole-account read of the asset's account. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path  string true  "canonical asset key or positive numeric AWS row ID"
// @Param       cursor    query string false "opaque keyset cursor from older_cursor or newer_cursor"
// @Param       direction query string false "seek direction relative to cursor" Enums(older,newer) default(older)
// @Param       size      query int    false "page size" minimum(1) maximum(100) default(20)
// @Success     200 {object} response.Envelope{data=TimelineResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/instances/{asset_key}/changes [get]
func (h *Handler) InstanceTimeline(c *gin.Context) { h.timeline(c, "instance") }

// VPCTimeline returns one page of a VPC's change timeline.
// @Summary     VPC change timeline
// @Description The VPC is resolved exactly as its detail with include_deleted=true; a hidden and an absent VPC both return 40401 (the VPC detail keeps 43009). earliest_retained_at is the oldest retained entry of this asset; coverage is set only for callers holding assets:sync:read and assets:resource:read with a whole-account read of the asset's account. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path  string true  "canonical asset key or positive numeric AWS row ID"
// @Param       cursor    query string false "opaque keyset cursor from older_cursor or newer_cursor"
// @Param       direction query string false "seek direction relative to cursor" Enums(older,newer) default(older)
// @Param       size      query int    false "page size" minimum(1) maximum(100) default(20)
// @Success     200 {object} response.Envelope{data=TimelineResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/vpcs/{asset_key}/changes [get]
func (h *Handler) VPCTimeline(c *gin.Context) { h.timeline(c, "vpc") }

// SubnetTimeline returns one page of a subnet's change timeline.
// @Summary     Subnet change timeline
// @Description The subnet is resolved exactly as the standalone subnet detail with include_deleted=true; a hidden and an absent subnet both return 40401. earliest_retained_at is the oldest retained entry of this asset; coverage is set only for callers holding assets:sync:read and assets:resource:read with a whole-account read of the asset's account. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path  string true  "canonical asset key or positive numeric AWS row ID"
// @Param       cursor    query string false "opaque keyset cursor from older_cursor or newer_cursor"
// @Param       direction query string false "seek direction relative to cursor" Enums(older,newer) default(older)
// @Param       size      query int    false "page size" minimum(1) maximum(100) default(20)
// @Success     200 {object} response.Envelope{data=TimelineResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/subnets/{asset_key}/changes [get]
func (h *Handler) SubnetTimeline(c *gin.Context) { h.timeline(c, "subnet") }

// FirewallTimeline returns one page of a firewall's change timeline.
// @Summary     Firewall change timeline
// @Description The firewall is resolved exactly as its detail with include_deleted=true; a hidden and an absent firewall both return 40401. earliest_retained_at is the oldest retained entry of this asset; coverage is set only for callers holding assets:sync:read and assets:resource:read with a whole-account read of the asset's account. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path  string true  "canonical asset key or positive numeric AWS row ID"
// @Param       cursor    query string false "opaque keyset cursor from older_cursor or newer_cursor"
// @Param       direction query string false "seek direction relative to cursor" Enums(older,newer) default(older)
// @Param       size      query int    false "page size" minimum(1) maximum(100) default(20)
// @Success     200 {object} response.Envelope{data=TimelineResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/firewalls/{asset_key}/changes [get]
func (h *Handler) FirewallTimeline(c *gin.Context) { h.timeline(c, "firewall") }

// DatabaseTimeline returns one page of a database's change timeline.
// @Summary     Database change timeline
// @Description The database is resolved exactly as its detail with include_deleted=true; a hidden and an absent database both return 40401. earliest_retained_at is the oldest retained entry of this asset; coverage is set only for callers holding assets:sync:read and assets:resource:read with a whole-account read of the asset's account. No audit rows are written.
// @Tags        assets
// @Security    BearerAuth
// @Produce     json
// @Param       asset_key path  string true  "canonical asset key or positive numeric AWS row ID"
// @Param       cursor    query string false "opaque keyset cursor from older_cursor or newer_cursor"
// @Param       direction query string false "seek direction relative to cursor" Enums(older,newer) default(older)
// @Param       size      query int    false "page size" minimum(1) maximum(100) default(20)
// @Success     200 {object} response.Envelope{data=TimelineResponse}
// @Failure     400 {object} response.Envelope
// @Failure     401 {object} response.Envelope
// @Failure     403 {object} response.Envelope
// @Failure     404 {object} response.Envelope
// @Failure     500 {object} response.Envelope
// @Router      /assets/databases/{asset_key}/changes [get]
func (h *Handler) DatabaseTimeline(c *gin.Context) { h.timeline(c, "database") }

// timeline serves the timeline of one family. Only cursor, direction and
// size are read; other query parameters are ignored.
func (h *Handler) timeline(c *gin.Context, family string) {
	var q TimelineQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, validation("invalid query parameters"))
		return
	}
	resp, err := h.svc.Timeline(c.Request.Context(), family, c.Param("asset_key"), q, h.callerCodes(c))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, resp)
}

// callerCodes resolves the caller's function codes once per request.
func (h *Handler) callerCodes(c *gin.Context) CallerCodes {
	return ResolveCallerCodes(c.Request.Context(), h.permissions, h.logger, c.GetUint64(middleware.CtxKeyUserID), "assets.history.permission_lookup_failed")
}

// ResolveCallerCodes resolves userID's sync-only facts codes through lookup.
// Without a lookup, or when it fails, the caller holds neither code, which
// only hides sync-only facts; a failure is logged at warn level as event,
// without its error text. A nil logger falls back to slog.Default().
func ResolveCallerCodes(ctx context.Context, lookup PermissionLookup, logger *slog.Logger, userID uint64, event string) CallerCodes {
	if lookup == nil {
		return CallerCodes{}
	}
	codes, err := lookup(ctx, userID)
	if err != nil {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn(event, "user_id", userID)
		return CallerCodes{}
	}
	return CallerCodes{
		SyncRead:     slices.Contains(codes, permissions.PermAssetsSyncRead),
		ResourceRead: slices.Contains(codes, permissions.PermAssetsResourceRead),
	}
}
