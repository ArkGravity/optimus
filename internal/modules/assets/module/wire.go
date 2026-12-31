package module

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/config"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets"
	"github.com/ArkGravity/optimus/internal/modules/assets/account"
	"github.com/ArkGravity/optimus/internal/modules/assets/account/inuse"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	assetdatabase "github.com/ArkGravity/optimus/internal/modules/assets/database"
	asseterrs "github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/firewall"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/instance"
	"github.com/ArkGravity/optimus/internal/modules/assets/overview"
	aliyunprovider "github.com/ArkGravity/optimus/internal/modules/assets/providers/aliyun"
	awsprovider "github.com/ArkGravity/optimus/internal/modules/assets/providers/aws"
	gcpprovider "github.com/ArkGravity/optimus/internal/modules/assets/providers/gcp"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/related"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/search"
	"github.com/ArkGravity/optimus/internal/modules/assets/securitygroup"
	"github.com/ArkGravity/optimus/internal/modules/assets/subnet"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/vpc"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

const defaultAWSRequestTimeout = 30 * time.Second

type Input struct {
	DB                  *gorm.DB
	Config              config.AssetsConfig
	Audit               *audit.Recorder
	CredentialsConsumer assetsync.CloudKeyConsumer
	Logger              *slog.Logger
	ClientFactory       assetsync.ClientFactory
	Fetcher             assetsync.Fetcher
	AWSIdentity         awsprovider.Identity
	RegionCatalogs      map[string]account.RegionCatalog
	ProviderRegistry    *assetsync.Registry
}

type Module struct {
	Consumer      assets.Consumer
	InUseCounter  inuse.Counter
	Engine        *assetsync.Engine
	CronScheduler *cron.Cron

	accountHandler       *account.Handler
	instanceHandler      *instance.Handler
	firewallHandler      *firewall.Handler
	vpcHandler           *vpc.Handler
	subnetHandler        *subnet.Handler
	securityGroupHandler *securitygroup.Handler
	databaseHandler      *assetdatabase.Handler
	runsHandler          *runs.Handler
	searchHandler        *search.Handler
	historyHandler       *history.Handler
	relatedHandler       *related.Handler
	overviewHandler      *overview.Handler
	scopeResolver        *scope.Resolver
	cancel               context.CancelFunc
	workers              workerGroup
}

// healthRunningGrace extends the sync timeout into the legacy expiry bound:
// a run without expires_at reads interrupted (runs, health, rounds) and is
// reaped once started_at + timeout + grace has passed.
const healthRunningGrace = 5 * time.Minute

// runReaper is replaced by tests; production uses the blocking reaper loop.
var runReaper = assetsync.RunReaper

func Wire(rootCtx context.Context, in Input) *Module {
	moduleCtx, cancel := context.WithCancel(rootCtx)
	accountService := account.NewService(account.NewRepo(in.DB), in.Audit, in.CredentialsConsumer)
	timeout := normalizeRequestTimeout(in.Config.RequestTimeout)
	accountTimeout := in.Config.SyncTimeout
	if accountTimeout <= 0 {
		accountTimeout = assetsync.DefaultAccountTimeout
	}
	accountService.SetRegionCatalogs(regionCatalogs(in, timeout))
	// The legacy expiry bound equals the health bound of this process.
	runsRepo := runs.NewRepo(in.DB).WithLegacyBound(accountTimeout + healthRunningGrace)
	accountService.SetLastRoundReader(lastRoundReader(runsRepo))
	registry := providerRegistry(in, timeout)
	engine := assetsync.NewProviderEngine(in.DB, runsRepo, registry, in.CredentialsConsumer, timeout, accountTimeout)
	engine.SetLogger(in.Logger)
	// One recorder (the kill switch) is shared by every change writer.
	changeRecorder := changes.NewRecorder(in.Config.ChangeRecordsEnabled)
	engine.SetChangeRecorder(changeRecorder)
	accountService.SetChangeRecorder(changeRecorder)

	// One history repository serves the history and overview reads.
	historyRepo := history.NewRepo(in.DB)
	historyFacts := history.FactsConfig{
		RecordingEnabled: in.Config.ChangeRecordsEnabled,
		RetentionDays:    in.Config.ChangeRetentionDays,
	}
	module := &Module{
		Consumer:             assets.NewConsumer(in.DB),
		firewallHandler:      firewall.NewHandler(firewall.NewService(firewall.NewRepo(in.DB))),
		InUseCounter:         inuse.New(in.DB),
		Engine:               engine,
		instanceHandler:      instance.NewHandler(instance.NewService(instance.NewRepo(in.DB))),
		vpcHandler:           vpc.NewHandler(vpc.NewService(vpc.NewRepo(in.DB))),
		subnetHandler:        subnet.NewHandler(subnet.NewService(subnet.NewRepo(in.DB))),
		securityGroupHandler: securitygroup.NewHandler(securitygroup.NewService(securitygroup.NewRepo(in.DB))),
		databaseHandler:      assetdatabase.NewHandler(assetdatabase.NewService(assetdatabase.NewRepo(in.DB))),
		runsHandler:          runs.NewHandler(runs.NewService(runsRepo).WithHealth(runsRepo).WithRounds(runsRepo)),
		searchHandler:        search.NewHandler(search.NewService(query.NewRepo(in.DB))),
		historyHandler:       history.NewHandler(history.NewService(historyRepo, historyFacts)),
		relatedHandler:       related.NewHandler(related.NewService(related.Deps{DB: in.DB})),
		overviewHandler: overview.NewHandler(overview.NewService(overview.Deps{
			Snapshot: historyRepo,
			Counts:   query.NewRepo(in.DB),
			Accounts: overview.NewRepo(in.DB),
			Rounds:   runsRepo,
			History:  historyRepo,
			Facts:    historyFacts,
		})),
		scopeResolver: scope.NewResolver(in.DB),
		cancel:        cancel,
	}
	module.accountHandler = account.NewHandler(accountService)
	// A nil logger falls back to slog.Default().
	module.historyHandler.SetLogger(in.Logger)
	module.overviewHandler.SetLogger(in.Logger)
	module.accountHandler.SetTriggerSync(newManualSyncTrigger(moduleCtx, accountService, engine, in.Logger, &module.workers, accountTimeout))
	// The reaper runs at start (asynchronously, never blocking startup) and
	// every ReapInterval; shutdown waits for it with the other workers.
	if module.workers.add() {
		go func() {
			defer module.workers.done()
			runReaper(moduleCtx, engine, in.Logger, assetsync.ReapInterval)
		}()
	}
	module.CronScheduler = assetsync.StartScheduler(moduleCtx, assetsync.Config{
		SyncCron:          in.Config.SyncCron,
		StartupDelay:      in.Config.SyncStartupDelay,
		RetentionDays:     in.Config.SyncRunRetentionDays,
		AWSRequestTimeout: normalizeRequestTimeout(in.Config.AWSRequestTimeout),
		// Change retention is independent of run retention.
		ChangeRetentionDays: in.Config.ChangeRetentionDays,
		PruneChanges: func(ctx context.Context, retentionDays int) (int64, error) {
			return changes.Prune(ctx, in.DB, retentionDays)
		},
	}, engine, in.Logger)
	return module
}

// lastRoundReader adapts the rounds repository to the account payload: the
// read runs on the account service's handle (the pool or its write
// transaction).
func lastRoundReader(repo *runs.Repo) account.LastRoundReader {
	return func(ctx context.Context, db *gorm.DB, g scope.Grants, accountIDs []uint64) (map[uint64]account.LastRound, error) {
		briefs, err := repo.LatestRoundsTx(ctx, db, g, accountIDs)
		if err != nil {
			return nil, err
		}
		out := make(map[uint64]account.LastRound, len(briefs))
		for id, b := range briefs {
			out[id] = account.LastRound{RoundID: b.RoundID, State: b.State, Coverage: b.Coverage, StartedAt: b.StartedAt}
		}
		return out, nil
	}
}

func regionCatalogs(in Input, timeout time.Duration) map[string]account.RegionCatalog {
	catalogs := map[string]account.RegionCatalog{
		"aws":    awsprovider.RegionCatalog{Timeout: normalizeRequestTimeout(in.Config.AWSRequestTimeout)},
		"aliyun": aliyunprovider.RegionCatalog{Timeout: timeout},
		"gcp":    gcpprovider.RegionCatalog{Timeout: timeout},
	}
	for name, catalog := range in.RegionCatalogs {
		catalogs[name] = catalog
	}
	return catalogs
}

func providerRegistry(in Input, timeout time.Duration) *assetsync.Registry {
	if in.ProviderRegistry != nil {
		return in.ProviderRegistry
	}
	// Providers are assembled here, never by the shared engine.
	registry, _ := assetsync.NewRegistry(
		awsprovider.New(awsprovider.Options{ClientFactory: in.ClientFactory, Fetcher: in.Fetcher, Identity: in.AWSIdentity, RequestTimeout: normalizeRequestTimeout(in.Config.AWSRequestTimeout)}),
		aliyunprovider.New(aliyunprovider.Options{RequestTimeout: timeout}),
		gcpprovider.New(gcpprovider.Options{RequestTimeout: timeout}),
	)
	return registry
}

// Shutdown cancels scheduled and manual sync work and the reaper, then waits
// for them to release their locks before the composition root closes the database.
func (m *Module) Shutdown(ctx context.Context) error {
	m.workers.close()
	m.cancel()
	cronDone := m.CronScheduler.Stop().Done()
	workersDone := make(chan struct{})
	go func() {
		m.workers.wait()
		close(workersDone)
	}()
	for cronDone != nil || workersDone != nil {
		select {
		case <-cronDone:
			cronDone = nil
		case <-workersDone:
			workersDone = nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (m *Module) MountRoutes(protected *gin.RouterGroup, cache *rbac.PermissionCache) {
	// protected already chains JWTAuth and RequireActiveUser; the data scope
	// resolves per request after them and before any asset handler.
	group := protected.Group("/assets", scope.Middleware(m.scopeResolver))
	requirePermission := func(code string) gin.HandlerFunc {
		return middleware.RequirePermission(cache, code)
	}
	// Authenticated callers read their own scope summary; no extra code.
	group.GET("/scope", handleScopeSummary)
	m.accountHandler.SetPermissionLookup(cache.Get)
	m.accountHandler.Mount(group, requirePermission)
	m.instanceHandler.Mount(group, requirePermission)
	m.firewallHandler.Mount(group, requirePermission)
	m.vpcHandler.Mount(group, requirePermission)
	m.subnetHandler.Mount(group, requirePermission)
	m.securityGroupHandler.Mount(group, requirePermission)
	m.databaseHandler.Mount(group, requirePermission)
	m.runsHandler.Mount(group, requirePermission)
	m.searchHandler.Mount(group, requirePermission)
	// History reads resolve the sync-only facts gate from the same cache.
	m.historyHandler.SetPermissionLookup(cache.Get)
	m.historyHandler.Mount(group, requirePermission)
	m.relatedHandler.Mount(group, requirePermission)
	// The overview resolves the same gates from the same cache.
	m.overviewHandler.SetPermissionLookup(cache.Get)
	m.overviewHandler.Mount(group, requirePermission)
}

// ScopeSummary tells the UI which asset surfaces the caller's data scope
// opens, without exposing any policy detail.
type ScopeSummary struct {
	HasReadGrant     bool     `json:"has_read_grant"`
	Families         []string `json:"families"`
	CanCreateAccount bool     `json:"can_create_account"`
}

// handleScopeSummary godoc
// @Summary      Current user's asset data scope summary
// @Tags         assets
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.Envelope{data=ScopeSummary}
// @Router       /assets/scope [get]
func handleScopeSummary(c *gin.Context) {
	g := scope.FromContext(c.Request.Context())
	families := make([]string, 0, 4)
	for _, f := range g.ReadFamilies() {
		families = append(families, string(f))
	}
	response.Success(c, ScopeSummary{
		HasReadGrant:     g.HasRead(),
		Families:         families,
		CanCreateAccount: g.CanCreateAccount(),
	})
}

type accountSyncService interface {
	GetForSync(context.Context, uint64) (*account.Detail, error)
	RecordSyncTrigger(context.Context, *uint64, string, string, uint64)
}

type syncEngine interface {
	TryLock(uint64) bool
	Unlock(uint64)
	RunAccountLocked(context.Context, uint64, string, *uint64) error
}

func newManualSyncTrigger(rootCtx context.Context, service accountSyncService, engine syncEngine, logger *slog.Logger, workers *workerGroup, accountTimeout time.Duration) func(*gin.Context, uint64) {
	if accountTimeout <= 0 {
		accountTimeout = assetsync.DefaultAccountTimeout
	}
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context, accountID uint64) {
		// The operate grant is checked before the account lookup, the disabled
		// and busy checks, the lock and the trigger audit.
		if err := account.AuthorizeAction(c.Request.Context(), accountID, scope.ActionOperate); err != nil {
			response.Error(c, err)
			return
		}
		detail, err := service.GetForSync(c.Request.Context(), accountID)
		if err != nil {
			response.Error(c, err)
			return
		}
		// The enabled flag and the running state are detail-only. Callers
		// without detail access get one neutral answer for both states.
		precise := account.CanReadDetail(scope.FromContext(c.Request.Context()), accountID)
		unavailable := apperr.New(asseterrs.CodeAssetsSyncUnavailable, asseterrs.KeySyncUnavailable, "sync unavailable for this account right now")
		if !detail.Enabled {
			if !precise {
				response.Error(c, unavailable)
				return
			}
			response.Error(c, apperr.New(asseterrs.CodeAssetsCloudAccountDisabled, asseterrs.KeyCloudAccountDisabled, "cloud account is disabled"))
			return
		}
		if !engine.TryLock(accountID) {
			if !precise {
				response.Error(c, unavailable)
				return
			}
			response.Error(c, apperr.New(asseterrs.CodeAssetsSyncBusy, asseterrs.KeySyncBusy, "asset sync already running"))
			return
		}
		if !workers.add() {
			engine.Unlock(accountID)
			response.Error(c, apperr.New(apperr.CodeInternal, "common.internal_error", "asset sync is shutting down"))
			return
		}

		requestCtx := c.Request.Context()
		clientIP := c.ClientIP()
		userAgent := c.Request.UserAgent()
		userID := c.GetUint64(middleware.CtxKeyUserID)
		var actor *uint64
		if userID != 0 {
			actor = &userID
		}
		service.RecordSyncTrigger(requestCtx, actor, clientIP, userAgent, accountID)

		go func() {
			defer workers.done()
			defer engine.Unlock(accountID)
			// Planning belongs to the worker. HTTP queues with the account ceiling;
			// the engine derives its bounded unit budget after provider discovery.
			workerCtx, cancel := context.WithTimeout(context.WithoutCancel(requestCtx), accountTimeout)
			stopOnShutdown := context.AfterFunc(rootCtx, cancel)
			defer stopOnShutdown()
			defer cancel()
			if err := engine.RunAccountLocked(workerCtx, accountID, "manual", actor); err != nil {
				logger.Error("assets.sync.manual.failed", "account_id", accountID)
			}
		}()

		response.Success(c, gin.H{"queued": true, "started_at": time.Now().UTC()})
	}
}

type workerGroup struct {
	mu      sync.Mutex
	closing bool
	wg      sync.WaitGroup
}

func (g *workerGroup) add() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closing {
		return false
	}
	g.wg.Add(1)
	return true
}

func (g *workerGroup) done() { g.wg.Done() }

func (g *workerGroup) close() {
	g.mu.Lock()
	g.closing = true
	g.mu.Unlock()
}

func (g *workerGroup) wait() { g.wg.Wait() }

func normalizeRequestTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return defaultAWSRequestTimeout
	}
	return timeout
}
