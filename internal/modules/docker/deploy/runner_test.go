package deploy

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
)

func TestUp_RunsStepsInOrder(t *testing.T) {
	f := newFixture(t)
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t, StatusPending, s.Status)

	require.Equal(t, []string{"version", "extract", "config", "replace", "pull", "up"}, f.rem.steps())
	require.Equal(t, 1, f.rem.closed, "one SSH client per deployment, closed at the end")
	require.Equal(t, []string{"docker.compose.deploy.up"}, f.rem.purposes)

	// The tarball carries the manifest files and a 0600 .env, nothing else.
	names := tarNames(t, f.rem.cmd(t, "extract").stdin)
	require.Equal(t, map[string]int64{"compose.yaml": 0o644, "conf/a.conf": 0o644, ".env": 0o600}, names)
	require.Contains(t, f.rem.cmd(t, "extract").cmd, "/opt/optimus/compose/.staging/demo-")
	require.Contains(t, f.rem.cmd(t, "config").cmd, "/opt/optimus/compose/.staging/demo-")
	require.Contains(t, f.rem.cmd(t, "up").cmd, "'"+managedDir+"'")

	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusSucceeded, d.Status, d.Error)
	require.Equal(t, testSHA, d.CommitSHA)
	require.NotNil(t, d.FinishedAt)
	require.JSONEq(t, `{"web":"nginx:1"}`, string(d.Services))
	require.Equal(t, []string{"demo_data"}, jsonStrings(t, d.Volumes), "external volumes are not recorded")
	require.Equal(t, []string{"compose.yaml", "conf/a.conf"}, jsonStrings(t, d.Manifest))
	require.Contains(t, d.Output, "$ version\n")
	require.Contains(t, d.Output, "$ config\n(ok: 1 services)")
	require.NotContains(t, d.Output, `"services"`, "config stdout is never persisted")
	for _, st := range []string{"$ upload", "$ replace", "$ pull", "$ up"} {
		require.Contains(t, d.Output, st)
	}

	a := f.store.app(f.app.ID)
	require.Equal(t, testSHA, a.LastDeployedSHA)
	require.NotNil(t, a.LastDeployedEnvRevision)
	require.Equal(t, 4, *a.LastDeployedEnvRevision)
	require.Equal(t, "deployed", a.RuntimeState)
	require.True(t, a.EverDeployed)
	require.Equal(t, StatusSucceeded, a.LastDeployStatus)
	require.Equal(t, []string{"docker.compose.deploy.up"}, f.store.actions())
}

func TestUp_PinnedCommitIsCheckedOut(t *testing.T) {
	f := newFixture(t)
	sha := strings.Repeat("ab", 20)
	s := f.enqueue(t, CreateRequest{Action: ActionUp, CommitSHA: strings.ToUpper(sha)})
	require.Equal(t, sha, f.store.dep(t, s.ID).CommitSHA)
	require.Equal(t, sha, f.store.app(f.app.ID).LastDeployedSHA)

	_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: ActionUp, CommitSHA: "main"})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose.commit_sha_invalid")
}

func TestUp_BuildServiceRejectedBeforeReplace(t *testing.T) {
	f := newFixture(t)
	f.rem.results["config"] = &dockerssh.RunResult{Stdout: []byte(
		`{"services":{"web":{"image":"nginx:1"},"api":{"build":{"context":"."}}},"volumes":{}}`)}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})

	require.Equal(t, []string{"version", "extract", "config", "cleanup"}, f.rem.steps())
	require.Equal(t, `rm -rf -- '/opt/optimus/compose/.staging/demo-`+itoa(s.ID)+`'`, f.rem.cmd(t, "cleanup").cmd)
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Contains(t, d.Error, "build")
	a := f.store.app(f.app.ID)
	require.Equal(t, StatusFailed, a.LastDeployStatus)
	require.Equal(t, "not_deployed", a.RuntimeState)
	require.False(t, a.EverDeployed)
}

func TestUp_ConfigFailureLeavesRunningProject(t *testing.T) {
	f := newFixture(t)
	f.store.addUp(f.app.ID, []string{"compose.yaml"}, nil)
	f.store.apps[f.app.ID].RuntimeState = "deployed"
	f.store.apps[f.app.ID].LastDeployedSHA = "old"
	f.rem.results["config"] = &dockerssh.RunResult{
		ExitCode: 1, Stdout: []byte("PASSWORD=" + envSecret), Stderr: []byte("invalid interpolation near " + envSecret),
	}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})

	require.Equal(t, []string{"version", "extract", "config", "cleanup"}, f.rem.steps())
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "compose configuration is invalid", d.Error)
	require.Contains(t, d.Output, "$ config\ninvalid interpolation near ******")
	require.NotContains(t, d.Output, envSecret)
	require.NotContains(t, d.Output, "PASSWORD=", "config stdout is never persisted")
	a := f.store.app(f.app.ID)
	require.Equal(t, "deployed", a.RuntimeState, "runtime state is kept")
	require.Equal(t, "old", a.LastDeployedSHA)
	require.Equal(t, StatusFailed, a.LastDeployStatus)
}

func TestUp_MissingComposePlugin(t *testing.T) {
	f := newFixture(t)
	f.rem.results["version"] = &dockerssh.RunResult{ExitCode: 125, Stderr: []byte("docker: 'compose' is not a docker command")}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t, []string{"version"}, f.rem.steps())
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "docker compose plugin is not available on the host", d.Error)
}

func TestUp_UsesHostComposeRoot(t *testing.T) {
	f := newFixture(t)
	f.rem.root = "/home/deploy/optimus-compose"
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t, StatusSucceeded, f.store.dep(t, s.ID).Status)
	require.Contains(t, f.rem.cmd(t, "extract").cmd, "'/home/deploy/optimus-compose/.staging/demo-")
	require.Contains(t, f.rem.cmd(t, "replace").cmd, "'/home/deploy/optimus-compose/demo'")
	require.Contains(t, f.rem.cmd(t, "up").cmd, "--project-directory '/home/deploy/optimus-compose/demo'")
}

func TestUp_RootUnsetSendsNothing(t *testing.T) {
	f := newFixture(t)
	f.rem.root = ""
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Empty(t, f.rem.steps(), "no command reaches the host")
	require.Equal(t, 1, f.rem.closed, "the connection is closed")
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "the host has no compose directory; run Test connection on the Docker host first", d.Error)
}

func TestUp_UploadPermissionDenied(t *testing.T) {
	f := newFixture(t)
	f.rem.results["extract"] = &dockerssh.RunResult{ExitCode: 1,
		Stderr: []byte("mkdir: cannot create directory '/opt/optimus': Permission denied\n")}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "compose directory /opt/optimus/compose is not writable by the SSH user; run Test connection on the Docker host for details", d.Error)
	require.Contains(t, d.Output, "Permission denied", "the host's own message stays in the output")

	// Other upload failures keep the generic message.
	f2 := newFixture(t)
	f2.rem.results["extract"] = &dockerssh.RunResult{ExitCode: 2, Stderr: []byte("tar: short read\n")}
	s = f2.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t, "docker compose upload failed", f2.store.dep(t, s.ID).Error)
}

func TestReplaceManifest_KeepsUnknownFiles(t *testing.T) {
	require.Equal(t, []string{"old.conf"}, removedFiles(
		[]string{"compose.yaml", "old.conf", "conf/a.conf"}, []string{"compose.yaml", "conf/a.conf"}))
	require.Empty(t, removedFiles(nil, []string{"compose.yaml"}))

	f := newFixture(t)
	f.store.addUp(f.app.ID, []string{"compose.yaml", "old.conf", "conf/a.conf"}, nil)
	f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t,
		`mkdir -p -- '`+managedDir+`' && rm -f -- '`+managedDir+`/old.conf' && cp -Rp -- `,
		f.rem.cmd(t, "replace").cmd[:len(`mkdir -p -- '`+managedDir+`' && rm -f -- '`+managedDir+`/old.conf' && cp -Rp -- `)])

	// Without variables or a repository .env, a stale .env is removed too.
	f2 := newFixture(t)
	f2.r.env = &fakeEnv{}
	f2.store.addUp(f2.app.ID, []string{"compose.yaml", "conf/a.conf"}, nil)
	f2.enqueue(t, CreateRequest{Action: ActionUp})
	require.Contains(t, f2.rem.cmd(t, "replace").cmd, `rm -f -- '`+managedDir+`/.env' && cp -Rp`)
}

func TestDown_RemoveVolumesRequiresConfirm(t *testing.T) {
	f := newFixture(t)
	f.store.addUp(f.app.ID, []string{"compose.yaml"}, []string{"demo_data"})
	for _, confirm := range []string{"", "other"} {
		_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: ActionDown, RemoveVolumes: true, ConfirmProject: confirm})
		requireBiz(t, err, apperr.CodeValidation, "docker.compose.confirm_project_required")
		_, err = f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{Mode: ModeTeardown, RemoveVolumes: true, ConfirmProject: confirm})
		requireBiz(t, err, apperr.CodeValidation, "docker.compose.confirm_project_required")
	}
	_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: ActionPull, RemoveVolumes: true, ConfirmProject: project})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose.remove_volumes_invalid")
	require.Empty(t, f.rem.steps())

	// Plain down keeps volumes.
	s := f.enqueue(t, CreateRequest{Action: ActionDown})
	require.Equal(t, "DOCKER_HOST='unix:///var/run/docker.sock' docker compose -p 'demo' --project-directory '"+managedDir+"' down", f.rem.cmd(t, "down").cmd)
	require.Equal(t, StatusSucceeded, f.store.dep(t, s.ID).Status)
	require.Equal(t, "stopped", f.store.app(f.app.ID).RuntimeState)

	s = f.enqueue(t, CreateRequest{Action: ActionDown, RemoveVolumes: true, ConfirmProject: project})
	require.True(t, strings.HasSuffix(f.rem.calls[len(f.rem.calls)-1].cmd, " down -v"))
	require.True(t, f.store.dep(t, s.ID).RemoveVolumes)
	require.Equal(t, []string{"docker.compose.deploy.down", "docker.compose.down_volumes"}, f.store.actions())
}

func TestPull_RequiresPriorDeploy(t *testing.T) {
	f := newFixture(t)
	for _, a := range []string{ActionPull, ActionDown} {
		_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: a})
		requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.not_deployed")
	}
	_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: "restart"})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose.action_invalid")
	require.Empty(t, f.rem.steps())

	f.store.addUp(f.app.ID, []string{"compose.yaml"}, nil)
	f.store.apps[f.app.ID].LastDeployedSHA = testSHA
	f.store.apps[f.app.ID].RuntimeState = "deployed"
	s := f.enqueue(t, CreateRequest{Action: ActionPull})
	require.Equal(t, []string{"pull"}, f.rem.steps())
	require.Contains(t, f.rem.cmd(t, "pull").cmd, "--project-directory '"+managedDir+"' pull")
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusSucceeded, d.Status)
	require.Equal(t, testSHA, d.CommitSHA)
	require.Equal(t, "deployed", f.store.app(f.app.ID).RuntimeState)
}

func TestEnqueue_BusyWhenActiveInMemory(t *testing.T) {
	f := newFixture(t)
	f.rem.block["pull"] = true
	f.r.timeout = 2 * time.Second
	f.store.addUp(f.app.ID, []string{"compose.yaml"}, nil)
	_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: ActionPull})
	require.NoError(t, err)
	_, err = f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")
	_, err = f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{Mode: ModeDetach})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")
	f.r.Wait()
}

func TestRedact_AppliedToPersistedOutput(t *testing.T) {
	f := newFixture(t)
	leak := []byte("env=" + envSecret + " token=" + tokenSecret + " ssh=" + sshPassword)
	f.rem.results["pull"] = &dockerssh.RunResult{Stdout: leak, Stderr: append([]byte{0}, leak...)}
	f.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1, Stderr: leak}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})

	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	for _, secret := range []string{envSecret, tokenSecret, sshPassword} {
		require.NotContains(t, d.Output, secret)
		require.NotContains(t, d.Error, secret)
	}
	require.Contains(t, d.Output, "env=****** token=****** ssh=******")
	require.NotContains(t, d.Output, "\x00")
	require.Equal(t, "docker compose up failed", d.Error)

	// Output is capped even when every step is chatty.
	f2 := newFixture(t)
	big := []byte(strings.Repeat("x", 2*64<<10))
	f2.rem.results["pull"] = &dockerssh.RunResult{Stdout: big}
	f2.rem.results["up"] = &dockerssh.RunResult{Stdout: big}
	s = f2.enqueue(t, CreateRequest{Action: ActionUp})
	require.LessOrEqual(t, len(f2.store.dep(t, s.ID).Output), 64<<10)
}

func TestOutput_SecretSplitAtCaptureLimitIsDropped(t *testing.T) {
	// The stream filled the capture limit and its cut split a secret: the
	// unmaskable prefix sits in the kept tail and must not be persisted.
	f := newFixture(t)
	prefix := envSecret[:len(envSecret)-3]
	stdout := []byte(strings.Repeat("x", runLimit-len(prefix)) + prefix)
	f.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1, Stdout: stdout, Stderr: []byte("boom\n")}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.NotContains(t, d.Output, prefix[:4])
	require.Contains(t, d.Output, "[... stream truncated ...]")
	require.True(t, strings.HasSuffix(d.Output, "boom\n"), "stderr after the cut stream is kept")

	// A stream below the limit is kept whole.
	f2 := newFixture(t)
	f2.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1, Stdout: []byte("short tail hunt\n")}
	s = f2.enqueue(t, CreateRequest{Action: ActionUp})
	require.Contains(t, f2.store.dep(t, s.ID).Output, "short tail hunt\n")
	require.NotContains(t, f2.store.dep(t, s.ID).Output, "stream truncated")
}

func TestOutput_FinalStepSurvivesHugeEarlierStep(t *testing.T) {
	f := newFixture(t)
	f.rem.results["pull"] = &dockerssh.RunResult{Stdout: []byte(strings.Repeat("layer: downloading\n", 20000))}
	f.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1, Stderr: []byte("Bind for 0.0.0.0:80 failed: port is already allocated")}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.LessOrEqual(t, len(d.Output), 64<<10)
	require.Contains(t, d.Output, "$ version\n", "the head is kept")
	require.Contains(t, d.Output, "[... output truncated ...]")
	require.True(t, strings.HasSuffix(d.Output, "$ up\nBind for 0.0.0.0:80 failed: port is already allocated\n"),
		"the failing final step is kept: %q", d.Output[len(d.Output)-120:])
}

func TestDeleteApp_RemovesOnlyManifestAndEnv(t *testing.T) {
	f := newFixture(t)
	f.store.addUp(f.app.ID, []string{"compose.yaml", "conf/a.conf"}, []string{"demo_data"})
	f.store.apps[f.app.ID].RuntimeState = "deployed"
	res, err := f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{Mode: ModeTeardown, RemoveVolumes: true, ConfirmProject: project})
	require.NoError(t, err)
	require.True(t, res.LeftoverNote)

	require.Equal(t, []string{"down", "remove"}, f.rem.steps())
	require.True(t, strings.HasSuffix(f.rem.cmd(t, "down").cmd, " down -v"))
	require.Equal(t, `rm -f -- '`+managedDir+`/compose.yaml' '`+managedDir+`/conf/a.conf' '`+managedDir+`/.env'`, f.rem.cmd(t, "remove").cmd)
	for _, c := range f.rem.calls {
		require.NotContains(t, c.cmd, "rm -rf", "the managed directory is never removed recursively")
	}
	require.Equal(t, []string{"docker.compose.deploy.down"}, f.rem.purposes)
	require.True(t, f.store.app(f.app.ID).DeletedAt.Valid)
	require.Equal(t, []string{"docker.compose.down_volumes", "docker.compose_app.delete"}, f.store.actions())
	down := f.store.deps[len(f.store.deps)-1]
	require.Equal(t, ActionDown, down.Action)
	require.Equal(t, StatusSucceeded, down.Status)
	require.True(t, down.RemoveVolumes)

	_, err = f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{})
	requireBiz(t, err, apperr.CodeNotFound, "docker.compose_app.not_found")
}

func TestDeleteApp_NeverDeployedSkipsRemote(t *testing.T) {
	f := newFixture(t)
	res, err := f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{})
	require.NoError(t, err)
	require.True(t, res.LeftoverNote)
	require.Empty(t, f.rem.steps())
	require.True(t, f.store.app(f.app.ID).DeletedAt.Valid)
	require.Equal(t, []string{"docker.compose_app.delete"}, f.store.actions())
}

func TestDeleteApp_DetachWhenHostUnreachable(t *testing.T) {
	f := newFixture(t)
	f.store.addUp(f.app.ID, []string{"compose.yaml"}, nil)
	f.rem.dialErr = apperr.New(apperr.CodeDockerHostUnreachable, "docker.host.unreachable", "SSH host unreachable")

	_, err := f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{Mode: ModeTeardown})
	requireBiz(t, err, apperr.CodeDockerHostUnreachable, "")
	require.False(t, f.store.app(f.app.ID).DeletedAt.Valid)
	down := f.store.deps[len(f.store.deps)-1]
	require.Equal(t, StatusFailed, down.Status)
	require.Equal(t, "SSH host unreachable", down.Error)

	_, err = f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{Mode: ModeDetach, RemoveVolumes: true, ConfirmProject: project})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose.remove_volumes_invalid")

	res, err := f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{Mode: ModeDetach})
	require.NoError(t, err)
	require.False(t, res.LeftoverNote)
	require.Empty(t, f.rem.steps())
	require.True(t, f.store.app(f.app.ID).DeletedAt.Valid)
	require.Equal(t, []string{"docker.compose.deploy.down", "docker.compose_app.detach"}, f.store.actions())
}

func TestDeploymentTimeoutMarksFailed(t *testing.T) {
	f := newFixture(t)
	f.r.timeout = 300 * time.Millisecond
	f.rem.block["pull"] = true
	s := f.enqueue(t, CreateRequest{Action: ActionUp})

	require.Equal(t, []string{"version", "extract", "config", "replace", "pull"}, f.rem.steps(),
		"no command is sent on a client that timed out")
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "deployment timed out", d.Error)
	require.NotNil(t, d.FinishedAt)
	require.Equal(t, StatusFailed, f.store.app(f.app.ID).LastDeployStatus)
	require.Equal(t, 1, f.rem.closed)
}

func TestRun_PanicMarksFailed(t *testing.T) {
	f := newFixture(t)
	f.store.apps[f.app.ID].ProjectName = "Bad Name" // constructors panic on invalid tokens
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "internal error", d.Error)
}

func TestListAndGet(t *testing.T) {
	f := newFixture(t)
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	list, err := f.r.List(t.Context(), f.app.ID, ListQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	require.Equal(t, s.ID, list.Items[0].ID)

	det, err := f.r.Get(t.Context(), f.app.ID, s.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"web": "nginx:1"}, det.Services)
	require.Equal(t, []string{"demo_data"}, det.Volumes)
	require.Equal(t, []string{"compose.yaml", "conf/a.conf"}, det.Manifest)
	b, _ := json.Marshal(det)
	require.NotContains(t, string(b), envSecret)

	_, err = f.r.Get(t.Context(), f.app.ID, 9999)
	requireBiz(t, err, apperr.CodeNotFound, "docker.compose.deployment_not_found")
	_, err = f.r.List(context.Background(), 9999, ListQuery{})
	requireBiz(t, err, apperr.CodeNotFound, "docker.compose_app.not_found")
}

func itoa(v uint64) string { return strconv.FormatUint(v, 10) }

func TestUp_FailureAfterReplaceRecordsDelivery(t *testing.T) {
	f := newFixture(t)
	f.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1, Stderr: []byte("port is already allocated")}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})

	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, []string{"compose.yaml", "conf/a.conf"}, jsonStrings(t, d.Manifest), "delivered manifest is kept")
	require.JSONEq(t, `{"web":"nginx:1"}`, string(d.Services))
	a := f.store.app(f.app.ID)
	require.True(t, a.EverDeployed, "replace completed: the project is delivered")
	require.Equal(t, StatusFailed, a.LastDeployStatus)
	require.Empty(t, a.LastDeployedSHA)

	// The next up removes stale files against the delivered manifest.
	f.rem.results["up"] = nil
	f.git.files = map[string]string{"app/compose.yaml": "services: {}\n"}
	f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Contains(t, f.rem.calls[len(f.rem.calls)-3].cmd, `rm -f -- '`+managedDir+`/conf/a.conf' && cp -Rp`)

	// down and teardown are allowed and remove the delivered files.
	f2 := newFixture(t)
	f2.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1}
	f2.enqueue(t, CreateRequest{Action: ActionUp})
	f2.rem.calls = nil
	f2.enqueue(t, CreateRequest{Action: ActionDown})
	require.Equal(t, []string{"down"}, f2.rem.steps())
	f2.rem.calls = nil
	res, err := f2.r.Teardown(t.Context(), 1, "", "", f2.app.ID, DeleteRequest{})
	require.NoError(t, err)
	require.True(t, res.LeftoverNote)
	require.Equal(t, []string{"down", "remove"}, f2.rem.steps())
	require.Equal(t, `rm -f -- '`+managedDir+`/compose.yaml' '`+managedDir+`/conf/a.conf' '`+managedDir+`/.env'`, f2.rem.cmd(t, "remove").cmd)
}

func TestUp_TargetChangedFailsDeployment(t *testing.T) {
	// The target changes after delivery: MarkDeployed must not apply.
	f := newFixture(t)
	f.rem.onStep["up"] = func() {
		f.store.mu.Lock()
		f.store.apps[f.app.ID].HostID = 99
		f.store.mu.Unlock()
	}
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "the application's host, project or the host's compose directory changed during the deployment", d.Error)
	a := f.store.app(f.app.ID)
	require.Empty(t, a.LastDeployedSHA)
	require.Equal(t, StatusFailed, a.LastDeployStatus)
	require.Equal(t, "not_deployed", a.RuntimeState)

	// The target changes before delivery is recorded: nothing runs after replace.
	f2 := newFixture(t)
	f2.rem.onStep["replace"] = func() {
		f2.store.mu.Lock()
		f2.store.apps[f2.app.ID].ProjectName = "other"
		f2.store.mu.Unlock()
	}
	s = f2.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t, []string{"version", "extract", "config", "replace"}, f2.rem.steps())
	d = f2.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "the application's host, project or the host's compose directory changed during the deployment", d.Error)
	require.False(t, f2.store.app(f2.app.ID).EverDeployed)
}

func TestDown_RequiresDelivery(t *testing.T) {
	f := newFixture(t)
	_, err := f.r.Enqueue(t.Context(), 1, "", "", f.app.ID, CreateRequest{Action: ActionDown})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.not_deployed")
	f.store.apps[f.app.ID].EverDeployed = true
	f.enqueue(t, CreateRequest{Action: ActionDown})
	require.Equal(t, []string{"down"}, f.rem.steps())
}

func TestUp_PinsObservedGitHostKeyAndRejectsMismatch(t *testing.T) {
	f := newFixture(t)
	f.git.serverFP = "SHA256:first"
	s := f.enqueue(t, CreateRequest{Action: ActionUp})
	require.Equal(t, StatusSucceeded, f.store.dep(t, s.ID).Status)
	require.Equal(t, "SHA256:first", f.git.pinned, "an unset fingerprint is pinned after checkout")
	require.Equal(t, 1, f.git.pins)

	// The server key changes: the pinned key no longer matches.
	f.git.serverFP = "SHA256:other"
	f.rem.calls = nil
	s = f.enqueue(t, CreateRequest{Action: ActionUp})
	d := f.store.dep(t, s.ID)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "git host key does not match the pinned fingerprint", d.Error)
	require.Empty(t, f.rem.steps(), "nothing is sent to the host")
	require.Equal(t, "SHA256:first", f.git.pinned)
}

func TestUp_RecordsDeployedSource(t *testing.T) {
	f := newFixture(t)
	f.enqueue(t, CreateRequest{Action: ActionUp})
	a := f.store.app(f.app.ID)
	require.NotNil(t, a.DeployedRepoID)
	require.Equal(t, f.app.RepoID, *a.DeployedRepoID)
	require.NotNil(t, a.DeployedBranch)
	require.Equal(t, "main", *a.DeployedBranch)
	require.NotNil(t, a.DeployedPath)
	require.Equal(t, "app", *a.DeployedPath)

	// A failure after replace marks the app delivered but records no source:
	// the source stays paired with last_deployed_sha, set only on success.
	f2 := newFixture(t)
	f2.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1}
	f2.enqueue(t, CreateRequest{Action: ActionUp})
	a = f2.store.app(f2.app.ID)
	require.True(t, a.EverDeployed)
	require.Empty(t, a.LastDeployedSHA)
	require.Nil(t, a.DeployedRepoID)
	require.Nil(t, a.DeployedBranch)
	require.Nil(t, a.DeployedPath)
}

func TestTeardown_RechecksEverDeployedUnderLock(t *testing.T) {
	// The snapshot says never deployed, but an up delivered files before the
	// delete took the row lock: the delete must not skip the teardown.
	f := newFixture(t)
	f.store.beforeDelete = func() {
		f.store.apps[f.app.ID].EverDeployed = true
	}
	_, err := f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")
	require.False(t, f.store.app(f.app.ID).DeletedAt.Valid, "the application is kept")
	require.Empty(t, f.rem.steps())

	// The retry sees the delivery and tears down.
	f.store.beforeDelete = nil
	f.store.addUp(f.app.ID, []string{"compose.yaml"}, nil)
	_, err = f.r.Teardown(t.Context(), 1, "", "", f.app.ID, DeleteRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{"down", "remove"}, f.rem.steps())
	require.True(t, f.store.app(f.app.ID).DeletedAt.Valid)

	// detach never needs the delivery state.
	f2 := newFixture(t)
	f2.store.beforeDelete = func() { f2.store.apps[f2.app.ID].EverDeployed = true }
	_, err = f2.r.Teardown(t.Context(), 1, "", "", f2.app.ID, DeleteRequest{Mode: ModeDetach})
	require.NoError(t, err)
	require.True(t, f2.store.app(f2.app.ID).DeletedAt.Valid)
}
