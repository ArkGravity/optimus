package account

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// PermissionLookup returns the user's function permission codes from the
// shared RBAC permission cache.
type PermissionLookup func(ctx context.Context, userID uint64) ([]string, error)

type Handler struct {
	svc         *Service
	triggerSync func(c *gin.Context, id uint64)
	permissions PermissionLookup
	logger      *slog.Logger
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// SetLogger sets the handler's logger; slog.Default() is used otherwise.
func (h *Handler) SetLogger(logger *slog.Logger) {
	h.logger = logger
}

// SetPermissionLookup wires the shared permission cache used to trim write
// responses. Without it write responses carry only the account ID.
func (h *Handler) SetPermissionLookup(lookup PermissionLookup) {
	h.permissions = lookup
}

func (h *Handler) SetTriggerSync(trigger func(c *gin.Context, id uint64)) {
	h.triggerSync = trigger
}

func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(code string) gin.HandlerFunc) {
	read := group.Group("", requirePermission("assets:account:read"))
	{
		read.GET("/cloud-accounts", h.List)
		read.GET("/cloud-accounts/:id", h.Get)
	}
	write := group.Group("", requirePermission("assets:account:write"))
	{
		write.GET("/cloud-accounts/region-options", h.RegionOptions)
		write.POST("/cloud-accounts", h.Create)
		write.PUT("/cloud-accounts/:id", h.Update)
		write.POST("/cloud-accounts/:id/sync", h.TriggerSync)
	}
	remove := group.Group("", requirePermission("assets:account:delete"))
	remove.DELETE("/cloud-accounts/:id", h.Delete)
}

// RegionOptions lists selectable provider regions. With account_id the stored
// account's cloud key, provider and project are used (manage on the account
// required); without it an explicit credential and target are required (manage
// on all accounts required).
// @Summary List cloud account region options
// @Tags assets
// @Security BearerAuth
// @Produce json
// @Param account_id query int false "existing cloud account ID; provider, cloudkey_id and project_id are then ignored"
// @Param provider query string false "cloud provider, required without account_id" Enums(aws,aliyun,gcp)
// @Param cloudkey_id query int false "cloud key ID, required without account_id"
// @Param project_id query string false "Explicit GCP target Project ID, independent from credential home project"
// @Success 200 {object} response.Envelope{data=RegionOptionsResponse}
// @Failure 400 {object} response.Envelope
// @Failure 401 {object} response.Envelope
// @Failure 403 {object} response.Envelope
// @Failure 404 {object} response.Envelope
// @Failure 422 {object} response.Envelope
// @Failure 500 {object} response.Envelope
// @Router /assets/cloud-accounts/region-options [get]
func (h *Handler) RegionOptions(c *gin.Context) {
	var query RegionOptionsQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid region catalog query"))
		return
	}
	result, err := h.svc.RegionOptions(c.Request.Context(), c.GetUint64(middleware.CtxKeyUserID), query)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}

func (h *Handler) parseID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 63)
	if err != nil || id == 0 {
		response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid id"))
		return 0, false
	}
	return id, true
}

// List returns a page of cloud accounts.
// @Summary  List cloud accounts
// @Description Lists accounts the caller has any grant on; soft-deleted accounts are never listed. Rows without detail access are limited summaries carrying only id, name, provider, limited, can_sync and can_manage. last_round (the latest non-skipped sync round by admission order: round_id, state, coverage, started_at) is present only when the caller holds assets:sync:read and assets:resource:read and reads the account whole (can_view_sync_history).
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    q               query string false "search by name"
// @Param    provider        query string false "cloud provider" Enums(aws,aliyun,gcp)
// @Param    enabled         query bool   false "enabled filter"
// @Param    page            query int    false "page" default(1)
// @Param    size            query int    false "page size" default(20)
// @Success  200 {object} response.Envelope{data=ListResponse}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/cloud-accounts [get]
func (h *Handler) List(c *gin.Context) {
	var query ListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", err.Error()))
		return
	}
	codes := h.callerCodes(c)
	result, err := h.svc.List(c.Request.Context(), query, codes.roundAccess())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, result)
}

// Get returns one cloud account.
// @Summary  Get cloud account
// @Description last_round is present only when the caller holds assets:sync:read and assets:resource:read and reads the account whole; the same rule applies to create and update responses.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "cloud account ID"
// @Success  200 {object} response.Envelope{data=Detail}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/cloud-accounts/{id} [get]
func (h *Handler) Get(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	codes := h.callerCodes(c)
	detail, err := h.svc.Get(c.Request.Context(), id, codes.roundAccess())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, detail)
}

// Create registers a cloud account.
// @Summary  Create cloud account
// @Tags     assets
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body CreateRequest true "cloud account payload"
// @Success  200 {object} response.Envelope{data=Detail}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  422 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Description Returns the full detail only to callers holding assets:account:read and a detail grant; otherwise data is {id}.
// @Router   /assets/cloud-accounts [post]
func (h *Handler) Create(c *gin.Context) {
	var request CreateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", err.Error()))
		return
	}
	codes := h.callerCodes(c)
	detail, err := h.svc.Create(
		c.Request.Context(),
		c.GetUint64(middleware.CtxKeyUserID),
		c.ClientIP(),
		c.Request.UserAgent(),
		request,
		h.responseOptions(codes)...,
	)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeDetail(c, detail, codes.accountRead)
}

// writeDetail returns the full detail only when the caller holds
// assets:account:read and a detail grant on the account; otherwise, or when
// the permission cannot be determined, the response is {id}.
func (h *Handler) writeDetail(c *gin.Context, detail *Detail, read bool) {
	if !read || !CanReadDetail(scope.FromContext(c.Request.Context()), detail.ID) {
		response.Success(c, IDResponse{ID: detail.ID})
		return
	}
	response.Success(c, detail)
}

// callerCodeFacts are the function codes that shape account responses.
type callerCodeFacts struct {
	accountRead, syncRead, resourceRead bool
}

func (f callerCodeFacts) roundAccess() WriteOption {
	return WithRoundAccess(f.syncRead, f.resourceRead)
}

// callerCodes resolves the caller's function codes once per request. Without
// a lookup, or when it fails, the caller holds none of them, which only
// trims responses; a failure is logged at warn level.
func (h *Handler) callerCodes(c *gin.Context) callerCodeFacts {
	if h.permissions == nil {
		return callerCodeFacts{}
	}
	userID := c.GetUint64(middleware.CtxKeyUserID)
	codes, err := h.permissions(c.Request.Context(), userID)
	if err != nil {
		// Fail closed, but not silently; the error text is never logged.
		logger := h.logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("assets.account.permission_lookup_failed", "user_id", userID)
		return callerCodeFacts{}
	}
	return callerCodeFacts{
		accountRead:  slices.Contains(codes, "assets:account:read"),
		syncRead:     slices.Contains(codes, "assets:sync:read"),
		resourceRead: slices.Contains(codes, "assets:resource:read"),
	}
}

// responseOptions decides the response shape before the write: a caller
// without assets:account:read receives {id}, so the service skips the
// detail read (the service also skips it without a detail grant). The
// codes are resolved once per request and reused by writeDetail.
func (h *Handler) responseOptions(codes callerCodeFacts) []WriteOption {
	if !codes.accountRead {
		return []WriteOption{IDOnlyResponse()}
	}
	return []WriteOption{codes.roundAccess()}
}

// IDResponse is the trimmed write response.
type IDResponse struct {
	ID uint64 `json:"id"`
}

// Update changes a cloud account.
// @Summary  Update cloud account
// @Tags     assets
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path int true "cloud account ID"
// @Param    body body UpdateRequest true "cloud account payload"
// @Success  200 {object} response.Envelope{data=Detail}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Failure  422 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Description Returns the full detail only to callers holding assets:account:read and a detail grant; otherwise data is {id}.
// @Router   /assets/cloud-accounts/{id} [put]
func (h *Handler) Update(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	var request UpdateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", err.Error()))
		return
	}
	codes := h.callerCodes(c)
	detail, err := h.svc.Update(
		c.Request.Context(),
		c.GetUint64(middleware.CtxKeyUserID),
		c.ClientIP(),
		c.Request.UserAgent(),
		id,
		request,
		h.responseOptions(codes)...,
	)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeDetail(c, detail, codes.accountRead)
}

// Delete soft-deletes a cloud account and its discovered resources.
// @Summary  Delete cloud account
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "cloud account ID"
// @Success  200 {object} response.Envelope{data=IDResponse}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Router   /assets/cloud-accounts/{id} [delete]
func (h *Handler) Delete(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	_, err := h.svc.Delete(
		c.Request.Context(),
		c.GetUint64(middleware.CtxKeyUserID),
		c.ClientIP(),
		c.Request.UserAgent(),
		id,
	)
	if err != nil {
		response.Error(c, err)
		return
	}
	// Resource counts stay in the audit event; the caller may not read them.
	response.Success(c, IDResponse{ID: id})
}

// TriggerSync starts a manual sync when the sync engine is wired.
// @Summary  Trigger cloud account sync
// @Description Queues work immediately; authenticated provider planning and zone discovery run in the worker under the configured account ceiling.
// @Tags     assets
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "cloud account ID"
// @Success  200 {object} response.Envelope
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Failure  409 {object} response.Envelope
// @Failure  422 {object} response.Envelope
// @Failure  500 {object} response.Envelope
// @Failure  501 {object} response.Envelope
// @Router   /assets/cloud-accounts/{id}/sync [post]
func (h *Handler) TriggerSync(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	if h.triggerSync == nil {
		c.JSON(http.StatusNotImplemented, response.Envelope{
			Code:    int(apperr.CodeInternal),
			Data:    nil,
			Message: "not implemented",
		})
		return
	}
	h.triggerSync(c, id)
}
