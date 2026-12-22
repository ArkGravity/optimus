//go:build dbtest

package deploy

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/composeapp"
)

type dbFixture struct {
	db  *gorm.DB
	r   *Runner
	rem *fakeRemote
	app *models.DockerComposeApp
}

func newDBFixture(t *testing.T) *dbFixture {
	t.Helper()
	gdb, cleanup := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(cleanup)
	repo := &models.CredentialGitRepo{Name: "r1", URL: "https://example.com/o/r.git", AuthType: "none"}
	require.NoError(t, gdb.Create(repo).Error)
	root := composeRoot
	h := &models.DockerHost{Name: "h1", Host: "10.0.0.5", Port: 22, SocketPath: "/var/run/docker.sock",
		AuthType: "password", Username: "root", PasswordEnc: []byte(sshPassword), ComposeRoot: &root}
	require.NoError(t, gdb.Create(h).Error)
	app := &models.DockerComposeApp{Name: "app", RepoID: repo.ID, Branch: "main", Path: "app", HostID: h.ID,
		ProjectName: project, EnvEnc: []byte("sealed"), EnvKeys: models.StringArray{"TAG"}, EnvRevision: 2}
	require.NoError(t, gdb.Create(app).Error)

	rem := newFakeRemote()
	rem.results["config"] = &dockerssh.RunResult{Stdout: []byte(okConfig)}
	g := &fakeGit{files: map[string]string{"app/compose.yaml": "services: {}\n"}}
	r := newRunner(deps{
		store:    NewRepo(gdb, composeapp.NewRepo(gdb), audit.NewRecorder(gdb)),
		connect:  rem.connect,
		git:      g,
		checkout: g.checkout,
		env:      &fakeEnv{vars: map[string]string{"TAG": "1"}},
		cipher:   plainCipher{},
	})
	return &dbFixture{db: gdb, r: r, rem: rem, app: app}
}

func (f *dbFixture) insert(t *testing.T, action, status string) *models.DockerComposeDeployment {
	t.Helper()
	d := newDeployment(f.app.ID, action, testSHA, false, status, 0)
	if action == ActionUp && status == StatusSucceeded {
		d.Manifest = []byte(`["compose.yaml"]`)
	}
	require.NoError(t, f.db.Create(d).Error)
	if action == ActionUp && status == StatusSucceeded {
		require.NoError(t, f.db.Model(&models.DockerComposeApp{}).Where("id = ?", f.app.ID).
			Update("ever_deployed", true).Error)
	}
	return d
}

func (f *dbFixture) reload(t *testing.T) models.DockerComposeApp {
	t.Helper()
	var a models.DockerComposeApp
	require.NoError(t, f.db.Unscoped().First(&a, f.app.ID).Error)
	return a
}

func (f *dbFixture) auditCount(t *testing.T, action string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.db.Model(&models.AuditLog{}).
		Where("action = ? AND target_id = ?", action, strconv.FormatUint(f.app.ID, 10)).Count(&n).Error)
	return n
}

func TestEnqueue_BusyWhenActive(t *testing.T) {
	f := newDBFixture(t)
	f.insert(t, ActionUp, StatusSucceeded)
	f.insert(t, ActionPull, StatusPending)

	_, err := f.r.Enqueue(t.Context(), 0, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")
	_, err = f.r.Teardown(t.Context(), 0, "", "", f.app.ID, DeleteRequest{Mode: ModeTeardown})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")
	_, err = f.r.Teardown(t.Context(), 0, "", "", f.app.ID, DeleteRequest{Mode: ModeDetach})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")

	require.Empty(t, f.rem.steps())
	require.False(t, f.reload(t).DeletedAt.Valid)
	require.Zero(t, f.auditCount(t, "docker.compose.deploy.up"), "a refused deployment is not audited")
}

func TestFailInterrupted_UnblocksApp(t *testing.T) {
	f := newDBFixture(t)
	running := f.insert(t, ActionUp, StatusRunning)
	done := f.insert(t, ActionPull, StatusSucceeded) // not active, untouched

	require.NoError(t, f.r.FailInterrupted(t.Context()))
	var d models.DockerComposeDeployment
	require.NoError(t, f.db.First(&d, running.ID).Error)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "interrupted", d.Error)
	require.NotNil(t, d.FinishedAt)
	var other models.DockerComposeDeployment
	require.NoError(t, f.db.First(&other, done.ID).Error)
	require.Equal(t, StatusSucceeded, other.Status)
	require.Equal(t, StatusFailed, f.reload(t).LastDeployStatus)

	s, err := f.r.Enqueue(t.Context(), 0, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	require.NoError(t, err)
	f.r.Wait()
	var next models.DockerComposeDeployment
	require.NoError(t, f.db.First(&next, s.ID).Error)
	require.Equal(t, StatusSucceeded, next.Status, next.Error)
}

func TestRepo_UpPersistsResultAndAudit(t *testing.T) {
	f := newDBFixture(t)
	s, err := f.r.Enqueue(t.Context(), 0, "10.1.1.1", "ua", f.app.ID, CreateRequest{Action: ActionUp})
	require.NoError(t, err)
	f.r.Wait()

	var d models.DockerComposeDeployment
	require.NoError(t, f.db.First(&d, s.ID).Error)
	require.Equal(t, StatusSucceeded, d.Status, d.Error)
	require.NotNil(t, d.StartedAt)
	require.NotNil(t, d.FinishedAt)
	require.JSONEq(t, `{"web":"nginx:1"}`, string(d.Services))
	require.JSONEq(t, `["demo_data"]`, string(d.Volumes))
	require.JSONEq(t, `["compose.yaml"]`, string(d.Manifest))
	a := f.reload(t)
	require.Equal(t, testSHA, a.LastDeployedSHA)
	require.Equal(t, 2, *a.LastDeployedEnvRevision)
	require.Equal(t, "deployed", a.RuntimeState)
	require.True(t, a.EverDeployed)
	require.Equal(t, f.app.RepoID, *a.DeployedRepoID)
	require.Equal(t, "main", *a.DeployedBranch)
	require.Equal(t, "app", *a.DeployedPath)

	var ev models.AuditLog
	require.NoError(t, f.db.Where("action = ?", "docker.compose.deploy.up").First(&ev).Error)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(ev.Payload, &payload))
	require.EqualValues(t, s.ID, payload["deployment_id"])

	// A claimed deployment cannot be claimed again.
	got, err := f.r.store.Claim(t.Context(), s.ID)
	require.NoError(t, err)
	require.Nil(t, got)

	list, err := f.r.List(t.Context(), f.app.ID, ListQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	det, err := f.r.Get(t.Context(), f.app.ID, s.ID)
	require.NoError(t, err)
	require.Contains(t, det.Output, "$ up")
}

func TestRepo_TeardownSoftDeletesAndDropsEnv(t *testing.T) {
	f := newDBFixture(t)
	f.insert(t, ActionUp, StatusSucceeded)
	res, err := f.r.Teardown(t.Context(), 0, "", "", f.app.ID, DeleteRequest{})
	require.NoError(t, err)
	require.True(t, res.LeftoverNote)
	require.Equal(t, []string{"down", "remove"}, f.rem.steps())

	a := f.reload(t)
	require.True(t, a.DeletedAt.Valid)
	require.Nil(t, a.EnvEnc)
	require.Equal(t, "stopped", a.RuntimeState)
	require.EqualValues(t, 1, f.auditCount(t, "docker.compose_app.delete"))
	require.EqualValues(t, 1, f.auditCount(t, "docker.compose.deploy.down"))
	var down models.DockerComposeDeployment
	require.NoError(t, f.db.Where("action = ?", ActionDown).First(&down).Error)
	require.Equal(t, StatusSucceeded, down.Status)

	_, err = f.r.Enqueue(t.Context(), 0, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	requireBiz(t, err, apperr.CodeNotFound, "docker.compose_app.not_found")
}

func TestRepo_UpFailureAfterReplaceRecordsDelivery(t *testing.T) {
	f := newDBFixture(t)
	f.rem.results["up"] = &dockerssh.RunResult{ExitCode: 1}
	s, err := f.r.Enqueue(t.Context(), 0, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	require.NoError(t, err)
	f.r.Wait()

	var d models.DockerComposeDeployment
	require.NoError(t, f.db.First(&d, s.ID).Error)
	require.Equal(t, StatusFailed, d.Status)
	require.JSONEq(t, `["compose.yaml"]`, string(d.Manifest))
	a := f.reload(t)
	require.True(t, a.EverDeployed)
	require.Equal(t, StatusFailed, a.LastDeployStatus)
	require.Empty(t, a.LastDeployedSHA)
	require.Nil(t, a.DeployedRepoID, "the source is recorded only with a successful up")
	require.Nil(t, a.DeployedBranch)
	require.Nil(t, a.DeployedPath)

	last, err := f.r.store.LastDelivered(t.Context(), f.app.ID)
	require.NoError(t, err)
	require.NotNil(t, last)
	require.Equal(t, s.ID, last.ID)

	f.rem.calls = nil
	res, err := f.r.Teardown(t.Context(), 0, "", "", f.app.ID, DeleteRequest{})
	require.NoError(t, err)
	require.True(t, res.LeftoverNote)
	require.Equal(t, []string{"down", "remove"}, f.rem.steps())
	require.Equal(t, `rm -f -- '`+managedDir+`/compose.yaml' '`+managedDir+`/.env'`, f.rem.cmd(t, "remove").cmd)
	require.True(t, f.reload(t).DeletedAt.Valid)
}

func TestRepo_MarkDeployedTargetChanged(t *testing.T) {
	f := newDBFixture(t)
	h2 := &models.DockerHost{Name: "h2", Host: "10.0.0.6", Port: 22, SocketPath: "/var/run/docker.sock",
		AuthType: "password", Username: "root", PasswordEnc: []byte("x")}
	require.NoError(t, f.db.Create(h2).Error)
	// The target moves while up runs (bypassing the service guard).
	f.rem.onStep["up"] = func() {
		require.NoError(t, f.db.Model(&models.DockerComposeApp{}).Where("id = ?", f.app.ID).
			Update("host_id", h2.ID).Error)
	}
	s, err := f.r.Enqueue(t.Context(), 0, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	require.NoError(t, err)
	f.r.Wait()

	var d models.DockerComposeDeployment
	require.NoError(t, f.db.First(&d, s.ID).Error)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "the application's host, project or the host's compose directory changed during the deployment", d.Error)
	require.NotNil(t, d.FinishedAt)
	a := f.reload(t)
	require.Empty(t, a.LastDeployedSHA)
	require.Equal(t, "not_deployed", a.RuntimeState)
	require.Equal(t, StatusFailed, a.LastDeployStatus)
}

func TestRepo_RootChangeDuringDeliveryIsNotRecorded(t *testing.T) {
	f := newDBFixture(t)
	// The host's compose root moves while the files are being replaced
	// (bypassing the service lock): the delivery must not be recorded.
	f.rem.onStep["replace"] = func() {
		require.NoError(t, f.db.Model(&models.DockerHost{}).Where("id = ?", f.app.HostID).
			Update("compose_root", "/srv/other").Error)
	}
	s, err := f.r.Enqueue(t.Context(), 0, "", "", f.app.ID, CreateRequest{Action: ActionUp})
	require.NoError(t, err)
	f.r.Wait()

	var d models.DockerComposeDeployment
	require.NoError(t, f.db.First(&d, s.ID).Error)
	require.Equal(t, StatusFailed, d.Status)
	require.Equal(t, "the application's host, project or the host's compose directory changed during the deployment", d.Error)
	require.JSONEq(t, `[]`, string(d.Manifest))
	require.False(t, f.reload(t).EverDeployed)
}

func TestRepo_DeleteAppRechecksDeliveryUnderLock(t *testing.T) {
	f := newDBFixture(t)
	// The caller's snapshot said never deployed; an up delivered since.
	require.NoError(t, f.db.Model(&models.DockerComposeApp{}).Where("id = ?", f.app.ID).
		Update("ever_deployed", true).Error)
	ev := appEvent(0, "", "", "docker.compose_app.delete", f.app, map[string]any{})
	err := f.r.store.DeleteApp(t.Context(), f.app.ID, ev, true)
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy")
	require.False(t, f.reload(t).DeletedAt.Valid)
	require.Zero(t, f.auditCount(t, "docker.compose_app.delete"))

	// Without the delivery precondition (detach) the delete proceeds.
	require.NoError(t, f.r.store.DeleteApp(t.Context(), f.app.ID, ev, false))
	require.True(t, f.reload(t).DeletedAt.Valid)
}
