package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	// Blank import registers the generated OpenAPI spec with swag at init time
	// so /swagger/* serves it. Regenerate via `make swag` whenever annotations
	// change — CI's `make swagger-diff` will catch drift otherwise.
	_ "github.com/ArkGravity/optimus/api/docs"
	"github.com/ArkGravity/optimus/internal/infra/config"
	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/log"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/infra/ratelimit"
	"github.com/ArkGravity/optimus/internal/infra/webui"
	"github.com/ArkGravity/optimus/internal/modules/apps/application"
	"github.com/ArkGravity/optimus/internal/modules/apps/helmclient"
	appsmodule "github.com/ArkGravity/optimus/internal/modules/apps/module"
	"github.com/ArkGravity/optimus/internal/modules/apps/release"
	apprepo "github.com/ArkGravity/optimus/internal/modules/apps/repo"
	assetsaccount "github.com/ArkGravity/optimus/internal/modules/assets/account"
	assetsmodule "github.com/ArkGravity/optimus/internal/modules/assets/module"
	assetsquery "github.com/ArkGravity/optimus/internal/modules/assets/query"
	assetsscope "github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/auth"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/credentials/vault"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy"
	"github.com/ArkGravity/optimus/internal/modules/docker"
	"github.com/ArkGravity/optimus/internal/modules/health"
	"github.com/ArkGravity/optimus/internal/modules/k8s"
	"github.com/ArkGravity/optimus/internal/modules/menu"
	"github.com/ArkGravity/optimus/internal/modules/permission"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/internal/modules/role"
	"github.com/ArkGravity/optimus/internal/modules/user"
	"github.com/ArkGravity/optimus/internal/modules/usergroup"
	"github.com/ArkGravity/optimus/web"
)

// @title           Optimus Admin API
// @version         1.0
// @description     Optimus operations platform API — platform, credentials, Kubernetes, Helm applications, inventory and Docker.
// @description     All authenticated endpoints expect `Authorization: Bearer <access_token>`.
// @host            localhost:8080
// @BasePath        /api/v1
// @schemes         http https
//
// @securityDefinitions.apikey BearerAuth
// @in   header
// @name Authorization
// @description Type "Bearer" followed by a space and the JWT access token.
func runServer(args []string) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath, "path to config")
	checkPerms := fs.Bool("check-permissions", false, "register permission codes and exit")
	_ = fs.Parse(args)

	abs, err := filepath.Abs(*cfgPath)
	if err != nil {
		fail("resolve config path", err)
	}
	cfg, err := config.Load(abs)
	if err != nil {
		fail("load config", err)
	}
	if err := cfg.ValidateStrict(); err != nil {
		fail("validate config", err)
	}

	// Vault master key: refuse to start without one (parallels the JWT secret
	// gate above). Done BEFORE opening the DB so misconfiguration fails fast.
	masterKey, err := vault.LoadKey(vault.Source{
		Env:  cfg.Vault.MasterKey,
		File: cfg.Vault.MasterKeyFile,
	})
	if err != nil {
		fail("load vault master key", err)
	}
	cipher, err := vault.NewCipher(masterKey)
	if err != nil {
		fail("build vault cipher", err)
	}

	logger := log.New(log.Options{Level: cfg.Log.Level, Format: cfg.Log.Format})
	logger.Info("optimus starting", "version", Version)

	gdb, err := db.Open(cfg.Database)
	if err != nil {
		fail("open db", err)
	}

	if _, err := permissions.Register(context.Background(), gdb, permissions.All); err != nil {
		fail("register permissions", err)
	}
	if *checkPerms {
		logger.Info("permissions registered, exiting due to -check-permissions")
		return
	}

	signer := crypto.NewJWTSigner(cfg.JWT.Secret)
	limiter := ratelimit.NewLoginLimiter(
		cfg.Auth.LoginRateLimit.PerIP,
		cfg.Auth.LoginRateLimit.Window,
		cfg.Auth.LoginRateLimit.Block,
	)
	authRepo := auth.NewRepo(gdb)
	authSvc := auth.NewService(authRepo, signer, limiter, auth.ServiceOptions{
		AccessTTL:  cfg.JWT.AccessTTL,
		RefreshTTL: cfg.JWT.RefreshTTL,
		BcryptCost: cfg.Auth.BcryptCost,
	})
	authHandler := auth.NewHandler(authSvc)

	// Permission cache TTL: 60s.
	permCache := rbac.NewPermissionCache(gdb, 60*time.Second)

	// userSvc is constructed before MeService because MeService depends on it
	// for /me writes (UpdateProfile / ChangePassword). The audit recorder is
	// shared so /me writes and /users writes audit through the same sink.
	auditRec := audit.NewRecorder(gdb)
	userSvc := user.NewService(user.NewRepo(gdb), permCache, auditRec, user.ServiceOptions{
		BcryptCost:    cfg.Auth.BcryptCost,
		AdminUsername: cfg.Boot.AdminUsername,
	})

	meSvc := rbac.NewMeService(gdb, permCache, userSvc)
	meHandler := rbac.NewHandler(meSvc)

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	if err := r.SetTrustedProxies(trimmed(cfg.Server.TrustedProxies)); err != nil {
		fail("set trusted proxies", err)
	}
	r.Use(middleware.RequestID())
	r.Use(middleware.Logger(logger))
	r.Use(middleware.Recover(logger))
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.CORS(cfg.CORS))
	r.Use(middleware.I18n(cfg.I18n))

	ui, err := webui.New(cfg.Server.WebDir, web.Dist())
	if err != nil {
		fail("load web ui", err)
	}
	if !ui.Built() {
		logger.Warn("web UI is not embedded; run `make web` before building or set server.web_dir")
	}
	r.NoRoute(ui.Handle)

	// Swagger UI: served at /swagger/index.html. The spec is bundled via the
	// blank import of github.com/ArkGravity/optimus/api/docs above.
	mountSwaggerRoutes(r)

	api := r.Group("/api/v1")

	// public
	(&health.Handler{DB: gdb, Version: Version}).Register(api)
	authHandler.Register(api.Group("/auth"))

	// authenticated
	protected := api.Group("")
	protected.Use(middleware.JWTAuth(signer), middleware.RequireActiveUser(permCache))
	meHandler.RegisterMe(protected)

	// module wiring: per-route RequirePermission via nested sub-groups so the
	// middleware runs BEFORE the handler (gin only chains middlewares supplied
	// at Group/Use; passing them as variadic args to GET/POST/... does not
	// guarantee they run first when handlers are registered separately).
	userHandler := user.NewHandler(userSvc)
	mountUserRoutes(protected, userHandler, permCache)

	roleSvc := role.NewService(role.NewRepo(gdb), permCache, auditRec)
	roleHandler := role.NewHandler(roleSvc)
	mountRoleRoutes(protected, roleHandler, permCache)

	// User groups carry only asset data policies; they never touch permCache
	// (the cache is used here only for the RequirePermission gates).
	userGroupSvc := usergroup.NewService(usergroup.NewRepo(gdb), auditRec)
	mountUserGroupRoutes(protected, usergroup.NewHandler(userGroupSvc, permCache.Get), permCache)

	// Data policies: grants are resolved per request (no cache), so policy
	// changes never touch permCache. Create and retarget lock the target
	// account row through the account repository.
	dataPolicySvc := datapolicy.NewService(datapolicy.NewRepo(gdb), assetsaccount.NewRepo(gdb),
		assetsscope.NewResolver(gdb), assetsquery.NewRepo(gdb), auditRec)
	mountDataPolicyRoutes(protected, datapolicy.NewHandler(dataPolicySvc, permCache.Get), permCache)

	permHandler := permission.NewHandler(gdb)
	mountPermissionRoutes(protected, permHandler, permCache)

	menuSvc := menu.NewService(menu.NewRepo(gdb), auditRec)
	menuHandler := menu.NewHandler(menuSvc)
	mountMenuRoutes(protected, menuHandler, permCache)

	auditSvc := audit.NewService(audit.NewRepo(gdb))
	auditHandler := audit.NewHandler(auditSvc)
	mountAuditRoutes(protected, auditHandler, permCache)

	// Credentials vault: 3 CRUD surfaces under /credentials, gated by the
	// 12 credentials:* permission codes. The exposed credsModule.Consumer is
	// the Go-only seam for downstream modules.
	credsModule := credentials.New(gdb, cipher, auditRec)
	credsModule.MountRoutes(protected, permCache)
	_ = credsModule.Consumer // referenced once so vet/staticcheck see it as live API

	// Kubernetes management: cluster CRUD + 13 read kinds + SSE pod logs.
	// Reuses credsModule.Consumer for kubeconfig fetch; emits audit via the
	// shared recorder.
	k8sModule := k8s.New(gdb, credsModule.Consumer, auditRec, permCache)
	k8sModule.MountRoutes(protected, permCache)

	// Docker management: SSH-connected hosts. SSH keys come through the
	// credentials Consumer; host passwords use the shared vault cipher.
	dockerModule := docker.New(gdb, cipher, credsModule.Consumer, credsModule.GitRepo, auditRec)
	credsModule.GitRepo.SetInUseCounter(dockerModule.ComposeApp.Repo())
	dockerModule.MountRoutes(protected, permCache)
	// Deployments interrupted by a previous process must not block their
	// applications; fail them before the HTTP server starts serving.
	if err := dockerModule.Start(context.Background()); err != nil {
		logger.Error("docker compose recovery", "err", err)
		os.Exit(1)
	}

	// Helm applications: chart-repo CRUD + application CRUD + helm-driven
	// release lifecycle. Wiring order matters because three cross-package
	// seams are post-construction:
	//   1. apprepo.Service ← application.Repo as InUseCounter (refuses
	//      chart-repo delete while applications still reference it).
	//   2. k8s/cluster.Service ← application.Repo as AppsApplicationCounter
	//      (refuses cluster delete while applications still reference it).
	//   3. application.Service ← release.Service as HelmStatusProbe +
	//      HelmInstalledChecker (decorates Get with live status, refuses
	//      application delete while the helm release still exists).
	//
	// release.Service's ChartLoader seam is wired at construction time via
	// apps.HelmChartLoader (which delegates to apprepo.Service.LoadChart) —
	// no cycle since apprepo.Service has no reference back to release.
	//
	// The vault cipher is the SAME instance the credentials module owns —
	// never construct a second AEAD; the apps/repo chart-repo password
	// re-uses the vault master key (see docs/architecture/credentials.md).
	appsRepoSvc := apprepo.NewService(apprepo.NewRepo(gdb), cipher, auditRec)
	appsAppRepo := application.NewRepo(gdb)
	appsAppSvc := application.NewService(appsAppRepo, auditRec)
	appsRepoSvc.SetInUseCounter(appsAppRepo)
	k8sModule.SetAppsCounter(appsAppRepo)

	helmFactory := helmclient.NewFactory(credsModule.Consumer, k8sModule.Cluster)
	appsRelSvc := release.NewService(helmFactory, appsAppSvc, &appsmodule.HelmChartLoader{Repo: appsRepoSvc}, auditRec)
	appsAppSvc.SetHelmStatusProbe(appsRelSvc)
	appsAppSvc.SetHelmInstalledChecker(appsRelSvc)

	appsModule := appsmodule.New(appsRepoSvc, appsAppSvc, appsRelSvc)
	appsModule.MountRoutes(protected, permCache)
	// Inventory: cloud-account CRUD, AWS discovery, read-only inventory,
	// sync-run history, scheduler, and the Go-only Consumer seam.
	assetsCtx, cancelAssets := context.WithCancel(context.Background())
	assetsModule := assetsmodule.Wire(assetsCtx, assetsmodule.Input{
		DB:                  gdb,
		Config:              cfg.Assets,
		Audit:               auditRec,
		CredentialsConsumer: credsModule.Consumer,
		Logger:              logger,
	})
	credsModule.CloudKey.SetAccountsInUseCounter(assetsModule.InUseCounter)
	assetsModule.MountRoutes(protected, permCache)

	srv := &http.Server{
		Addr:         fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
		Handler:      r,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
	}

	go func() {
		logger.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	logger.Info("shutting down")
	httpShutdownCtx, cancelHTTPShutdown := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	if err := srv.Shutdown(httpShutdownCtx); err != nil {
		logger.Error("shutdown", "err", err)
	}
	cancelHTTPShutdown()

	cancelAssets()
	assetsShutdownCtx, cancelAssetsShutdown := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	assetsShutdownErr := assetsModule.Shutdown(assetsShutdownCtx)
	cancelAssetsShutdown()
	if assetsShutdownErr != nil {
		// Do not close the DB underneath workers that did not drain. Returning
		// from main is the forced-shutdown path and lets the process reclaim it.
		logger.Error("assets shutdown", "err", assetsShutdownErr)
	}
	if sqlDB, _ := gdb.DB(); sqlDB != nil {
		closeDBIfDrained(assetsShutdownErr, sqlDB.Close)
	}
	logger.Info("stopped")
}

func closeDBIfDrained(assetsErr error, closeFn func() error) bool {
	if assetsErr != nil || closeFn == nil {
		return false
	}
	_ = closeFn()
	return true
}

func trimmed(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// mountUserRoutes mounts /users with per-route RBAC gates.
func mountUserRoutes(protected *gin.RouterGroup, h *user.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/users")

	rd := g.Group("", middleware.RequirePermission(cache, "system:user:read"))
	rd.GET("", h.HandleList())
	rd.GET("/:id", h.HandleGet())

	wr := g.Group("", middleware.RequirePermission(cache, "system:user:write"))
	wr.POST("", h.HandleCreate())
	wr.PUT("/:id", h.HandleUpdate())
	wr.PUT("/:id/roles", h.HandleSetRoles())
	wr.PUT("/:id/status", h.HandleSetStatus())

	rp := g.Group("", middleware.RequirePermission(cache, "system:user:reset_pass"))
	rp.PUT("/:id/password", h.HandleSetPassword())

	del := g.Group("", middleware.RequirePermission(cache, "system:user:delete"))
	del.DELETE("/:id", h.HandleDelete())
}

// mountRoleRoutes mounts /roles with per-route RBAC gates.
func mountRoleRoutes(protected *gin.RouterGroup, h *role.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/roles")

	rd := g.Group("", middleware.RequirePermission(cache, "system:role:read"))
	rd.GET("", h.HandleList())
	rd.GET("/:id", h.HandleGet())

	wr := g.Group("", middleware.RequirePermission(cache, "system:role:write"))
	wr.POST("", h.HandleCreate())
	wr.PUT("/:id", h.HandleUpdate())
	wr.PUT("/:id/permissions", h.HandleSetPermissions())

	del := g.Group("", middleware.RequirePermission(cache, "system:role:delete"))
	del.DELETE("/:id", h.HandleDelete())
}

// mountUserGroupRoutes mounts /system/user-groups with per-route RBAC gates.
func mountUserGroupRoutes(protected *gin.RouterGroup, h *usergroup.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/system/user-groups")

	rd := g.Group("", middleware.RequirePermission(cache, "system:user_group:read"))
	rd.GET("", h.HandleList())
	rd.GET("/:id", h.HandleGet())

	wr := g.Group("", middleware.RequirePermission(cache, "system:user_group:write"))
	wr.POST("", h.HandleCreate())
	wr.PUT("/:id", h.HandleUpdate())
	wr.PUT("/:id/members", h.HandleSetMembers())

	del := g.Group("", middleware.RequirePermission(cache, "system:user_group:delete"))
	del.DELETE("/:id", h.HandleDelete())
}

// mountDataPolicyRoutes mounts /system/data-policies with per-route RBAC
// gates. Preview is a write-gated POST: it evaluates a draft policy.
func mountDataPolicyRoutes(protected *gin.RouterGroup, h *datapolicy.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/system/data-policies")

	rd := g.Group("", middleware.RequirePermission(cache, "system:data_policy:read"))
	rd.GET("", h.HandleList())
	rd.GET("/options/accounts", h.HandleAccountOptions())
	rd.GET("/options/subjects", h.HandleSubjectOptions())
	rd.GET("/effective", h.HandleEffective())
	rd.GET("/:id", h.HandleGet())

	wr := g.Group("", middleware.RequirePermission(cache, "system:data_policy:write"))
	wr.POST("", h.HandleCreate())
	wr.POST("/preview", h.HandlePreview())
	wr.PUT("/:id", h.HandleUpdate())

	del := g.Group("", middleware.RequirePermission(cache, "system:data_policy:delete"))
	del.DELETE("/:id", h.HandleDelete())
}

// mountPermissionRoutes mounts the read-only /permissions endpoint.
func mountPermissionRoutes(protected *gin.RouterGroup, h *permission.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/permissions")
	rd := g.Group("", middleware.RequirePermission(cache, "system:permission:read"))
	rd.GET("", h.HandleList())
}

// mountMenuRoutes mounts /menus with per-route RBAC gates.
func mountMenuRoutes(protected *gin.RouterGroup, h *menu.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/menus")

	rd := g.Group("", middleware.RequirePermission(cache, "system:menu:read"))
	rd.GET("", h.HandleTree())

	wr := g.Group("", middleware.RequirePermission(cache, "system:menu:write"))
	wr.POST("", h.HandleCreate())
	wr.PUT("/:id", h.HandleUpdate())

	del := g.Group("", middleware.RequirePermission(cache, "system:menu:delete"))
	del.DELETE("/:id", h.HandleDelete())
}

// mountAuditRoutes mounts the read-only /audit-logs endpoint.
func mountAuditRoutes(protected *gin.RouterGroup, h *audit.Handler, cache *rbac.PermissionCache) {
	g := protected.Group("/audit-logs")
	rd := g.Group("", middleware.RequirePermission(cache, "system:audit:read"))
	rd.GET("", h.HandleList())
}
