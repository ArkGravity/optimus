package composeapp

import (
	"strconv"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) HandleList() gin.HandlerFunc   { return h.list }
func (h *Handler) HandleGet() gin.HandlerFunc    { return h.get }
func (h *Handler) HandleCreate() gin.HandlerFunc { return h.create }
func (h *Handler) HandleUpdate() gin.HandlerFunc { return h.update }
func (h *Handler) HandlePutEnv() gin.HandlerFunc { return h.putEnv }
func (h *Handler) HandleStatus() gin.HandlerFunc { return h.status }
func (h *Handler) HandleFiles() gin.HandlerFunc  { return h.files }

// HandleRepoDirs serves Compose directory discovery for the application form.
func (h *Handler) HandleRepoDirs() gin.HandlerFunc { return h.repoDirs }

func actor(c *gin.Context) uint64 { return c.GetUint64(middleware.CtxKeyUserID) }

func bindError(c *gin.Context, err error) {
	response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", err.Error()))
}

// list returns a paginated set of compose applications (stored values only).
// @Summary  List Docker compose applications
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    page      query int    false "page (default 1)"
// @Param    page_size query int    false "page size (default 20)"
// @Param    search    query string false "name / description / project substring"
// @Param    repo_id   query int    false "filter by Git repository"
// @Param    host_id   query int    false "filter by Docker host"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps [get]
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

// get returns one compose application. Environment values are never returned.
// @Summary  Get Docker compose application
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "application ID"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id} [get]
func (h *Handler) get(c *gin.Context) {
	id, ok := host.ParseID(c)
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

// create registers a compose application after checking the branch and the
// project name on the target host.
// @Summary  Create Docker compose application
// @Tags     docker
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    body body CreateRequest true "application payload"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps [post]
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

// update patches a compose application. Host and project name are immutable
// once the application has been deployed.
// @Summary  Update Docker compose application
// @Tags     docker
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path int           true "application ID"
// @Param    body body UpdateRequest true "application payload"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id} [put]
func (h *Handler) update(c *gin.Context) {
	id, ok := host.ParseID(c)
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

// putEnv merges changes into the environment variables (set and unset keys).
// Values are write-only; the response lists key names and the revision.
// @Summary  Update Docker compose application environment
// @Tags     docker
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path int           true "application ID"
// @Param    body body PutEnvRequest true "variables"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id}/env [put]
func (h *Handler) putEnv(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	var req PutEnvRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		bindError(c, err)
		return
	}
	out, err := h.svc.PutEnv(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id, req.Set, req.Unset)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// status computes the live status (Git head, env revision, runtime).
// @Summary  Get Docker compose application status
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id path int true "application ID"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id}/status [get]
func (h *Handler) status(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	out, err := h.svc.Status(c.Request.Context(), actor(c), id)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// files reads the Compose files from Git at head, the deployed SHA or a SHA.
// @Summary  Read Docker compose application files
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id  path  int    true  "application ID"
// @Param    ref query string false "head (default), deployed or a 40-character commit SHA"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id}/files [get]
func (h *Handler) files(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	out, err := h.svc.Files(c.Request.Context(), actor(c), id, c.Query("ref"))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// repoDirs lists directories containing a Compose file at a branch head of a
// Credentials Git repository.
// @Summary  List Compose directories of a Git repository branch
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    repo_id query int    true "Git repository ID"
// @Param    branch  query string true "branch name"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/repo-dirs [get]
func (h *Handler) repoDirs(c *gin.Context) {
	repoID, err := strconv.ParseUint(c.Query("repo_id"), 10, 64)
	if err != nil || repoID == 0 {
		response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid repo_id"))
		return
	}
	out, err := h.svc.RepoDirs(c.Request.Context(), actor(c), repoID, c.Query("branch"))
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}
