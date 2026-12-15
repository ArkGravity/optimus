package deploy

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
)

// teardownWriteBudget covers the teardown budget plus finalization.
const teardownWriteBudget = compose.TeardownTimeout + 30*time.Second

type Handler struct {
	r *Runner
}

func NewHandler(r *Runner) *Handler { return &Handler{r: r} }

func (h *Handler) HandleList() gin.HandlerFunc      { return h.list }
func (h *Handler) HandleGet() gin.HandlerFunc       { return h.get }
func (h *Handler) HandleCreate() gin.HandlerFunc    { return h.create }
func (h *Handler) HandleDeleteApp() gin.HandlerFunc { return h.deleteApp }

func actor(c *gin.Context) uint64 { return c.GetUint64(middleware.CtxKeyUserID) }

func badRequest(c *gin.Context) {
	response.Error(c, apperr.New(apperr.CodeBadRequest, "common.bad_request", "invalid id"))
}

// list returns the deployment history of an application, newest first.
// Output is omitted; fetch one deployment for it.
// @Summary  List Docker compose deployments
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id        path  int true  "application ID"
// @Param    page      query int false "page (default 1)"
// @Param    page_size query int false "page size (default 20)"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id}/deployments [get]
func (h *Handler) list(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	var q ListQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	out, err := h.r.List(c.Request.Context(), id, q)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// get returns one deployment with its redacted output.
// @Summary  Get Docker compose deployment
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id    path int true "application ID"
// @Param    depId path int true "deployment ID"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id}/deployments/{depId} [get]
func (h *Handler) get(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	depID, err := strconv.ParseUint(c.Param("depId"), 10, 64)
	if err != nil || depID == 0 {
		badRequest(c)
		return
	}
	out, err := h.r.Get(c.Request.Context(), id, depID)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// create starts an up, pull or down deployment and returns it as pending;
// poll the deployment for the result.
// @Summary  Create Docker compose deployment
// @Tags     docker
// @Security BearerAuth
// @Accept   json
// @Produce  json
// @Param    id   path int           true "application ID"
// @Param    body body CreateRequest true "deployment request"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id}/deployments [post]
func (h *Handler) create(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	var req CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid deployment request"))
		return
	}
	out, err := h.r.Enqueue(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}

// deleteApp deletes a compose application. teardown (default) runs down and
// removes the delivered files; detach only removes it from Optimus and
// leaves the project running.
// @Summary  Delete Docker compose application
// @Tags     docker
// @Security BearerAuth
// @Produce  json
// @Param    id              path  int    true  "application ID"
// @Param    mode            query string false "teardown (default) or detach"
// @Param    remove_volumes  query bool   false "also remove named volumes (teardown only)"
// @Param    confirm_project query string false "project name; required with remove_volumes"
// @Success  200 {object} response.Envelope
// @Router   /docker/compose-apps/{id} [delete]
func (h *Handler) deleteApp(c *gin.Context) {
	id, ok := host.ParseID(c)
	if !ok {
		return
	}
	var req DeleteRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.Error(c, apperr.New(apperr.CodeValidation, "common.validation", "invalid query parameters"))
		return
	}
	// The synchronous teardown may outlive the server WriteTimeout (15 s);
	// extend this response's deadline past the teardown budget.
	if err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(teardownWriteBudget)); err != nil {
		slog.WarnContext(c.Request.Context(), "docker compose: cannot extend write deadline for delete")
	}
	out, err := h.r.Teardown(c.Request.Context(), actor(c), c.ClientIP(), c.Request.UserAgent(), id, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Success(c, out)
}
