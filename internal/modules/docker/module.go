// Package docker is the composition root for Docker management: SSH-connected
// host metadata plus live Engine operations over each host's Unix socket.
package docker

import (
	"context"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/credentials/gitrepo"
	"github.com/ArkGravity/optimus/internal/modules/credentials/sshkey"
	"github.com/ArkGravity/optimus/internal/modules/docker/composeapp"
	"github.com/ArkGravity/optimus/internal/modules/docker/container"
	"github.com/ArkGravity/optimus/internal/modules/docker/deploy"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
	"github.com/ArkGravity/optimus/internal/modules/docker/image"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// Module bundles the Docker services and handlers for one MountRoutes call.
type Module struct {
	// Host exposes host CRUD and Connect for live Engine verticals.
	Host      *host.Service
	Image     *image.Service
	Container *container.Service
	// GitRepo, ComposeApp and Deploy back the compose GitOps API.
	GitRepo    *gitrepo.Service
	ComposeApp *composeapp.Service
	Deploy     *deploy.Runner

	gitHandler       *gitrepo.Handler
	appHandler       *composeapp.Handler
	deployHandler    *deploy.Handler
	hostHandler      *host.Handler
	imageHandler     *image.Handler
	containerHandler *container.Handler
}

// New wires the module. cipher is the shared vault cipher; consumer is the
// credentials seam used to read SSH keys.
func New(db *gorm.DB, cipher host.Cipher, consumer credentials.Consumer, rec *audit.Recorder) *Module {
	hostSvc := host.NewService(host.NewRepo(db), cipher, consumer, nil, rec)
	imageSvc := image.NewService(hostSvc.Connect, rec)
	containerSvc := container.NewService(hostSvc.Connect, rec)
	gitSvc := gitrepo.NewService(gitrepo.NewRepo(db), cipher, consumerKeys{consumer}, rec)
	appRepo := composeapp.NewRepo(db)
	gitSvc.SetInUseCounter(appRepo)
	appSvc := composeapp.NewService(appRepo, gitSvc, hostSvc, cipher, rec)
	runner := deploy.NewRunner(deploy.NewRepo(db, appRepo, rec), hostSvc, gitSvc, appSvc, cipher)
	return &Module{
		Host:             hostSvc,
		Image:            imageSvc,
		Container:        containerSvc,
		GitRepo:          gitSvc,
		ComposeApp:       appSvc,
		Deploy:           runner,
		gitHandler:       gitrepo.NewHandler(gitSvc),
		appHandler:       composeapp.NewHandler(appSvc),
		deployHandler:    deploy.NewHandler(runner),
		hostHandler:      host.NewHandler(hostSvc),
		imageHandler:     image.NewHandler(imageSvc),
		containerHandler: container.NewHandler(containerSvc),
	}
}

// Start performs boot-time recovery: deployments left pending or running by a
// previous process are marked failed so their applications are not blocked.
// Call it after migrations and before the HTTP server accepts requests.
func (m *Module) Start(ctx context.Context) error {
	return m.Deploy.FailInterrupted(ctx)
}

// MountRoutes registers /docker routes under the JWT-protected group.
// Connection tests only refresh probe metadata, so they share the read gate.
func (m *Module) MountRoutes(protected *gin.RouterGroup, cache *rbac.PermissionCache) {
	hosts := protected.Group("/docker/hosts")

	rd := hosts.Group("", middleware.RequirePermission(cache, "docker:environment:read"))
	rd.GET("", m.hostHandler.HandleList())
	rd.GET("/:id", m.hostHandler.HandleGet())
	rd.POST("/:id/test", m.hostHandler.HandleTest())
	rd.GET("/:id/images", m.imageHandler.HandleList())
	rd.GET("/:id/containers", m.containerHandler.HandleList())
	rd.GET("/:id/containers/:containerId", m.containerHandler.HandleGet())

	wr := hosts.Group("", middleware.RequirePermission(cache, "docker:environment:write"))
	wr.POST("", m.hostHandler.HandleCreate())
	wr.POST("/probe", m.hostHandler.HandleProbe())
	wr.POST("/:id/retrust", m.hostHandler.HandleRetrust())
	wr.PUT("/:id", m.hostHandler.HandleUpdate())
	wr.DELETE("/:id", m.hostHandler.HandleDelete())
	wr.DELETE("/:id/images/:imageId", m.imageHandler.HandleDelete())
	wr.POST("/:id/images/prune", m.imageHandler.HandlePrune())
	wr.POST("/:id/containers/:containerId/start", m.containerHandler.HandleStart())
	wr.POST("/:id/containers/:containerId/stop", m.containerHandler.HandleStop())
	wr.POST("/:id/containers/:containerId/restart", m.containerHandler.HandleRestart())
	wr.DELETE("/:id/containers/:containerId", m.containerHandler.HandleDelete())

	m.mountCompose(protected, cache)
}

// mountCompose registers the compose GitOps routes. Every route needs
// docker:environment:read; compose permissions are layered with nested groups.
func (m *Module) mountCompose(protected *gin.RouterGroup, cache *rbac.PermissionCache) {
	env := protected.Group("/docker", middleware.RequirePermission(cache, "docker:environment:read"))

	read := env.Group("", middleware.RequirePermission(cache, "docker:compose:read"))
	read.GET("/git-repos", m.gitHandler.HandleList())
	read.GET("/git-repos/:id", m.gitHandler.HandleGet())
	read.GET("/git-repos/:id/branches", m.gitHandler.HandleBranches())
	read.GET("/git-repos/:id/compose-dirs", m.gitHandler.HandleComposeDirs())
	read.GET("/compose-apps", m.appHandler.HandleList())
	read.GET("/compose-apps/:id", m.appHandler.HandleGet())
	read.GET("/compose-apps/:id/status", m.appHandler.HandleStatus())
	read.GET("/compose-apps/:id/files", m.appHandler.HandleFiles())
	read.GET("/compose-apps/:id/deployments", m.deployHandler.HandleList())
	read.GET("/compose-apps/:id/deployments/:depId", m.deployHandler.HandleGet())

	// Test pins the Git host key on first use, so it is a write operation.
	write := read.Group("", middleware.RequirePermission(cache, "docker:compose:write"))
	write.POST("/git-repos", m.gitHandler.HandleCreate())
	write.POST("/git-repos/probe", m.gitHandler.HandleProbe())
	write.POST("/git-repos/:id/test", m.gitHandler.HandleTest())
	write.POST("/git-repos/:id/retrust", m.gitHandler.HandleRetrust())
	write.PUT("/git-repos/:id", m.gitHandler.HandleUpdate())
	write.DELETE("/git-repos/:id", m.gitHandler.HandleDelete())
	write.POST("/compose-apps", m.appHandler.HandleCreate())
	write.PUT("/compose-apps/:id", m.appHandler.HandleUpdate())
	write.PUT("/compose-apps/:id/env", m.appHandler.HandlePutEnv())

	dep := read.Group("", middleware.RequirePermission(cache, "docker:compose:deploy"))
	dep.POST("/compose-apps/:id/deployments", m.deployHandler.HandleCreate())

	// Deleting an application stops its project, so it needs write and deploy.
	del := write.Group("", middleware.RequirePermission(cache, "docker:compose:deploy"))
	del.DELETE("/compose-apps/:id", m.deployHandler.HandleDeleteApp())
}

// consumerKeys adapts the credentials Consumer to gitrepo.SSHKeyConsumer.
type consumerKeys struct{ c credentials.Consumer }

func (a consumerKeys) Consume(ctx context.Context, actor *uint64, id uint64, purpose string) (*sshkey.ConsumeRecord, error) {
	if actor != nil {
		ctx = credentials.WithActor(ctx, *actor)
	}
	k, err := a.c.GetSSHKey(ctx, id, purpose)
	if err != nil {
		return nil, err
	}
	return &sshkey.ConsumeRecord{Name: k.Name, Username: k.Username, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, nil
}
