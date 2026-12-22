package credentials

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials/cloudkey"
	"github.com/ArkGravity/optimus/internal/modules/credentials/gitrepo"
	"github.com/ArkGravity/optimus/internal/modules/credentials/kubeconfig"
	"github.com/ArkGravity/optimus/internal/modules/credentials/sshkey"
	"github.com/ArkGravity/optimus/internal/modules/credentials/vault"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// Module bundles the credential feature services and exposes a Consumer for
// downstream sub-projects. GitRepo is also the Git access service consumers
// call (Meta, Remote, Checkout); it never returns secret material.
type Module struct {
	SSH        *sshkey.Service
	Kubeconfig *kubeconfig.Service
	CloudKey   *cloudkey.Service
	GitRepo    *gitrepo.Service
	Consumer   Consumer

	sshHandler *sshkey.Handler
	kcHandler  *kubeconfig.Handler
	ckHandler  *cloudkey.Handler
	gitHandler *gitrepo.Handler
}

// New constructs the module. cipher must be a real *vault.Cipher (or test fake).
func New(db *gorm.DB, cipher *vault.Cipher, rec *audit.Recorder) *Module {
	ssvc := sshkey.NewService(sshkey.NewRepo(db), cipher, rec)
	ksvc := kubeconfig.NewService(kubeconfig.NewRepo(db), cipher, rec)
	csvc := cloudkey.NewService(cloudkey.NewRepo(db), cipher, rec)
	gsvc := gitrepo.NewService(gitrepo.NewRepo(db), cipher, ssvc, rec)
	return &Module{
		SSH:        ssvc,
		Kubeconfig: ksvc,
		CloudKey:   csvc,
		GitRepo:    gsvc,
		Consumer:   NewConsumer(ssvc, ksvc, csvc),
		sshHandler: sshkey.NewHandler(ssvc),
		kcHandler:  kubeconfig.NewHandler(ksvc),
		ckHandler:  cloudkey.NewHandler(csvc),
		gitHandler: gitrepo.NewHandler(gsvc),
	}
}

// crudHandler is the shape every credential-feature handler exposes for
// route mounting. Defined here (not at each sub-package) because the only
// caller is MountRoutes below.
type crudHandler interface {
	HandleList() gin.HandlerFunc
	HandleGet() gin.HandlerFunc
	HandleCreate() gin.HandlerFunc
	HandleUpdate() gin.HandlerFunc
	HandleDelete() gin.HandlerFunc
}

// MountRoutes wires all three CRUD surfaces under /credentials with per-route
// RBAC gates per credential type. Call from cmd/optimus/server.go inside the protected
// router group (after JWTAuth middleware).
func (m *Module) MountRoutes(protected *gin.RouterGroup, cache *rbac.PermissionCache) {
	mount := func(path, resource string, h crudHandler) {
		g := protected.Group("/credentials/" + path)

		rd := g.Group("", middleware.RequirePermission(cache, "credentials:"+resource+":read"))
		rd.GET("", h.HandleList())
		rd.GET("/:id", h.HandleGet())

		wr := g.Group("", middleware.RequirePermission(cache, "credentials:"+resource+":write"))
		wr.POST("", h.HandleCreate())
		wr.PUT("/:id", h.HandleUpdate())

		del := g.Group("", middleware.RequirePermission(cache, "credentials:"+resource+":delete"))
		del.DELETE("/:id", h.HandleDelete())
	}
	mount("ssh-keys", "ssh_key", m.sshHandler)
	mount("kubeconfigs", "kubeconfig", m.kcHandler)
	mount("cloud-keys", "cloud_key", m.ckHandler)
	m.mountGitRepos(protected, cache)
}

// mountGitRepos registers /credentials/git-repos. Test and Re-trust change the
// pinned host key, so they need write.
func (m *Module) mountGitRepos(protected *gin.RouterGroup, cache *rbac.PermissionCache) {
	g := protected.Group("/credentials/git-repos")

	rd := g.Group("", middleware.RequirePermission(cache, "credentials:git_repo:read"))
	rd.GET("", m.gitHandler.HandleList())
	rd.GET("/:id", m.gitHandler.HandleGet())
	rd.GET("/:id/branches", m.gitHandler.HandleBranches())

	wr := g.Group("", middleware.RequirePermission(cache, "credentials:git_repo:write"))
	wr.POST("", m.gitHandler.HandleCreate())
	wr.POST("/probe", m.gitHandler.HandleProbe())
	wr.PUT("/:id", m.gitHandler.HandleUpdate())
	wr.POST("/:id/test", m.gitHandler.HandleTest())
	wr.POST("/:id/retrust", m.gitHandler.HandleRetrust())

	del := g.Group("", middleware.RequirePermission(cache, "credentials:git_repo:delete"))
	del.DELETE("/:id", m.gitHandler.HandleDelete())
}
