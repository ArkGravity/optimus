// Package deploy runs Compose deployments (up, pull, down) on remote Docker
// hosts over SSH, records them and tears applications down on delete.
package deploy

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"gorm.io/datatypes"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
	"github.com/ArkGravity/optimus/internal/modules/docker/composeapp"
	"github.com/ArkGravity/optimus/internal/modules/docker/gitrepo"
	"github.com/ArkGravity/optimus/internal/modules/docker/gitsrc"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
)

const (
	// finishTimeout bounds finalization, which runs on a context detached from
	// the deployment's own deadline (see assets/sync finishRun).
	finishTimeout  = 10 * time.Second
	errInterrupted = "interrupted"
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Conn is one SSH connection to a Docker host. Run has client.Run semantics:
// after a KindTimeout error the connection is closed and unusable.
type Conn interface {
	Run(ctx context.Context, cmd compose.Command, stdin io.Reader, limit int) (*dockerssh.RunResult, error)
	Close() error
}

// ConnectFunc opens one SSH connection; production uses host.Service.SSHConnect.
type ConnectFunc func(ctx context.Context, actorID, hostID uint64, purpose string) (*models.DockerHost, Conn, error)

// GitSource loads repositories and their credentials and pins observed SSH
// host keys; gitrepo.Service.
type GitSource interface {
	Load(ctx context.Context, id uint64) (*models.CredentialGitRepo, error)
	Auth(ctx context.Context, actorID uint64, r *models.CredentialGitRepo, purpose string) (gitsrc.Auth, error)
	PinObserved(ctx context.Context, r *models.CredentialGitRepo, fp string) error
}

// EnvSource decrypts application variables; composeapp.Service.
type EnvSource interface {
	EnvSecrets(ctx context.Context, app *models.DockerComposeApp) (map[string]string, error)
}

// Runner executes deployments asynchronously and teardowns synchronously.
type Runner struct {
	store           Store
	connect         ConnectFunc
	git             GitSource
	checkout        gitrepo.CheckoutFunc
	env             EnvSource
	cipher          host.Cipher
	timeout         time.Duration
	teardownTimeout time.Duration
	wg              sync.WaitGroup
}

type deps struct {
	store    Store
	connect  ConnectFunc
	git      GitSource
	checkout gitrepo.CheckoutFunc
	env      EnvSource
	cipher   host.Cipher
}

func newRunner(d deps) *Runner {
	return &Runner{
		store: d.store, connect: d.connect, git: d.git, checkout: d.checkout, env: d.env, cipher: d.cipher,
		timeout: compose.DeploymentTimeout, teardownTimeout: compose.TeardownTimeout,
	}
}

// NewRunner wires the production dependencies. cipher is the shared vault
// cipher; it only opens a host password so it can be redacted from output.
func NewRunner(repo *Repo, hosts *host.Service, repos *gitrepo.Service, apps *composeapp.Service, cipher host.Cipher) *Runner {
	return newRunner(deps{
		store:    repo,
		connect:  sshConnect(hosts),
		git:      repos,
		checkout: gitsrc.Checkout,
		env:      apps,
		cipher:   cipher,
	})
}

// SetRemote replaces the SSH connection and Git checkout; intended for tests.
func (r *Runner) SetRemote(c ConnectFunc, co gitrepo.CheckoutFunc) {
	if c != nil {
		r.connect = c
	}
	if co != nil {
		r.checkout = co
	}
}

// Wait blocks until every started deployment goroutine has finished.
func (r *Runner) Wait() { r.wg.Wait() }

func sshConnect(hosts *host.Service) ConnectFunc {
	return func(ctx context.Context, actorID, hostID uint64, purpose string) (*models.DockerHost, Conn, error) {
		h, c, err := hosts.SSHConnect(ctx, actorID, hostID, purpose)
		if err != nil {
			return h, nil, err
		}
		return h, &sshConn{c: c}, nil
	}
}

type sshConn struct{ c *ssh.Client }

func (s *sshConn) Run(ctx context.Context, cmd compose.Command, stdin io.Reader, limit int) (*dockerssh.RunResult, error) {
	return dockerssh.Run(ctx, s.c, cmd, stdin, limit)
}

func (s *sshConn) Close() error { return s.c.Close() }

// --- public API ------------------------------------------------------------

// Enqueue validates the request, inserts a pending deployment with its audit
// event and starts the worker. The worker outlives the request context.
func (r *Runner) Enqueue(ctx context.Context, actorID uint64, ip, ua string, appID uint64, req CreateRequest) (*Summary, error) {
	action := strings.TrimSpace(req.Action)
	switch action {
	case ActionUp, ActionPull, ActionDown:
	default:
		return nil, validation("docker.compose.action_invalid", "action must be up, pull or down")
	}
	sha := strings.ToLower(strings.TrimSpace(req.CommitSHA))
	if sha != "" && (action != ActionUp || !shaRe.MatchString(sha)) {
		return nil, validation("docker.compose.commit_sha_invalid", "commit_sha must be a 40-character commit SHA and applies to up only")
	}
	app, err := r.store.App(ctx, appID)
	if err != nil {
		return nil, err
	}
	if req.RemoveVolumes {
		if action != ActionDown {
			return nil, removeVolumesInvalid()
		}
		if err := confirmProject(app, req.ConfirmProject); err != nil {
			return nil, err
		}
	}
	switch action {
	case ActionPull:
		// pull refreshes the images of a successfully deployed project.
		last, err := r.store.LastSuccessfulUp(ctx, appID)
		if err != nil {
			return nil, err
		}
		if last == nil {
			return nil, notDeployed()
		}
		sha = app.LastDeployedSHA
	case ActionDown:
		// down only needs delivered files, even from an up that failed later.
		if !app.EverDeployed {
			return nil, notDeployed()
		}
		sha = app.LastDeployedSHA
	}

	d := newDeployment(app.ID, action, sha, req.RemoveVolumes, StatusPending, actorID)
	if err := r.store.Insert(ctx, d, deployEvent(actorID, ip, ua, app, d)); err != nil {
		return nil, err
	}
	r.wg.Add(1)
	go func(base context.Context, id uint64) {
		defer r.wg.Done()
		r.run(base, id)
	}(context.WithoutCancel(ctx), d.ID)
	s := toSummary(d)
	return &s, nil
}

// FailInterrupted marks deployments left pending or running by a previous
// process as failed so their applications are no longer blocked.
func (r *Runner) FailInterrupted(ctx context.Context) error {
	n, err := r.store.FailInterrupted(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		slog.WarnContext(ctx, "docker compose: interrupted deployments marked failed", "count", n)
	}
	return nil
}

// Teardown deletes an application. detach only removes it from Optimus;
// teardown runs down synchronously, removes the delivered files (never the
// directory) and then soft-deletes it.
func (r *Runner) Teardown(ctx context.Context, actorID uint64, ip, ua string, appID uint64, req DeleteRequest) (*DeleteResult, error) {
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = ModeTeardown
	}
	if mode != ModeTeardown && mode != ModeDetach {
		return nil, validation("docker.compose.delete_mode_invalid", "mode must be teardown or detach")
	}
	app, err := r.store.App(ctx, appID)
	if err != nil {
		return nil, err
	}
	if req.RemoveVolumes {
		if mode == ModeDetach {
			return nil, removeVolumesInvalid()
		}
		if err := confirmProject(app, req.ConfirmProject); err != nil {
			return nil, err
		}
	}
	if mode == ModeDetach {
		ev := appEvent(actorID, ip, ua, "docker.compose_app.detach", app, map[string]any{})
		if err := r.store.DeleteApp(ctx, appID, ev, false); err != nil {
			return nil, err
		}
		return &DeleteResult{}, nil
	}

	delEv := appEvent(actorID, ip, ua, "docker.compose_app.delete", app, map[string]any{"remove_volumes": req.RemoveVolumes})
	if !app.EverDeployed {
		// No up ever completed Replace: nothing was delivered to the host.
		// The store re-checks ever_deployed under the row lock and refuses
		// with busy if an up delivered files since the snapshot, so files are
		// never left behind by a plain soft-delete; the retry tears down.
		if err := r.store.DeleteApp(ctx, appID, delEv, true); err != nil {
			return nil, err
		}
		return &DeleteResult{LeftoverNote: true}, nil
	}
	var manifest []string
	last, err := r.store.LastDelivered(ctx, appID)
	if err != nil {
		return nil, err
	}
	if last != nil {
		if manifest, err = parseManifest(last.Manifest); err != nil {
			return nil, err
		}
	}

	d := newDeployment(app.ID, ActionDown, app.LastDeployedSHA, req.RemoveVolumes, StatusRunning, actorID)
	now := time.Now()
	d.StartedAt = &now
	if err := r.store.Insert(ctx, d, deployEvent(actorID, ip, ua, app, d)); err != nil {
		return nil, err
	}
	// A client disconnect must not abandon a half-finished teardown.
	base := context.WithoutCancel(ctx)
	tctx, cancel := context.WithTimeout(base, r.teardownTimeout)
	defer cancel()
	j := r.newJob(d, actorID)
	j.app = app
	stepErr := j.guard(func() error { return j.teardown(tctx, manifest) })
	stepErr = j.timeoutErr(tctx, stepErr)
	f := j.finish(stepErr)
	if stepErr == nil {
		f.Delete = &delEv
	}
	if err := r.finalize(base, f); err != nil {
		return nil, err
	}
	if stepErr != nil {
		return nil, publicErr(stepErr)
	}
	return &DeleteResult{LeftoverNote: true}, nil
}

func (r *Runner) List(ctx context.Context, appID uint64, q ListQuery) (*ListResponse, error) {
	if _, err := r.store.App(ctx, appID); err != nil {
		return nil, err
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 200 {
		q.PageSize = 20
	}
	rows, total, err := r.store.List(ctx, appID, q.Page, q.PageSize)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(rows))
	for i := range rows {
		out = append(out, toSummary(&rows[i]))
	}
	return &ListResponse{Items: out, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

func (r *Runner) Get(ctx context.Context, appID, id uint64) (*Detail, error) {
	if _, err := r.store.App(ctx, appID); err != nil {
		return nil, err
	}
	d, err := r.store.Get(ctx, appID, id)
	if err != nil {
		return nil, err
	}
	out := &Detail{Summary: toSummary(d), Output: d.Output, Services: map[string]string{}, Volumes: []string{}, Manifest: []string{}}
	// The JSON columns are written only by this package; unreadable values are
	// shown as empty rather than failing the history view.
	_ = json.Unmarshal(d.Services, &out.Services)
	_ = json.Unmarshal(d.Volumes, &out.Volumes)
	_ = json.Unmarshal(d.Manifest, &out.Manifest)
	if out.Services == nil {
		out.Services = map[string]string{}
	}
	if out.Volumes == nil {
		out.Volumes = []string{}
	}
	if out.Manifest == nil {
		out.Manifest = []string{}
	}
	return out, nil
}

// --- worker ----------------------------------------------------------------

// run claims and executes one deployment within the overall timeout.
func (r *Runner) run(base context.Context, id uint64) {
	ctx, cancel := context.WithTimeout(base, r.timeout)
	defer cancel()
	d, err := r.store.Claim(ctx, id)
	if err != nil || d == nil {
		if err != nil {
			slog.ErrorContext(ctx, "docker compose: claim deployment failed", "deployment_id", id)
		}
		return
	}
	actorID := uint64(0)
	if d.ActorUserID != nil {
		actorID = *d.ActorUserID
	}
	j := r.newJob(d, actorID)
	stepErr := j.guard(func() error {
		app, err := r.store.App(ctx, d.AppID)
		if err != nil {
			return err
		}
		j.app = app
		switch d.Action {
		case ActionUp:
			return j.up(ctx)
		case ActionPull:
			return j.pull(ctx)
		default:
			return j.down(ctx)
		}
	})
	stepErr = j.timeoutErr(ctx, stepErr)
	f := j.finish(stepErr)
	if err := r.finalize(base, f); isTargetChanged(err) {
		_ = r.finalize(base, failed(f, err))
	}
}

// failed turns a successful result into a failure with err's safe message,
// dropping the app's deployed mark.
func failed(f Finish, err error) Finish {
	f.Status, f.Error, f.LastStatus = StatusFailed, safeMessage(err), StatusFailed
	f.Deployed, f.RuntimeState = nil, ""
	return f
}

// finalize persists the result on a detached context with its own budget so
// a deployment never stays running after cancellation or timeout.
func (r *Runner) finalize(base context.Context, f Finish) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(base), finishTimeout)
	defer cancel()
	if err := r.store.Finish(ctx, f); err != nil {
		if isTargetChanged(err) {
			return err
		}
		slog.ErrorContext(ctx, "docker compose: finalize deployment failed", "deployment_id", f.ID)
		return apperr.Wrap(err, apperr.CodeInternal, "common.internal", "internal error")
	}
	return nil
}

// --- helpers ---------------------------------------------------------------

func newDeployment(appID uint64, action, sha string, removeVolumes bool, status string, actorID uint64) *models.DockerComposeDeployment {
	return &models.DockerComposeDeployment{
		AppID: appID, Action: action, CommitSHA: sha, RemoveVolumes: removeVolumes, Status: status,
		Services: datatypes.JSON("{}"), Volumes: datatypes.JSON("[]"), Manifest: datatypes.JSON("[]"),
		ActorUserID: ptrIfNonZero(actorID),
	}
}

func deployEvent(actorID uint64, ip, ua string, app *models.DockerComposeApp, d *models.DockerComposeDeployment) audit.Event {
	action := "docker.compose.deploy." + d.Action
	if d.RemoveVolumes {
		action = "docker.compose.down_volumes"
	}
	return appEvent(actorID, ip, ua, action, app, map[string]any{
		"action": d.Action, "commit_sha": d.CommitSHA, "remove_volumes": d.RemoveVolumes,
	})
}

func appEvent(actorID uint64, ip, ua, action string, app *models.DockerComposeApp, payload map[string]any) audit.Event {
	payload["name"] = app.Name
	payload["project_name"] = app.ProjectName
	payload["host_id"] = app.HostID
	return audit.Event{
		UserID: ptrIfNonZero(actorID), Action: action,
		TargetType: "docker.compose_app", TargetID: appTarget(app.ID),
		Payload: payload, IP: ip, UserAgent: ua,
	}
}

func confirmProject(app *models.DockerComposeApp, confirm string) error {
	if strings.TrimSpace(confirm) != app.ProjectName {
		return validation("docker.compose.confirm_project_required",
			"removing volumes requires confirm_project to equal the project name")
	}
	return nil
}

func notDeployed() error {
	return validation("docker.compose_app.not_deployed", "the application has not been deployed")
}

func removeVolumesInvalid() error {
	return validation("docker.compose.remove_volumes_invalid", "remove_volumes applies to down and teardown only")
}

func toSummary(d *models.DockerComposeDeployment) Summary {
	return Summary{
		ID: d.ID, AppID: d.AppID, Action: d.Action, CommitSHA: d.CommitSHA, RemoveVolumes: d.RemoveVolumes,
		Status: d.Status, Error: d.Error, ActorUserID: d.ActorUserID,
		CreatedAt: d.CreatedAt, StartedAt: d.StartedAt, FinishedAt: d.FinishedAt,
	}
}

func validation(key, msg string) error { return apperr.New(apperr.CodeValidation, key, msg) }

func ptrIfNonZero(v uint64) *uint64 {
	if v == 0 {
		return nil
	}
	return &v
}
