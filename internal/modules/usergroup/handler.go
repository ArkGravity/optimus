package usergroup

import (
	"context"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
)

// PermissionLookup returns the user's function permission codes from the
// shared RBAC permission cache.
type PermissionLookup func(ctx context.Context, userID uint64) ([]string, error)

// readCode is the permission a caller needs to see a group's detail.
const readCode = "system:user_group:read"

// userReadCode is the permission a caller needs to add members: member
// additions name users, so they are a user directory read.
const userReadCode = "system:user:read"

type Handler struct {
	svc         *Service
	permissions PermissionLookup
}

// NewHandler wires the service and the shared permission lookup used to trim
// write responses. A nil lookup trims every write response to {id}.
func NewHandler(svc *Service, permissions PermissionLookup) *Handler {
	return &Handler{svc: svc, permissions: permissions}
}

// IDResponse is the trimmed write response.
type IDResponse struct {
	ID uint64 `json:"id"`
}

// writeDetail returns the full detail (including members) only when the
// caller holds system:user_group:read; otherwise, or when the permission
// cannot be determined, the response is {id}.
func (h *Handler) writeDetail(c *gin.Context, d *Detail, read bool) {
	if !read {
		response.Success(c, IDResponse{ID: d.ID})
		return
	}
	response.Success(c, d)
}

// responseOptions decides the response shape before the write, so a caller
// who receives {id} never depends on the detail read. The read permission is resolved
// once per request and reused for the response.
func (h *Handler) responseOptions(read bool) []WriteOption {
	if !read {
		return []WriteOption{IDOnlyResponse()}
	}
	return nil
}

func (h *Handler) canRead(c *gin.Context) bool {
	return h.holds(c, readCode)
}

// holds reports whether the caller holds code. A nil lookup or a lookup
// error holds nothing, so callers fail closed.
func (h *Handler) holds(c *gin.Context, code string) bool {
	if h.permissions == nil {
		return false
	}
	codes, err := h.permissions(c.Request.Context(), h.actor(c))
	return err == nil && slices.Contains(codes, code)
}

// Public wrappers used by server.go to register handlers under nested groups
// gated by middleware.RequirePermission.
func (h *Handler) HandleList() gin.HandlerFunc       { return h.list }
func (h *Handler) HandleGet() gin.HandlerFunc        { return h.get }
func (h *Handler) HandleCreate() gin.HandlerFunc     { return h.create }
func (h *Handler) HandleUpdate() gin.HandlerFunc     { return h.update }
func (h *Handler) HandleSetMembers() gin.HandlerFunc { return h.setMembers }
func (h *Handler) HandleDelete() gin.HandlerFunc     { return h.delete }

func (h *Handler) actor(c *gin.Context) uint64 { return c.GetUint64(middleware.CtxKeyUserID) }

func (h *Handler) parseID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid id"))
		return 0, false
	}
	return id, true
}

func validationError(c *gin.Context) {
	response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid request body"))
}

// list returns all user groups with their member counts.
// @Summary  List user groups
// @Tags     user-groups
// @Security BearerAuth
// @Produce  json
// @Success  200 {object} response.Envelope{data=[]Summary}
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Router   /system/user-groups [get]
func (h *Handler) list(c *gin.Context) {
	out, err := h.svc.List(c.Request.Context())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// get returns one user group with its members.
// @Summary  Get user group
// @Tags     user-groups
// @Security BearerAuth
// @Produce  json
// @Param    id  path     int true "user group ID"
// @Success  200 {object} response.Envelope{data=Detail}
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Router   /system/user-groups/{id} [get]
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

// create creates a user group without members.
// @Summary  Create user group
// @Tags     user-groups
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body     CreateRequest true "user group payload"
// @Success  200  {object} response.Envelope{data=Detail}
// @Failure  400  {object} response.Envelope
// @Failure  401  {object} response.Envelope
// @Failure  403  {object} response.Envelope
// @Failure  409  {object} response.Envelope
// @Description Returns the full detail only to callers holding system:user_group:read; otherwise data is {id}.
// @Router   /system/user-groups [post]
func (h *Handler) create(c *gin.Context) {
	var req CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c)
		return
	}
	read := h.canRead(c)
	out, err := h.svc.Create(c.Request.Context(), h.actor(c), c.ClientIP(), c.Request.UserAgent(), req, h.responseOptions(read)...)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeDetail(c, out, read)
}

// update changes a user group's name or description; the code is immutable.
// @Summary  Update user group
// @Tags     user-groups
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path     int           true "user group ID"
// @Param    body body     UpdateRequest true "user group payload"
// @Success  200  {object} response.Envelope{data=Detail}
// @Failure  400  {object} response.Envelope
// @Failure  401  {object} response.Envelope
// @Failure  403  {object} response.Envelope
// @Failure  404  {object} response.Envelope
// @Description Returns the full detail only to callers holding system:user_group:read; otherwise data is {id}.
// @Router   /system/user-groups/{id} [put]
func (h *Handler) update(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	var req UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c)
		return
	}
	read := h.canRead(c)
	out, err := h.svc.Update(c.Request.Context(), h.actor(c), c.ClientIP(), c.Request.UserAgent(), id, req, h.responseOptions(read)...)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeDetail(c, out, read)
}

// setMembers replaces a user group's member set.
// @Summary  Set user group members
// @Tags     user-groups
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path     int               true "user group ID"
// @Param    body body     SetMembersRequest true "member user IDs"
// @Success  200  {object} response.Envelope{data=Detail}
// @Failure  400  {object} response.Envelope
// @Failure  401  {object} response.Envelope
// @Failure  403  {object} response.Envelope
// @Failure  404  {object} response.Envelope
// @Description Returns the full detail only to callers holding system:user_group:read; otherwise data is {id}. Adding any user who is not already a member needs system:user:read (403 otherwise, nothing written); removals need only system:user_group:write.
// @Router   /system/user-groups/{id}/members [put]
func (h *Handler) setMembers(c *gin.Context) {
	id, ok := h.parseID(c)
	if !ok {
		return
	}
	var req SetMembersRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c)
		return
	}
	read := h.canRead(c)
	opts := h.responseOptions(read)
	if !h.holds(c, userReadCode) {
		opts = append(opts, ForbidMemberAdditions())
	}
	out, err := h.svc.SetMembers(c.Request.Context(), h.actor(c), c.ClientIP(), c.Request.UserAgent(), id, req.UserIDs, opts...)
	if err != nil {
		response.Error(c, err)
		return
	}
	h.writeDetail(c, out, read)
}

// delete soft-deletes a user group and removes its memberships and data
// policies.
// @Summary  Delete user group
// @Tags     user-groups
// @Security BearerAuth
// @Produce  json
// @Param    id  path     int true "user group ID"
// @Success  200 {object} response.Envelope
// @Failure  400 {object} response.Envelope
// @Failure  401 {object} response.Envelope
// @Failure  403 {object} response.Envelope
// @Failure  404 {object} response.Envelope
// @Router   /system/user-groups/{id} [delete]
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
