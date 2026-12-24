package datapolicy

import (
	"context"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/response"
)

// PermissionLookup returns the user's function permission codes from the
// shared RBAC permission cache.
type PermissionLookup func(ctx context.Context, userID uint64) ([]string, error)

// readCode is the permission a caller needs to see a policy in a write
// response.
const readCode = "system:data_policy:read"

// subjectReadCodes are the extra permissions needed to list subject options
// of a type: listing users or roles reads their directory.
var subjectReadCodes = map[string]string{
	SubjectUser: "system:user:read",
	SubjectRole: "system:role:read",
}

type Handler struct {
	svc         *Service
	permissions PermissionLookup
}

// NewHandler wires the service and the shared permission lookup used to trim
// write responses. A nil lookup trims every write response to {id}.
func NewHandler(svc *Service, permissions PermissionLookup) *Handler {
	return &Handler{svc: svc, permissions: permissions}
}

// Public wrappers used by server.go to register handlers under nested groups
// gated by middleware.RequirePermission.
func (h *Handler) HandleList() gin.HandlerFunc           { return h.list }
func (h *Handler) HandleGet() gin.HandlerFunc            { return h.get }
func (h *Handler) HandleCreate() gin.HandlerFunc         { return h.create }
func (h *Handler) HandleUpdate() gin.HandlerFunc         { return h.update }
func (h *Handler) HandleDelete() gin.HandlerFunc         { return h.delete }
func (h *Handler) HandleAccountOptions() gin.HandlerFunc { return h.accountOptions }
func (h *Handler) HandleSubjectOptions() gin.HandlerFunc { return h.subjectOptions }
func (h *Handler) HandlePreview() gin.HandlerFunc        { return h.preview }
func (h *Handler) HandleEffective() gin.HandlerFunc      { return h.effective }

func (h *Handler) actor(c *gin.Context) uint64 { return c.GetUint64(middleware.CtxKeyUserID) }

// writeView returns the full policy only when the caller holds
// system:data_policy:read; otherwise, or when the permission cannot be
// determined, the response is {id}.
func (h *Handler) writeView(c *gin.Context, v *PolicyView, read bool) {
	if !read {
		response.Success(c, IDResponse{ID: v.ID})
		return
	}
	response.Success(c, v)
}

// responseOptions decides the response shape before the write, so a caller
// who receives {id} never depends on the view read. The read permission is resolved
// once per request and reused for the response.
func (h *Handler) responseOptions(read bool) []WriteOption {
	if !read {
		return []WriteOption{IDOnlyResponse()}
	}
	return nil
}

func (h *Handler) canRead(c *gin.Context) bool {
	ok, err := h.hasCode(c, readCode)
	return err == nil && ok
}

// hasCode reports whether the caller holds code in the shared permission
// cache. A nil lookup holds nothing; a lookup error is returned so callers
// fail closed.
func (h *Handler) hasCode(c *gin.Context, code string) (bool, error) {
	if h.permissions == nil {
		return false, nil
	}
	codes, err := h.permissions(c.Request.Context(), h.actor(c))
	if err != nil {
		return false, err
	}
	return slices.Contains(codes, code), nil
}

// parseUint parses a positive ID that fits the BIGINT columns.
func parseUint(s string) (uint64, bool) {
	id, err := strconv.ParseUint(s, 10, 64)
	return id, err == nil && id != 0 && validID(id)
}

func (h *Handler) parseID(c *gin.Context) (uint64, bool) {
	id, ok := parseUint(c.Param("id"))
	if !ok {
		response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid id"))
	}
	return id, ok
}

// list returns data policies, optionally filtered.
// @Summary  List data policies
// @Tags     data-policies
// @Security BearerAuth
// @Produce  json
// @Param    subject_type query    string false "user, group or role"
// @Param    subject_id   query    int    false "subject ID (requires subject_type)"
// @Param    account_id   query    int    false "cloud account ID"
// @Param    kind         query    string false "resource_read or account_action"
// @Success  200 {object} response.Envelope{data=[]PolicyView}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Router   /system/data-policies [get]
func (h *Handler) list(c *gin.Context) {
	var q ListQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query"))
		return
	}
	out, err := h.svc.List(c.Request.Context(), q)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// get returns one data policy.
// @Summary  Get data policy
// @Tags     data-policies
// @Security BearerAuth
// @Produce  json
// @Param    id  path     int true "data policy ID"
// @Success  200 {object} response.Envelope{data=PolicyView}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Router   /system/data-policies/{id} [get]
func (h *Handler) get(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	out, err := h.svc.Get(c.Request.Context(), id)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// create creates a data policy.
// @Summary  Create data policy
// @Tags     data-policies
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body     PolicyInput true "data policy"
// @Success  200  {object} response.Envelope{data=PolicyView}
// @Failure  400  {object} response.Envelope
// @Failure  401  {object} response.Envelope
// @Failure  403  {object} response.Envelope
// @Failure  422  {object} response.Envelope "46101 target account invalid, 46102 subject invalid"
// @Description account_mode=all requires confirm_all_accounts=true. Unknown fields and non-string tag values are rejected (40002). Returns the full policy only to callers holding system:data_policy:read; otherwise data is {id}.
// @Router   /system/data-policies [post]
func (h *Handler) create(c *gin.Context) {
	in, err := decodeInput(c.Request.Body)
	if err != nil {
		response.Error(c, err)
		return
	}
	read := h.canRead(c)
	out, err := h.svc.Create(c.Request.Context(), h.actor(c), c.ClientIP(), c.Request.UserAgent(), in, h.responseOptions(read)...)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeView(c, out, read)
}

// update replaces a data policy.
// @Summary  Update data policy
// @Tags     data-policies
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path     int         true "data policy ID"
// @Param    body body     PolicyInput true "data policy"
// @Success  200  {object} response.Envelope{data=PolicyView}
// @Failure  400  {object} response.Envelope
// @Failure  401  {object} response.Envelope
// @Failure  403  {object} response.Envelope
// @Failure  404  {object} response.Envelope
// @Failure  409  {object} response.Envelope "46103 policy changed since it was opened (stale expected_updated_at)"
// @Failure  422  {object} response.Envelope "46101 target account invalid, 46102 subject invalid"
// @Description Replaces the whole policy. expected_updated_at (the updated_at of the version being edited) is required; a stale value fails with 46103 and nothing changes. Unknown fields and non-string tag values are rejected (40002). Returns the full policy only to callers holding system:data_policy:read; otherwise data is {id}.
// @Router   /system/data-policies/{id} [put]
func (h *Handler) update(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	in, err := decodeInput(c.Request.Body)
	if err != nil {
		response.Error(c, err)
		return
	}
	read := h.canRead(c)
	out, err := h.svc.Update(c.Request.Context(), h.actor(c), c.ClientIP(), c.Request.UserAgent(), id, in, h.responseOptions(read)...)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeView(c, out, read)
}

// delete deletes a data policy.
// @Summary  Delete data policy
// @Tags     data-policies
// @Security BearerAuth
// @Produce  json
// @Param    id  path     int true "data policy ID"
// @Success  200 {object} response.Envelope
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Router   /system/data-policies/{id} [delete]
func (h *Handler) delete(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), h.actor(c), c.ClientIP(), c.Request.UserAgent(), id); err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

// accountOptions lists every live cloud account for the policy form
// (unscoped).
// @Summary  Data policy account options
// @Tags     data-policies
// @Security BearerAuth
// @Produce  json
// @Success  200 {object} response.Envelope{data=[]AccountOption}
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Router   /system/data-policies/options/accounts [get]
func (h *Handler) accountOptions(c *gin.Context) {
	out, err := h.svc.AccountOptions(c.Request.Context())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// subjectOptions lists live users, groups or roles for the policy form.
// @Summary  Data policy subject options
// @Tags     data-policies
// @Security BearerAuth
// @Produce  json
// @Param    type query    string true  "user, group or role"
// @Param    q    query    string false "case-insensitive name search"
// @Success  200 {object} response.Envelope{data=[]SubjectOption}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Description type=user also needs system:user:read and type=role system:role:read (403 otherwise).
// @Router   /system/data-policies/options/subjects [get]
func (h *Handler) subjectOptions(c *gin.Context) {
	subjectType := c.Query("type")
	// Users and roles are directory reads with their own codes; groups are
	// covered by system:data_policy:read. A lookup error fails closed.
	if code, gated := subjectReadCodes[subjectType]; gated {
		ok, err := h.hasCode(c, code)
		if err != nil {
			response.Error(c, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "permission lookup failed"))
			return
		}
		if !ok {
			response.Error(c, apperr.New(apperr.CodePermissionDenied, "auth.permission_denied", "permission denied"))
			return
		}
	}
	out, err := h.svc.SubjectOptions(c.Request.Context(), subjectType, c.Query("q"))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// preview counts the assets a draft policy would match within the editor's
// own read scope.
// @Summary  Preview data policy matches
// @Tags     data-policies
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body     PolicyInput true "draft policy (subject and confirmation optional)"
// @Success  200  {object} response.Envelope{data=PreviewResult}
// @Failure  400  {object} response.Envelope
// @Failure  401  {object} response.Envelope
// @Failure  403  {object} response.Envelope
// @Failure  422  {object} response.Envelope "46101 target account invalid"
// @Description Counts per family of the draft, intersected with the caller's own resource read grants. Callers without assets:resource:read get zero for every family. Unknown fields and non-string tag values are rejected (40002).
// @Router   /system/data-policies/preview [post]
func (h *Handler) preview(c *gin.Context) {
	in, err := decodeInput(c.Request.Body)
	if err != nil {
		response.Error(c, err)
		return
	}
	canReadAssets, err := h.hasCode(c, permissions.PermAssetsResourceRead)
	if err != nil {
		response.Error(c, apperr.Wrap(err, apperr.CodeInternal, "common.internal", "permission lookup failed"))
		return
	}
	out, err := h.svc.Preview(c.Request.Context(), h.actor(c), in, canReadAssets)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// effective lists the policies that apply to a user, with their source.
// @Summary  Effective data policies of a user
// @Tags     data-policies
// @Security BearerAuth
// @Produce  json
// @Param    user_id query    int true "user ID"
// @Success  200 {object} response.Envelope{data=[]EffectiveGrant}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Router   /system/data-policies/effective [get]
func (h *Handler) effective(c *gin.Context) {
	uid, ok := parseUint(c.Query("user_id"))
	if !ok {
		response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid user_id"))
		return
	}
	out, err := h.svc.Effective(c.Request.Context(), uid)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}
