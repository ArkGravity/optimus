package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"time"

	"gorm.io/datatypes"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
	"github.com/ArkGravity/optimus/internal/modules/docker/composefs"
)

// runLimit is the per-stream capture limit. It exceeds the persisted cap so
// Redact sees more than it keeps; a stream that fills it is cut by
// dropSplitTail before redaction.
const runLimit = 2 * compose.MaxOutputBytes

// streamCutMarker replaces the end of a stream that filled runLimit.
const streamCutMarker = "\n[... stream truncated ...]\n"

// job is the state of one deployment execution. It owns at most one SSH
// connection, used sequentially by every step and closed by guard.
type job struct {
	r       *Runner
	d       *models.DockerComposeDeployment
	actorID uint64
	app     *models.DockerComposeApp
	conn    Conn
	socket  string
	// root is the host's compose root, read when the connection opens.
	root    string
	secrets [][]byte
	out     bytes.Buffer
	// broken is set after a command timeout: the connection is closed.
	broken bool
	// stopped is set once down succeeded, even if a later step fails.
	stopped bool
	result  *upResult
}

type upResult struct {
	services, volumes, manifest datatypes.JSON
	envRevision                 int
}

func (r *Runner) newJob(d *models.DockerComposeDeployment, actorID uint64) *job {
	return &job{r: r, d: d, actorID: actorID}
}

// guard runs fn, converts a panic into an internal error and closes the
// connection. Secrets stay available for finish.
func (j *job) guard(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("docker compose: deployment panicked", "deployment_id", j.d.ID, "panic", fmt.Sprint(p))
			err = errInternal()
		}
		if j.conn != nil {
			_ = j.conn.Close()
			j.conn = nil
		}
	}()
	return fn()
}

// timeoutErr reports an expired overall deadline instead of the step error.
func (j *job) timeoutErr(ctx context.Context, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return apperr.Wrap(err, apperr.CodeDockerHostUnreachable, "docker.compose.deployment_timeout", "deployment timed out")
	}
	return err
}

// finish builds the final row and app effects, then wipes the secrets.
func (j *job) finish(stepErr error) Finish {
	f := Finish{ID: j.d.ID, AppID: j.d.AppID, Output: string(compose.Redact(j.out.Bytes(), j.secrets))}
	if j.d.Action == ActionUp {
		f.CommitSHA = j.d.CommitSHA
	}
	if stepErr != nil {
		f.Status, f.Error, f.LastStatus = StatusFailed, safeMessage(stepErr), StatusFailed
		if j.stopped {
			f.RuntimeState = "stopped"
		}
	} else {
		f.Status = StatusSucceeded
		switch j.d.Action {
		case ActionUp:
			f.Services, f.Volumes, f.Manifest = j.result.services, j.result.volumes, j.result.manifest
			f.Deployed = &Deployed{
				SHA: j.d.CommitSHA, EnvRevision: j.result.envRevision,
				HostID: j.app.HostID, Project: j.app.ProjectName, Source: j.source(),
			}
		case ActionPull:
			f.LastStatus = StatusSucceeded
		case ActionDown:
			f.RuntimeState, f.LastStatus = "stopped", StatusSucceeded
		}
	}
	for _, s := range j.secrets {
		wipe(s)
	}
	j.secrets = nil
	return f
}

// --- actions ---------------------------------------------------------------

// up delivers the files at the target commit and starts the project. Nothing
// in the managed directory changes before config has validated the staged
// copy, so a failure before replace leaves the running project untouched.
func (j *job) up(ctx context.Context) error {
	app := j.app
	env, err := j.loadEnv(ctx)
	if err != nil {
		return err
	}
	tarball, manifest, err := j.fetch(ctx, env)
	if err != nil {
		return err
	}
	defer wipe(tarball) // carries the merged .env
	prev, err := j.r.store.LastDelivered(ctx, app.ID)
	if err != nil {
		return err
	}
	var prevManifest []string
	if prev != nil {
		if prevManifest, err = parseManifest(prev.Manifest); err != nil {
			return err
		}
	}
	remove := removedFiles(prevManifest, manifest)
	if !tarHasEnv(tarball) {
		// A stale .env would keep driving interpolation.
		remove = append(remove, ".env")
	}

	if err := j.dial(ctx); err != nil {
		return err
	}
	managed := compose.ManagedDir(j.root, app.ProjectName)
	staging := compose.StagingDir(j.root, app.ProjectName, j.d.ID)
	res, err := j.step(ctx, "version", compose.Version(j.socket), nil, compose.CommandTimeout)
	if err != nil {
		return err
	}
	j.record("version", res.Stdout, res.Stderr)
	if res.ExitCode != 0 {
		return apperr.New(apperr.CodeDockerComposeUnavailable, "docker.compose.unavailable",
			"docker compose plugin is not available on the host")
	}

	replaced := false
	defer func() {
		if !replaced {
			j.removeStaging(ctx, staging)
		}
	}()
	res, err = j.step(ctx, "upload", compose.Extract(staging), bytes.NewReader(tarball), 0)
	if err != nil {
		return err
	}
	j.record("upload", res.Stdout, res.Stderr)
	if res.ExitCode != 0 {
		if notWritable(res.Stderr) {
			return rootNotWritable(j.root)
		}
		return commandFailed("upload")
	}

	services, volumes, err := j.validate(ctx, compose.Target{Project: app.ProjectName, Dir: staging, Socket: j.socket})
	if err != nil {
		return err
	}

	result := &upResult{envRevision: app.EnvRevision}
	if result.services, err = json.Marshal(services); err != nil {
		return errInternal()
	}
	if result.volumes, err = json.Marshal(volumes); err != nil {
		return errInternal()
	}
	if result.manifest, err = json.Marshal(manifest); err != nil {
		return errInternal()
	}

	if err := j.simple(ctx, "replace", compose.Replace(staging, managed, remove)); err != nil {
		return err
	}
	replaced = true
	if err := j.markDelivered(ctx, result); err != nil {
		return err
	}
	target := compose.Target{Project: app.ProjectName, Dir: managed, Socket: j.socket}
	if err := j.simple(ctx, "pull", compose.Pull(target)); err != nil {
		return err
	}
	if err := j.simple(ctx, "up", compose.Up(target)); err != nil {
		return err
	}
	j.result = result
	return nil
}

// markDelivered records the completed Replace at once, so a later failure
// still leaves the app deployable-down and its files removable. It uses a
// detached budget: the files are on the host even if the deadline expired.
func (j *job) markDelivered(ctx context.Context, res *upResult) error {
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	return j.r.store.MarkDelivered(mctx, Delivered{
		ID: j.d.ID, AppID: j.app.ID, HostID: j.app.HostID, Project: j.app.ProjectName, Root: j.root,
		Services: res.services, Volumes: res.volumes, Manifest: res.manifest,
	})
}

// source is the repository, branch and directory fetch used; the job's app
// snapshot is loaded once, so it matches the delivered files.
func (j *job) source() Source {
	return Source{RepoID: j.app.RepoID, Branch: j.app.Branch, Path: j.app.Path}
}

// pull refreshes the images of the delivered files.
func (j *job) pull(ctx context.Context) error {
	if _, err := j.loadEnv(ctx); err != nil {
		return err
	}
	if err := j.dial(ctx); err != nil {
		return err
	}
	return j.simple(ctx, "pull", compose.Pull(j.managedTarget()))
}

// down stops the project; volumes are removed only when requested.
func (j *job) down(ctx context.Context) error {
	if _, err := j.loadEnv(ctx); err != nil {
		return err
	}
	if err := j.dial(ctx); err != nil {
		return err
	}
	if err := j.simple(ctx, "down", compose.Down(j.managedTarget(), j.d.RemoveVolumes)); err != nil {
		return err
	}
	j.stopped = true
	return nil
}

// teardown runs down and then removes only the delivered files and .env.
// The managed directory is never removed recursively.
func (j *job) teardown(ctx context.Context, manifest []string) error {
	if err := j.down(ctx); err != nil {
		return err
	}
	files := append(append([]string{}, manifest...), ".env")
	dir := compose.ManagedDir(j.root, j.app.ProjectName)
	return j.simple(ctx, "remove files", compose.RemoveFiles(dir, files))
}

// --- step helpers ----------------------------------------------------------

// fetch checks out the target commit in memory and packs the application
// directory with the merged .env. The Git credential is wiped after checkout
// and an unpinned SSH host key is pinned (trust on first use).
func (j *job) fetch(ctx context.Context, env map[string]string) ([]byte, []string, error) {
	repo, err := j.r.git.Load(ctx, j.app.RepoID)
	if err != nil {
		return nil, nil, err
	}
	auth, err := j.r.git.Auth(ctx, j.actorID, repo, "docker.compose.deploy")
	if err != nil {
		return nil, nil, err
	}
	j.addSecret(auth.Token)
	j.addSecret(auth.Passphrase)
	gctx, cancel := context.WithTimeout(ctx, compose.GitTimeout)
	tree, err := j.r.checkout(gctx, repo.URL, j.app.Branch, j.d.CommitSHA, auth)
	cancel()
	auth.Wipe()
	if err != nil {
		return nil, nil, err
	}
	if err := j.r.git.PinObserved(ctx, repo, tree.HostKeyFingerprint); err != nil {
		return nil, nil, err
	}
	j.d.CommitSHA = tree.SHA
	return composefs.Pack(tree.FS, tree.Time, j.app.Path, env)
}

// validate runs config on the staged copy. Its stdout holds interpolated
// variable values, so it is parsed and wiped, never persisted or logged.
func (j *job) validate(ctx context.Context, t compose.Target) (map[string]string, []string, error) {
	res, err := j.step(ctx, "config", compose.Config(t), nil, compose.CommandTimeout)
	if err != nil {
		return nil, nil, err
	}
	defer wipe(res.Stdout)
	if res.ExitCode != 0 {
		j.record("config", res.Stderr)
		return nil, nil, apperr.New(apperr.CodeDockerComposeInvalid, "docker.compose.config_invalid", "compose configuration is invalid")
	}
	services, volumes, err := parseConfig(res.Stdout)
	if err != nil {
		be, _ := apperr.AsBiz(err)
		j.out.WriteString("$ config\n(rejected: " + be.Message + ")\n")
		return nil, nil, err
	}
	j.out.WriteString("$ config\n(ok: " + strconv.Itoa(len(services)) + " services)\n")
	return services, volumes, nil
}

// simple runs a command whose output is logged and whose non-zero exit fails
// the deployment.
func (j *job) simple(ctx context.Context, name string, cmd compose.Command) error {
	res, err := j.step(ctx, name, cmd, nil, 0)
	if err != nil {
		return err
	}
	j.record(name, res.Stdout, res.Stderr)
	if res.ExitCode != 0 {
		return commandFailed(name)
	}
	return nil
}

// step runs one command on the deployment's connection. A transport failure
// is logged with its fixed safe message only.
func (j *job) step(ctx context.Context, name string, cmd compose.Command, stdin io.Reader, timeout time.Duration) (*dockerssh.RunResult, error) {
	if j.conn == nil || j.broken {
		return nil, apperr.New(apperr.CodeDockerHostUnreachable, "docker.host.unreachable", dockerssh.SafeMessage(dockerssh.KindUnreachable))
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := j.conn.Run(ctx, cmd, stdin, runLimit)
	if err != nil {
		if dockerssh.Classify(err) == dockerssh.KindTimeout {
			j.broken = true
		}
		j.out.WriteString("$ " + name + "\n(" + dockerssh.SafeMessage(dockerssh.Classify(err)) + ")\n")
		return nil, dockerssh.AppError(err)
	}
	return res, nil
}

// removeStaging deletes the staging copy after a failure so a staged .env
// never lingers. Best effort on a short detached budget.
func (j *job) removeStaging(ctx context.Context, staging string) {
	if j.conn == nil || j.broken {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), compose.CommandTimeout)
	defer cancel()
	res, err := j.conn.Run(cctx, compose.RemoveStaging(staging), nil, runLimit)
	if err != nil && dockerssh.Classify(err) == dockerssh.KindTimeout {
		j.broken = true
	}
	if res != nil {
		wipe(res.Stdout)
		wipe(res.Stderr)
	}
}

// record appends "$ <name>" and the redacted output to the step log.
func (j *job) record(name string, parts ...[]byte) {
	var raw []byte
	for _, p := range parts {
		if len(p) >= runLimit {
			raw = append(raw, j.dropSplitTail(p)...)
			raw = append(raw, streamCutMarker...)
			continue
		}
		raw = append(raw, p...)
	}
	red := compose.Redact(raw, j.secrets)
	wipe(raw)
	j.out.WriteString("$ " + name + "\n")
	j.out.Write(red)
	if len(red) > 0 && red[len(red)-1] != '\n' {
		j.out.WriteByte('\n')
	}
}

// dropSplitTail returns p without the bytes a capture cut may have split
// inside a secret. The cut can leave a secret prefix that Redact cannot match,
// and Redact keeps the tail of long output, so the last (longest secret - 1)
// bytes are dropped: any such prefix is shorter than that.
func (j *job) dropSplitTail(p []byte) []byte {
	longest := 0
	for _, s := range j.secrets {
		longest = max(longest, len(s))
	}
	return p[:len(p)-min(len(p), max(longest-1, 0))]
}

// dial opens the deployment's single SSH connection.
func (j *job) dial(ctx context.Context) error {
	h, c, err := j.r.connect(ctx, j.actorID, j.app.HostID, "docker.compose.deploy."+j.d.Action)
	if err != nil {
		return err
	}
	j.conn = c
	j.socket = h.SocketPath
	if j.socket == "" {
		j.socket = dockerssh.DefaultSocketPath
	}
	if h.ComposeRoot == nil || !compose.ValidRoot(*h.ComposeRoot) {
		// guard closes the connection.
		return rootUnset()
	}
	j.root = *h.ComposeRoot
	if h.AuthType == dockerssh.AuthPassword && j.r.cipher != nil && len(h.PasswordEnc) > 0 {
		if pw, err := j.r.cipher.Open(h.PasswordEnc); err == nil {
			j.secrets = append(j.secrets, pw)
		}
	}
	return nil
}

// loadEnv decrypts the variables and registers their values for redaction.
func (j *job) loadEnv(ctx context.Context) (map[string]string, error) {
	env, err := j.r.env.EnvSecrets(ctx, j.app)
	if err != nil {
		return nil, err
	}
	for _, v := range env {
		j.addSecret([]byte(v))
	}
	return env, nil
}

// addSecret keeps a private copy so the caller may wipe its own buffer.
func (j *job) addSecret(b []byte) {
	if len(b) > 0 {
		j.secrets = append(j.secrets, append([]byte(nil), b...))
	}
}

func (j *job) managedTarget() compose.Target {
	return compose.Target{
		Project: j.app.ProjectName,
		Dir:     compose.ManagedDir(j.root, j.app.ProjectName),
		Socket:  j.socket,
	}
}

// --- pure helpers ----------------------------------------------------------

type composeConfig struct {
	Services map[string]struct {
		Image string          `json:"image"`
		Build json.RawMessage `json:"build"`
	} `json:"services"`
	Volumes map[string]struct {
		Name     string          `json:"name"`
		External json.RawMessage `json:"external"`
	} `json:"volumes"`
}

// parseConfig extracts service images and the named, non-external volumes
// from `docker compose config --format json`. Any service with build is
// rejected.
func parseConfig(stdout []byte) (map[string]string, []string, error) {
	var cfg composeConfig
	if err := json.Unmarshal(stdout, &cfg); err != nil {
		return nil, nil, apperr.New(apperr.CodeDockerComposeInvalid, "docker.compose.config_unreadable", "compose configuration could not be read")
	}
	if len(cfg.Services) == 0 {
		return nil, nil, apperr.New(apperr.CodeDockerComposeInvalid, "docker.compose.no_services", "compose configuration has no services")
	}
	services := make(map[string]string, len(cfg.Services))
	for name, s := range cfg.Services {
		if present(s.Build) {
			return nil, nil, apperr.New(apperr.CodeDockerComposeInvalid, "docker.compose.build_unsupported",
				"services with build are not supported")
		}
		services[name] = s.Image
	}
	volumes := []string{}
	for key, v := range cfg.Volumes {
		if present(v.External) {
			continue
		}
		name := v.Name
		if name == "" {
			name = key
		}
		volumes = append(volumes, name)
	}
	sort.Strings(volumes)
	return services, volumes, nil
}

// present reports whether a JSON value is set to something other than
// null or false.
func present(raw json.RawMessage) bool {
	s := string(bytes.TrimSpace(raw))
	return s != "" && s != "null" && s != "false"
}

// removedFiles returns the files of the previous manifest that the new one
// no longer contains. Files outside the manifests are never listed.
func removedFiles(prev, next []string) []string {
	keep := make(map[string]struct{}, len(next))
	for _, f := range next {
		keep[f] = struct{}{}
	}
	out := []string{}
	for _, f := range prev {
		if _, ok := keep[f]; !ok && f != ".env" && compose.ValidRelPath(f) {
			out = append(out, f)
		}
	}
	return out
}

// parseManifest reads a recorded manifest; every entry must be a safe
// relative path.
func parseManifest(raw datatypes.JSON) ([]string, error) {
	var files []string
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &files); err != nil {
			return nil, errInternal()
		}
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if f == ".env" {
			continue
		}
		if !compose.ValidRelPath(f) {
			return nil, errInternal()
		}
		out = append(out, f)
	}
	return out, nil
}

// tarHasEnv reports whether the packed tarball contains a top-level .env.
func tarHasEnv(b []byte) bool {
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err != nil {
			return false
		}
		if h.Name == ".env" {
			return true
		}
	}
}

func commandFailed(step string) error {
	return apperr.New(apperr.CodeDockerCommandFailed, "docker.compose.command_failed", "docker compose "+step+" failed")
}

func rootUnset() error {
	return apperr.New(apperr.CodeDockerComposeUnavailable, "docker.compose.root_unset",
		"the host has no compose directory; run Test connection on the Docker host first")
}

func rootNotWritable(root string) error {
	return apperr.New(apperr.CodeDockerCommandFailed, "docker.compose.root_not_writable",
		"compose directory "+root+" is not writable by the SSH user; run Test connection on the Docker host for details")
}

// notWritable reports whether an upload failed because the SSH user cannot
// write under the compose root.
func notWritable(stderr []byte) bool {
	return bytes.Contains(stderr, []byte("Permission denied")) || bytes.Contains(stderr, []byte("Read-only file system"))
}

func errInternal() error { return apperr.New(apperr.CodeInternal, "common.internal", "internal error") }

// safeMessage is the client-safe text stored on a failed deployment.
func safeMessage(err error) string {
	if be, ok := apperr.AsBiz(err); ok {
		return be.Message
	}
	return "internal error"
}

// publicErr returns a business error; anything else becomes internal.
func publicErr(err error) error {
	if _, ok := apperr.AsBiz(err); ok {
		return err
	}
	return apperr.Wrap(err, apperr.CodeInternal, "common.internal", "internal error")
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
