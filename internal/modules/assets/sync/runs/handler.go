package runs

import (
	"strconv"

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
	read.GET("/sync-health", h.Health)
	read.GET("/sync-rounds", h.Rounds)
	// The static summary route is registered before the :id route.
	read.GET("/sync-rounds/summary", h.RoundSummary)
	read.GET("/sync-rounds/:id", h.Round)
}

// List returns a page of asset synchronization runs.
// @Summary  List sync runs
// @Description Lists only runs of accounts the caller reads whole (every family, region, name and tag); runs of soft-deleted accounts are never listed. Each item carries the stored status and a state derived at the returned as_of: running|interrupted|success|failed|skipped (interrupted = running past its expiry, or failed with 43211). round_id keeps a visible planning head and its children; any other id, 0 included, yields an empty page. page is the page returned. focus_run returns the page holding that run under the same scope, filters and order (started_at DESC, id DESC), ignoring the requested page, with focused=true; a run that is purged, out of scope, filtered out or in another round gives page 1 with focused=false. focused is present only when focus_run is given.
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
// @Param    round_id      query int    false "planning head id: the head and its children"
// @Param    focus_run     query int    false "run id whose page to return (ignores page)" minimum(1)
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

// Health returns per-unit sync health derived from sync runs.
// @Summary  Sync health
// @Description Per collection unit (account, current scope revision, resource type, location) the last attempt and last success, with state ok|empty|failed|running|interrupted derived at the returned as_of (interrupted = running past its expiry, or failed with 43211); planning runs are reported separately and never counted. Only accounts the caller reads whole are included; soft-deleted accounts never appear. No error text or trigger user is returned. last_success is null when no success exists within run retention.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    account_id    query int    false "filter by cloud account (also filters planning)"
// @Param    provider      query string false "aws|aliyun|gcp (also filters planning)"
// @Param    resource_type query string false "instance|network|database|security_group|subnet|firewall"
// @Param    state         query string false "ok|empty|failed|running|interrupted"
// @Param    page          query int    false "page" default(1)
// @Param    size          query int    false "page size" default(20) maximum(200)
// @Success  200 {object} response.Envelope{data=HealthResponse}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/sync-health [get]
func (h *Handler) Health(c *gin.Context) {
	var query HealthQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	result, err := h.svc.Health(c.Request.Context(), query)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}

// Rounds returns a page of sync rounds (planning heads) with derived state.
// @Summary  List sync rounds
// @Description Rounds of live accounts the caller reads whole, newest admitted first (id DESC). State and unit counts are derived at one database as_of returned with the page: legacy|skipped|planning|planning_interrupted|planning_failed|running|complete|partial. latest keeps the latest head per account by admission order (round heads before legacy heads). Coverage is succeeded/planned for running, complete and partial rounds, otherwise null.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    account_id query int    false "filter by cloud account"
// @Param    provider   query string false "aws|aliyun|gcp"
// @Param    state      query string false "legacy|skipped|planning|planning_interrupted|planning_failed|running|complete|partial"
// @Param    latest     query bool   false "only the latest head per account, applied before state" default(false)
// @Param    skipped    query bool   false "include skipped rounds, applied before latest" default(true)
// @Param    page       query int    false "page" default(1)
// @Param    size       query int    false "page size" default(20) maximum(200)
// @Success  200 {object} response.Envelope{data=RoundsPage}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/sync-rounds [get]
func (h *Handler) Rounds(c *gin.Context) {
	var query RoundsQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	result, err := h.svc.Rounds(c.Request.Context(), query)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}

// RoundSummary returns the dashboard freshness summary over sync rounds.
// @Summary  Sync rounds summary
// @Description One snapshot over every live account the caller reads whole (no pagination), optionally one provider. Per account the latest non-skipped round head by admission order (round heads before legacy heads, then highest id) puts the account in one bucket, with precedence missing (no retained non-skipped head) > legacy (recorded before rounds) > prior_revision (older scope revision) > failed (planning_failed or planning_interrupted) > partial > running (planning or running) > complete. accounts is the denominator; progress sums succeeded/planned units over running rounds; newest_complete_at and oldest_complete_at range over complete accounts. Synced means accounts > 0 and complete = accounts. Skipped rounds never count. All values are derived at the returned as_of.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    provider query string false "aws|aliyun|gcp"
// @Success  200 {object} response.Envelope{data=RoundSummary}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/sync-rounds/summary [get]
func (h *Handler) RoundSummary(c *gin.Context) {
	var query RoundSummaryQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	result, err := h.svc.RoundSummary(c.Request.Context(), query)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}

// Round returns one sync round with its units in plan order.
// @Summary  Get sync round
// @Description One round (a planning head of a live account the caller reads whole) with units in plan order (identity, region, zone, state ok|empty|failed|running|interrupted|pending|omitted, run_id, times, items, error_code) and unplanned_runs (expected empty), derived at the returned as_of. Any other id is not found alike.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "round id (planning head run id)"
// @Success  200 {object} response.Envelope{data=RoundDetail}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/sync-rounds/{id} [get]
func (h *Handler) Round(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 63)
	if err != nil || id == 0 {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid round id"))
		return
	}
	result, err := h.svc.Round(c.Request.Context(), id)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}
