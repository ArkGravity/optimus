//go:build dbtest

package composeapp_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/gitsrc"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/credentials/gitrepo"
	"github.com/ArkGravity/optimus/internal/modules/credentials/vault"
	"github.com/ArkGravity/optimus/internal/modules/docker/composeapp"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
)

const headSHA = "1111111111111111111111111111111111111111"

type fakes struct {
	cancel      context.CancelFunc
	fingerprint string
	mu          sync.Mutex
	branches    map[string]string
	containers  []composeapp.ContainerInfo
	contErr     error
	checkouts   []string
	// sources records "url branch" per checkout.
	sources []string
}

// mismatch mimics gitsrc: a pinned key that differs from the server key fails.
func (f *fakes) mismatch(a gitsrc.Auth) error {
	if a.PinnedHostKey != nil && *a.PinnedHostKey != "" && *a.PinnedHostKey != f.fingerprint {
		return apperr.New(apperr.CodeDockerHostKeyMismatch, "credentials.git_repo.host_key_mismatch", "git host key does not match the pinned fingerprint")
	}
	return nil
}

func (f *fakes) ls(_ context.Context, _ string, a gitsrc.Auth) (*gitsrc.Remote, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancel != nil {
		f.cancel()
	}
	if err := f.mismatch(a); err != nil {
		return nil, nil, err
	}
	r := &gitsrc.Remote{HostKeyFingerprint: f.fingerprint}
	for b := range f.branches {
		r.Branches = append(r.Branches, b)
	}
	return r, f.branches, nil
}

func (f *fakes) checkout(_ context.Context, url, branch, sha string, a gitsrc.Auth) (*gitsrc.Tree, error) {
	f.mu.Lock()
	f.checkouts = append(f.checkouts, sha)
	f.sources = append(f.sources, url+" "+branch)
	fp := f.fingerprint
	err := f.mismatch(a)
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	fs := memfs.New()
	for _, dir := range []string{"app", "other"} {
		_ = fs.MkdirAll(dir, 0o755)
		w, _ := fs.Create(dir + "/compose.yaml")
		_, _ = w.Write([]byte("services: {}\n"))
		_ = w.Close()
	}
	if sha == "" {
		sha = headSHA
	}
	return &gitsrc.Tree{FS: fs, SHA: sha, HostKeyFingerprint: fp}, nil
}

func (f *fakes) list(context.Context, uint64, uint64, string) ([]composeapp.ContainerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.containers, f.contErr
}

type fixture struct {
	svc    *composeapp.Service
	repos  *gitrepo.Service
	hosts  *host.Service
	cipher *vault.Cipher
	fk     *fakes
	db     *gorm.DB
	repoID uint64
	hostID uint64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	gdb, cleanup := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(cleanup)
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	cipher, err := vault.NewCipher(key)
	require.NoError(t, err)
	rec := audit.NewRecorder(gdb)
	creds := credentials.New(gdb, cipher, rec)

	repoSvc := gitrepo.NewService(gitrepo.NewRepo(gdb), cipher, creds.SSH, rec)
	hostSvc := host.NewService(host.NewRepo(gdb), cipher, creds.Consumer, nil, rec)
	fk := &fakes{branches: map[string]string{"main": headSHA, "dev": headSHA}}
	repoSvc.SetGit(fk.ls, fk.checkout)
	appRepo := composeapp.NewRepo(gdb)
	repoSvc.SetInUseCounter(appRepo)
	svc := composeapp.NewService(appRepo, repoSvc, hostSvc, cipher, rec)
	svc.SetContainers(fk.list)

	r := &models.CredentialGitRepo{Name: "r1", URL: "https://example.com/o/r.git", AuthType: "none"}
	require.NoError(t, gdb.Create(r).Error)
	h := &models.DockerHost{Name: "h1", Host: "10.0.0.5", Port: 22, SocketPath: "/var/run/docker.sock", AuthType: "password", Username: "root", PasswordEnc: []byte("x")}
	require.NoError(t, gdb.Create(h).Error)
	return &fixture{svc: svc, repos: repoSvc, hosts: hostSvc, cipher: cipher, fk: fk, db: gdb, repoID: r.ID, hostID: h.ID}
}

func (f *fixture) req(name, project string) composeapp.CreateRequest {
	return composeapp.CreateRequest{Name: name, RepoID: f.repoID, Branch: "main", Path: "app", HostID: f.hostID, ProjectName: project}
}

func (f *fixture) create(t *testing.T, name, project string) *composeapp.Detail {
	t.Helper()
	d, err := f.svc.Create(t.Context(), 0, "", "", f.req(name, project))
	require.NoError(t, err)
	return d
}

func requireBiz(t *testing.T, err error, code apperr.Code, key string) {
	t.Helper()
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, "expected BizError, got %v", err)
	require.Equal(t, code, be.Code)
	if key != "" {
		require.Equal(t, key, be.MessageKey)
	}
}

func TestCreate_StoresBindingAndAudits(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	require.Equal(t, "r1", d.RepoName)
	require.Equal(t, "h1", d.HostName)
	require.Equal(t, "not_deployed", d.RuntimeState)
	require.Empty(t, d.EnvKeys)
	var n int64
	require.NoError(t, f.db.Model(&models.AuditLog{}).Where("action = ?", "docker.compose_app.create").Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestCreate_RefusesExistingProjectOnHost(t *testing.T) {
	f := newFixture(t)
	f.fk.containers = []composeapp.ContainerInfo{{Service: "web", Image: "nginx", State: "running"}}
	_, err := f.svc.Create(t.Context(), 0, "", "", f.req("app1", "web"))
	requireBiz(t, err, apperr.CodeDockerComposeProjectExists, "docker.compose_app.project_exists")
}

func TestCreate_RefusesUnknownBranch(t *testing.T) {
	f := newFixture(t)
	req := f.req("app1", "web")
	req.Branch = "nope"
	_, err := f.svc.Create(t.Context(), 0, "", "", req)
	requireBiz(t, err, apperr.CodeGitRefNotFound, "")
}

func TestCreate_RefusesInvalidInputAndUnreachableHost(t *testing.T) {
	f := newFixture(t)
	req := f.req("app1", "Bad Name")
	_, err := f.svc.Create(t.Context(), 0, "", "", req)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.project_invalid")
	req = f.req("app1", "web")
	req.Path = "../etc"
	_, err = f.svc.Create(t.Context(), 0, "", "", req)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.path_invalid")
	f.fk.contErr = apperr.New(apperr.CodeDockerHostUnreachable, "docker.host.unreachable", "x")
	_, err = f.svc.Create(t.Context(), 0, "", "", f.req("app1", "web"))
	requireBiz(t, err, apperr.CodeDockerHostUnreachable, "")
}

func TestCreate_RefusesSoftDeletedParents(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.hosts.Delete(t.Context(), 0, "", "", f.hostID))
	_, err := f.svc.Create(t.Context(), 0, "", "", f.req("app1", "web"))
	requireBiz(t, err, apperr.CodeNotFound, "docker.host.not_found")
}

func TestUpdate_HostImmutableAfterDeploy(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	h2 := &models.DockerHost{Name: "h2", Host: "10.0.0.6", Port: 22, SocketPath: "/var/run/docker.sock", AuthType: "password", Username: "root", PasswordEnc: []byte("x")}
	require.NoError(t, f.db.Create(h2).Error)

	// Before the first deploy the host may change.
	got, err := f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{HostID: &h2.ID})
	require.NoError(t, err)
	require.Equal(t, h2.ID, got.HostID)

	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		return f.svc.Repo().MarkDeployed(t.Context(), tx, d.ID, headSHA, 0)
	}))
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{HostID: &f.hostID})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.immutable_after_deploy")
	pn := "other"
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{ProjectName: &pn})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.immutable_after_deploy")

	// Branch and description stay editable; an unchanged host is accepted.
	b, desc := "dev", "hello"
	got, err = f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{Branch: &b, Description: &desc, HostID: &h2.ID})
	require.NoError(t, err)
	require.Equal(t, "dev", got.Branch)
}

func TestPutEnv_KeysOnlyInResponseAndAudit(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	out, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"B_KEY": "s3cret-b", "A_KEY": "s3cret-a"}, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"A_KEY", "B_KEY"}, out.Keys)
	b, _ := json.Marshal(out)
	require.NotContains(t, string(b), "s3cret")

	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	b, _ = json.Marshal(got)
	require.NotContains(t, string(b), "s3cret")
	require.Equal(t, []string{"A_KEY", "B_KEY"}, got.EnvKeys)

	var ev models.AuditLog
	require.NoError(t, f.db.Where("action = ? AND target_id = ?", "docker.compose_app.env", strconv.FormatUint(d.ID, 10)).First(&ev).Error)
	require.NotContains(t, string(ev.Payload), "s3cret")
	require.Contains(t, string(ev.Payload), "A_KEY")

	var row models.DockerComposeApp
	require.NoError(t, f.db.First(&row, d.ID).Error)
	require.NotContains(t, string(row.EnvEnc), "s3cret")
	secrets, err := f.svc.EnvSecrets(t.Context(), &row)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"A_KEY": "s3cret-a", "B_KEY": "s3cret-b"}, secrets)
}

func TestPutEnv_Validation(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	_, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"1BAD": "x"}, nil)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_key_invalid")
	big := make([]byte, 8193)
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"K": string(big)}, nil)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_value_too_long")
	many := map[string]string{}
	for i := 0; i < 201; i++ {
		many["K"+strconv.Itoa(i)] = "v"
	}
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, many, nil)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_too_many")
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", 9999, map[string]string{"A": "1"}, nil)
	requireBiz(t, err, apperr.CodeNotFound, "docker.compose_app.not_found")
}

func TestPutEnv_MergesAndBumpsRevisionOnlyOnChange(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	require.Equal(t, 0, d.EnvRevision)
	o1, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"A": "1", "B": "2"}, nil)
	require.NoError(t, err)
	require.Equal(t, 1, o1.Revision)

	// Setting one key keeps the others; unknown unset keys are ignored.
	o2, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"C": "3"}, []string{"NOPE"})
	require.NoError(t, err)
	require.Equal(t, []string{"A", "B", "C"}, o2.Keys)
	require.Equal(t, 2, o2.Revision)

	// Unsetting one key keeps the rest.
	o3, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, nil, []string{"B"})
	require.NoError(t, err)
	require.Equal(t, []string{"A", "C"}, o3.Keys)
	require.Equal(t, 3, o3.Revision)

	// A request that leaves the map unchanged does not bump the revision.
	o4, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"A": "1"}, []string{"NOPE"})
	require.NoError(t, err)
	require.Equal(t, 3, o4.Revision)

	var row models.DockerComposeApp
	require.NoError(t, f.db.First(&row, d.ID).Error)
	secrets, err := f.svc.EnvSecrets(t.Context(), &row)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"A": "1", "C": "3"}, secrets)

	// Removing the last keys clears the sealed blob.
	o5, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, nil, []string{"A", "C"})
	require.NoError(t, err)
	require.Empty(t, o5.Keys)
	require.Equal(t, 4, o5.Revision)
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, 4, got.EnvRevision)
	require.Empty(t, got.EnvKeys)
}

func TestPutEnv_EmptyAndConflictingChangesRejected(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	_, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, nil, nil)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_empty_change")
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{}, []string{})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_empty_change")
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"A": "1"}, []string{"A"})
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_conflict")
}

func TestPutEnv_TotalKeyLimitAppliesToMergedMap(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	first := map[string]string{}
	for i := 0; i < 200; i++ {
		first["K"+strconv.Itoa(i)] = "v"
	}
	_, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, first, nil)
	require.NoError(t, err)
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"EXTRA": "v"}, nil)
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.env_too_many")
	// Overwriting an existing key and swapping one out stays within the limit.
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"EXTRA": "v"}, []string{"K0"})
	require.NoError(t, err)
}

func TestPutEnv_AuditCarriesKeyNamesOnly(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	_, err := f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"A_KEY": "s3cret-a"}, []string{"OLD_KEY"})
	require.NoError(t, err)
	var ev models.AuditLog
	require.NoError(t, f.db.Where("action = ? AND target_id = ?", "docker.compose_app.env", strconv.FormatUint(d.ID, 10)).First(&ev).Error)
	require.NotContains(t, string(ev.Payload), "s3cret")
	require.Contains(t, string(ev.Payload), "set_keys")
	require.Contains(t, string(ev.Payload), "unset_keys")
	require.Contains(t, string(ev.Payload), "OLD_KEY")
}

func TestHostDelete_RefusedWhileLiveApps(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	requireBiz(t, f.hosts.Delete(t.Context(), 0, "", "", f.hostID), apperr.CodeDockerComposeInUse, "docker.host.in_use")
	requireBiz(t, f.repos.Delete(t.Context(), 0, "", "", f.repoID), apperr.CodeGitRepoInUse, "credentials.git_repo.in_use")

	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		return f.svc.Repo().SoftDeleteTx(t.Context(), tx, d.ID)
	}))
	require.NoError(t, f.hosts.Delete(t.Context(), 0, "", "", f.hostID))
	require.NoError(t, f.repos.Delete(t.Context(), 0, "", "", f.repoID))
}

func TestFiles_Refs(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")

	out, err := f.svc.Files(t.Context(), 0, d.ID, "head")
	require.NoError(t, err)
	require.Equal(t, headSHA, out.SHA)
	require.Len(t, out.Files, 1)
	require.Equal(t, "app/compose.yaml", out.Files[0].Path)

	_, err = f.svc.Files(t.Context(), 0, d.ID, "deployed")
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.not_deployed")
	_, err = f.svc.Files(t.Context(), 0, d.ID, "not-a-ref")
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.invalid_ref")

	deployed := "2222222222222222222222222222222222222222"
	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		return f.svc.Repo().MarkDeployed(t.Context(), tx, d.ID, deployed, 0)
	}))
	out, err = f.svc.Files(t.Context(), 0, d.ID, "deployed")
	require.NoError(t, err)
	require.Equal(t, deployed, out.SHA)
	out, err = f.svc.Files(t.Context(), 0, d.ID, "3333333333333333333333333333333333333333")
	require.NoError(t, err)
	require.Equal(t, "3333333333333333333333333333333333333333", out.SHA)
}

func TestStatus_LiveStates(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")

	st, err := f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusNotDeployed, st.Status)

	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		return f.svc.Repo().MarkDeployed(t.Context(), tx, d.ID, headSHA, 0)
	}))
	svcs, _ := json.Marshal(map[string]string{"web": "nginx:1"})
	require.NoError(t, f.db.Create(&models.DockerComposeDeployment{
		AppID: d.ID, Action: "up", Status: "succeeded", CommitSHA: headSHA, Services: svcs,
	}).Error)
	f.fk.containers = []composeapp.ContainerInfo{{Service: "web", Image: "nginx:1", State: "running"}}

	st, err = f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusSynced, st.Status, "%v", st.Reasons)
	require.Equal(t, 1, st.Services[0].Running)
	require.NotNil(t, st.LastDeployment)
	require.Equal(t, "up", st.LastDeployment.Action)

	f.fk.branches["main"] = "9999999999999999999999999999999999999999"
	_, err = f.svc.PutEnv(t.Context(), 0, "", "", d.ID, map[string]string{"A": "1"}, nil)
	require.NoError(t, err)
	f.fk.containers[0].Image = "nginx:2"
	st, err = f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusOutOfSync, st.Status)
	require.Equal(t, []string{"new_commit", "env_changed", "runtime_drift"}, st.Reasons)

	f.fk.contErr = errors.New("boom")
	st, err = f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusUnknown, st.Status)
	require.Equal(t, []string{"host_unreachable"}, st.Reasons)

	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		return f.svc.Repo().MarkRuntime(t.Context(), tx, d.ID, "stopped", "")
	}))
	st, err = f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusStopped, st.Status)
}

func TestCreate_PinFailureSurfaces(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The fake cancels the context after the remote answers, so the
	// trust-on-first-use pin write fails.
	f.fk.fingerprint = "SHA256:abc"
	f.fk.cancel = cancel
	_, err := f.svc.Create(ctx, 0, "", "", f.req("app1", "web"))
	require.Error(t, err)
	var n int64
	require.NoError(t, f.db.Model(&models.DockerComposeApp{}).Count(&n).Error)
	require.EqualValues(t, 0, n)
}

func TestStatus_CorruptRecordedServicesIsUnknown(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		return f.svc.Repo().MarkDeployed(t.Context(), tx, d.ID, headSHA, 0)
	}))
	require.NoError(t, f.db.Create(&models.DockerComposeDeployment{
		AppID: d.ID, Action: "up", Status: "succeeded", CommitSHA: headSHA, Services: []byte(`["web"]`),
	}).Error)
	st, err := f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusUnknown, st.Status)
	require.Equal(t, []string{composeapp.ReasonRuntimeUnknown}, st.Reasons)
}

func TestUpdate_HostChangeRefusedWhileDeploymentActive(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	h2 := &models.DockerHost{Name: "h2", Host: "10.0.0.6", Port: 22, SocketPath: "/var/run/docker.sock", AuthType: "password", Username: "root", PasswordEnc: []byte("x")}
	require.NoError(t, f.db.Create(h2).Error)
	dep := &models.DockerComposeDeployment{AppID: d.ID, Action: "up", Status: "pending"}
	require.NoError(t, f.db.Create(dep).Error)

	_, err := f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{HostID: &h2.ID})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose_app.deployment_active")
	pn := "other"
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{ProjectName: &pn})
	requireBiz(t, err, apperr.CodeDockerDeploymentBusy, "docker.compose_app.deployment_active")

	// Other fields stay editable during a deployment.
	desc := "busy"
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{Description: &desc})
	require.NoError(t, err)

	require.NoError(t, f.db.Model(dep).Update("status", "failed").Error)
	got, err := f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{HostID: &h2.ID})
	require.NoError(t, err)
	require.Equal(t, h2.ID, got.HostID)
}

func (f *fixture) repoFingerprint(t *testing.T, id uint64) string {
	t.Helper()
	var r models.CredentialGitRepo
	require.NoError(t, f.db.First(&r, id).Error)
	if r.HostKeyFingerprint == nil {
		return ""
	}
	return *r.HostKeyFingerprint
}

func (f *fixture) markDeployed(t *testing.T, id uint64, sha string, src composeapp.Source) {
	t.Helper()
	require.NoError(t, f.svc.Repo().Transaction(t.Context(), func(tx *gorm.DB) error {
		ok, err := f.svc.Repo().MarkDeployedAt(t.Context(), tx, id, f.hostID, "web", sha, 0, src)
		require.True(t, ok)
		return err
	}))
}

func TestFiles_PinsObservedHostKeyAndRejectsMismatch(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	// The repository was re-trusted: no pin.
	require.NoError(t, f.db.Model(&models.CredentialGitRepo{}).Where("id = ?", f.repoID).Update("host_key_fingerprint", nil).Error)

	f.fk.fingerprint = "SHA256:new-server-key"
	_, err := f.svc.Files(t.Context(), 0, d.ID, "head")
	require.NoError(t, err)
	require.Equal(t, "SHA256:new-server-key", f.repoFingerprint(t, f.repoID), "Files pins an unset fingerprint")

	f.fk.fingerprint = "SHA256:impostor"
	_, err = f.svc.Files(t.Context(), 0, d.ID, "head")
	requireBiz(t, err, apperr.CodeDockerHostKeyMismatch, "credentials.git_repo.host_key_mismatch")
	require.Equal(t, "SHA256:new-server-key", f.repoFingerprint(t, f.repoID))
}

func TestStatus_PinsObservedHostKeyAndMismatchIsUnknown(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	f.markDeployed(t, d.ID, headSHA, composeapp.Source{RepoID: f.repoID, Branch: "main", Path: "app"})
	require.NoError(t, f.db.Model(&models.CredentialGitRepo{}).Where("id = ?", f.repoID).Update("host_key_fingerprint", nil).Error)

	f.fk.fingerprint = "SHA256:status-key"
	st, err := f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.NotContains(t, st.Reasons, composeapp.ReasonGitUnreachable)
	require.Equal(t, "SHA256:status-key", f.repoFingerprint(t, f.repoID), "Status pins an unset fingerprint")

	f.fk.fingerprint = "SHA256:impostor"
	st, err = f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusUnknown, st.Status)
	require.Contains(t, st.Reasons, composeapp.ReasonGitUnreachable)
	require.Equal(t, "SHA256:status-key", f.repoFingerprint(t, f.repoID))
}

func TestFiles_DeployedReadsDeployedSource(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	deployed := "2222222222222222222222222222222222222222"
	f.markDeployed(t, d.ID, deployed, composeapp.Source{RepoID: f.repoID, Branch: "main", Path: "app"})

	// The binding moves to another repository, branch and directory.
	r2 := &models.CredentialGitRepo{Name: "r2", URL: "https://example.com/o/other.git", AuthType: "none"}
	require.NoError(t, f.db.Create(r2).Error)
	b, p := "dev", "other"
	_, err := f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{RepoID: &r2.ID, Branch: &b, Path: &p})
	require.NoError(t, err)

	f.fk.sources = nil
	out, err := f.svc.Files(t.Context(), 0, d.ID, "deployed")
	require.NoError(t, err)
	require.Equal(t, deployed, out.SHA)
	require.Equal(t, "app", out.Path)
	require.Equal(t, "app/compose.yaml", out.Files[0].Path)
	require.Equal(t, []string{"https://example.com/o/r.git main"}, f.fk.sources)

	out, err = f.svc.Files(t.Context(), 0, d.ID, "head")
	require.NoError(t, err)
	require.Equal(t, "other", out.Path)
	require.Equal(t, "https://example.com/o/other.git dev", f.fk.sources[1])
}

func TestStatus_SourceChangedIsOutOfSync(t *testing.T) {
	f := newFixture(t)
	d := f.create(t, "app1", "web")
	f.markDeployed(t, d.ID, headSHA, composeapp.Source{RepoID: f.repoID, Branch: "main", Path: "app"})
	svcs, _ := json.Marshal(map[string]string{"web": "nginx:1"})
	require.NoError(t, f.db.Create(&models.DockerComposeDeployment{
		AppID: d.ID, Action: "up", Status: "succeeded", CommitSHA: headSHA, Services: svcs,
	}).Error)
	f.fk.containers = []composeapp.ContainerInfo{{Service: "web", Image: "nginx:1", State: "running"}}

	st, err := f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusSynced, st.Status, "%v", st.Reasons)

	p := "other"
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, composeapp.UpdateRequest{Path: &p})
	require.NoError(t, err)
	st, err = f.svc.Status(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, composeapp.StatusOutOfSync, st.Status)
	require.Equal(t, []string{composeapp.ReasonSourceChanged}, st.Reasons)
}

func TestCountLiveByRepoID_IgnoresDeleted(t *testing.T) {
	f := newFixture(t)
	live := f.create(t, "live", "live")
	gone := f.create(t, "gone", "gone")
	require.NoError(t, f.db.Delete(&models.DockerComposeApp{}, gone.ID).Error)
	repo := f.svc.Repo()

	n, err := repo.CountLiveByRepoID(t.Context(), f.db, f.repoID)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	_ = live
}

func TestDetachDeleted_ListStillWorks(t *testing.T) {
	f := newFixture(t)
	f.create(t, "live", "live")
	gone := f.create(t, "gone", "gone")
	require.NoError(t, f.db.Delete(&models.DockerComposeApp{}, gone.ID).Error)
	repo := f.svc.Repo()

	require.NoError(t, repo.DetachDeletedByRepoID(t.Context(), f.db, f.repoID))
	var nulls int64
	require.NoError(t, f.db.Unscoped().Model(&models.DockerComposeApp{}).Where("id = ? AND repo_id IS NULL", gone.ID).Count(&nulls).Error)
	require.EqualValues(t, 1, nulls, "soft-deleted application detached")
	res, err := f.svc.List(t.Context(), composeapp.ListQuery{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	require.Equal(t, f.repoID, res.Items[0].RepoID)
}

func TestRepoDirs_ListsComposeDirectories(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.RepoDirs(t.Context(), 0, f.repoID, "main")
	require.NoError(t, err)
	require.Equal(t, &composeapp.RepoDirsResult{Branch: "main", Dirs: []string{"app", "other"}}, res)

	_, err = f.svc.RepoDirs(t.Context(), 0, f.repoID, " ")
	requireBiz(t, err, apperr.CodeValidation, "docker.compose_app.branch_required")
	_, err = f.svc.RepoDirs(t.Context(), 0, f.repoID+100, "main")
	requireBiz(t, err, apperr.CodeNotFound, "credentials.git_repo.not_found")
}
