package gitrepo

import (
	"strconv"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) HandleList() gin.HandlerFunc        { return h.list }
func (h *Handler) HandleGet() gin.HandlerFunc         { return h.get }
func (h *Handler) HandleCreate() gin.HandlerFunc      { return h.create }
func (h *Handler) HandleUpdate() gin.HandlerFunc      { return h.update }
func (h *Handler) HandleDelete() gin.HandlerFunc      { return h.delete }
func (h *Handler) HandleProbe() gin.HandlerFunc       { return h.probe }
func (h *Handler) HandleTest() gin.HandlerFunc        { return h.test }
func (h *Handler) HandleRetrust() gin.HandlerFunc     { return h.retrust }
func (h *Handler) HandleBranches() gin.HandlerFunc    { return h.branches }
func (h *Handler) HandleComposeDirs() gin.HandlerFunc { return h.composeDirs }

func actor(c *gin.Context) uint64 { return c.GetUint64(middleware.CtxKeyUserID) }

func bindError(c *gin.Context, err error) {
	response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", err.Error()))
}

// list returns a paginated set of Git repositories.
// @Summary  List Git repositories
// @Tags     credentials
// @Security BearerAuth
// @Produce  json
// @Param    page      query int    false "page (default 1)"
// @Param    page_size query int    false "page size (default 20)"
// @Param    search    query string false "name / description / URL substring"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos [get]
func (h *Handler) list(c *gin.Context) {
	var q ListQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	out, err := h.svc.List(c.Request.Context(), q)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// get returns one Git repository. The token is never returned.
// @Summary  Get Git repository
// @Tags     credentials
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "repository ID"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/{id} [get]
func (h *Handler) get(c *gin.Context) {
	id, ok := parseID(c)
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

// create probes and stores a Git repository. Tokens are sealed and never returned.
// @Summary  Create Git repository
// @Tags     credentials
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body CreateRequest true "repository payload"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos [post]
func (h *Handler) create(c *gin.Context) {
	var req CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		bindError(c, err)
		return
	}
	out, err := h.svc.Create(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// update patches a Git repository. An omitted token keeps the stored one.
// @Summary  Update Git repository
// @Tags     credentials
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path int           true "repository ID"
// @Param    body body UpdateRequest true "repository payload"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/{id} [put]
func (h *Handler) update(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		bindError(c, err)
		return
	}
	out, err := h.svc.Update(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// delete soft-deletes a Git repository unless compose applications use it.
// @Summary  Delete Git repository
// @Tags     credentials
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "repository ID"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/{id} [delete]
func (h *Handler) delete(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id); err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

// probe checks submitted parameters against the remote without saving.
// @Summary  Probe Git repository
// @Tags     credentials
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body ProbeRequest true "connection parameters"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/probe [post]
func (h *Handler) probe(c *gin.Context) {
	var req ProbeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		bindError(c, err)
		return
	}
	out, err := h.svc.Probe(c.Request.Context(), actor(c), req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// test checks the saved repository and persists the outcome.
// @Summary  Test Git repository
// @Tags     credentials
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "repository ID"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/{id}/test [post]
func (h *Handler) test(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	out, err := h.svc.Test(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// retrust clears the pinned SSH host key.
// @Summary  Re-trust Git repository SSH key
// @Tags     credentials
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "repository ID"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/{id}/retrust [post]
func (h *Handler) retrust(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	if err := h.svc.Retrust(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id); err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

// branches lists the advertised branches and default branch.
// @Summary  List Git repository branches
// @Tags     credentials
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "repository ID"
// @Success  200 {object} response.Envelope
// @Router   /credentials/git-repos/{id}/branches [get]
func (h *Handler) branches(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	out, err := h.svc.Branches(c.Request.Context(), actor(c), id)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// composeDirs lists directories containing a Compose file at the branch head.
// @Summary  List Compose directories of a Git repository branch
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id     path  int    true "repository ID"
// @Param    branch query string true "branch name"
// @Success  200 {object} response.Envelope
// @Router   /docker/git-repos/{id}/compose-dirs [get]
func (h *Handler) composeDirs(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	out, err := h.svc.ComposeDirs(c.Request.Context(), actor(c), id, c.Query("branch"))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// parseID reads the :id path parameter, writing a bad-request error on failure.
func parseID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid id"))
		return 0, false
	}
	return id, true
}
