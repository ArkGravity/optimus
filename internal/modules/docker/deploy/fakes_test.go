package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
	"github.com/ArkGravity/optimus/internal/modules/docker/gitsrc"
)

const (
	testSHA     = "1111111111111111111111111111111111111111"
	envSecret   = "hunter2-env-secret"
	tokenSecret = "ghp-token-secret-value"
	sshPassword = "ssh-pass-word-secret"
	project     = "demo"
	composeRoot = "/opt/optimus/compose"
	managedDir  = composeRoot + "/demo"
)

// --- store -----------------------------------------------------------------

type memStore struct {
	mu     sync.Mutex
	apps   map[uint64]*models.DockerComposeApp
	deps   []*models.DockerComposeDeployment
	events []audit.Event
	nextID uint64
	// beforeDelete runs under the store lock before DeleteApp checks the row.
	beforeDelete func()
}

func newMemStore(app *models.DockerComposeApp) *memStore {
	return &memStore{apps: map[uint64]*models.DockerComposeApp{app.ID: app}, nextID: 100}
}

func (m *memStore) App(_ context.Context, id uint64) (*models.DockerComposeApp, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.DeletedAt.Valid {
		return nil, appNotFound()
	}
	cp := *a
	return &cp, nil
}

func (m *memStore) LastSuccessfulUp(_ context.Context, appID uint64) (*models.DockerComposeDeployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.deps) - 1; i >= 0; i-- {
		d := m.deps[i]
		if d.AppID == appID && d.Action == ActionUp && d.Status == StatusSucceeded {
			cp := *d
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memStore) LastDelivered(_ context.Context, appID uint64) (*models.DockerComposeDeployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.deps) - 1; i >= 0; i-- {
		d := m.deps[i]
		if d.AppID == appID && d.Action == ActionUp && len(d.Manifest) > 0 && string(d.Manifest) != "[]" {
			cp := *d
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memStore) targetLocked(appID, hostID uint64, project string) *models.DockerComposeApp {
	a := m.apps[appID]
	if a == nil || a.DeletedAt.Valid || a.HostID != hostID || a.ProjectName != project {
		return nil
	}
	return a
}

func (m *memStore) MarkDelivered(_ context.Context, dl Delivered) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.targetLocked(dl.AppID, dl.HostID, dl.Project)
	if a == nil {
		return targetChanged()
	}
	a.EverDeployed = true
	for _, d := range m.deps {
		if d.ID == dl.ID && d.Status == StatusRunning {
			d.Services, d.Volumes, d.Manifest = dl.Services, dl.Volumes, dl.Manifest
		}
	}
	return nil
}

func (m *memStore) activeLocked(appID uint64) bool {
	for _, d := range m.deps {
		if d.AppID == appID && (d.Status == StatusPending || d.Status == StatusRunning) {
			return true
		}
	}
	return false
}

func (m *memStore) Insert(_ context.Context, d *models.DockerComposeDeployment, ev audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.apps[d.AppID]; !ok || a.DeletedAt.Valid {
		return appNotFound()
	}
	if m.activeLocked(d.AppID) {
		return busy()
	}
	m.nextID++
	d.ID = m.nextID
	d.CreatedAt = time.Now()
	cp := *d
	m.deps = append(m.deps, &cp)
	withDeploymentID(&ev, d.ID)
	m.events = append(m.events, ev)
	return nil
}

func (m *memStore) Claim(_ context.Context, id uint64) (*models.DockerComposeDeployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deps {
		if d.ID == id && d.Status == StatusPending {
			now := time.Now()
			d.Status, d.StartedAt = StatusRunning, &now
			cp := *d
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memStore) Finish(_ context.Context, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var d *models.DockerComposeDeployment
	for _, x := range m.deps {
		if x.ID == f.ID && x.Status == StatusRunning {
			d = x
		}
	}
	if d == nil {
		return nil
	}
	a := m.apps[d.AppID]
	if f.Deployed != nil && m.targetLocked(d.AppID, f.Deployed.HostID, f.Deployed.Project) == nil {
		return targetChanged()
	}
	now := time.Now()
	d.Status, d.Output, d.Error, d.FinishedAt = f.Status, f.Output, f.Error, &now
	if f.CommitSHA != "" {
		d.CommitSHA = f.CommitSHA
	}
	if f.Services != nil {
		d.Services = f.Services
	}
	if f.Volumes != nil {
		d.Volumes = f.Volumes
	}
	if f.Manifest != nil {
		d.Manifest = f.Manifest
	}
	if f.Deployed != nil {
		rev := f.Deployed.EnvRevision
		a.LastDeployedSHA, a.LastDeployedEnvRevision = f.Deployed.SHA, &rev
		a.RuntimeState, a.EverDeployed, a.LastDeployStatus = "deployed", true, StatusSucceeded
		setSource(a, f.Deployed.Source)
	} else {
		if f.RuntimeState != "" {
			a.RuntimeState = f.RuntimeState
		}
		if f.LastStatus != "" {
			a.LastDeployStatus = f.LastStatus
		}
	}
	if f.Delete != nil {
		a.DeletedAt.Valid = true
		m.events = append(m.events, *f.Delete)
	}
	return nil
}

func (m *memStore) FailInterrupted(context.Context) (int64, error) { return 0, nil }

func (m *memStore) List(_ context.Context, appID uint64, _, _ int) ([]models.DockerComposeDeployment, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []models.DockerComposeDeployment
	for i := len(m.deps) - 1; i >= 0; i-- {
		if m.deps[i].AppID == appID {
			out = append(out, *m.deps[i])
		}
	}
	return out, int64(len(out)), nil
}

func (m *memStore) Get(_ context.Context, appID, id uint64) (*models.DockerComposeDeployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deps {
		if d.ID == id && d.AppID == appID {
			cp := *d
			return &cp, nil
		}
	}
	return nil, deploymentNotFound()
}

func setSource(a *models.DockerComposeApp, src Source) {
	repoID, branch, path := src.RepoID, src.Branch, src.Path
	a.DeployedRepoID, a.DeployedBranch, a.DeployedPath = &repoID, &branch, &path
}

func (m *memStore) DeleteApp(_ context.Context, appID uint64, ev audit.Event, neverDeployed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.beforeDelete != nil {
		m.beforeDelete()
	}
	a, ok := m.apps[appID]
	if !ok || a.DeletedAt.Valid {
		return appNotFound()
	}
	if m.activeLocked(appID) || (neverDeployed && a.EverDeployed) {
		return busy()
	}
	a.DeletedAt.Valid = true
	m.events = append(m.events, ev)
	return nil
}

func (m *memStore) addUp(appID uint64, manifest []string, volumes []string) {
	mb, _ := json.Marshal(manifest)
	vb, _ := json.Marshal(volumes)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	m.deps = append(m.deps, &models.DockerComposeDeployment{
		ID: m.nextID, AppID: appID, Action: ActionUp, Status: StatusSucceeded, CommitSHA: testSHA,
		Services: datatypes.JSON(`{"web":"nginx:1"}`), Volumes: vb, Manifest: mb,
	})
	m.apps[appID].EverDeployed = true
}

func (m *memStore) dep(t *testing.T, id uint64) models.DockerComposeDeployment {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deps {
		if d.ID == id {
			return *d
		}
	}
	t.Fatalf("deployment %d not found", id)
	return models.DockerComposeDeployment{}
}

func (m *memStore) app(id uint64) models.DockerComposeApp {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.apps[id]
}

func (m *memStore) actions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.events))
	for _, e := range m.events {
		out = append(out, e.Action)
	}
	return out
}

// --- remote ----------------------------------------------------------------

type call struct {
	step  string
	cmd   string
	stdin []byte
}

type fakeRemote struct {
	mu       sync.Mutex
	calls    []call
	closed   int
	dialErr  error
	results  map[string]*dockerssh.RunResult
	block    map[string]bool // block until ctx ends, then time out
	onStep   map[string]func()
	purposes []string
	// root is the host's compose root; empty means unset.
	root string
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{results: map[string]*dockerssh.RunResult{}, block: map[string]bool{}, onStep: map[string]func(){}, root: composeRoot}
}

func stepOf(cmd string) string {
	switch {
	case strings.Contains(cmd, "compose version"):
		return "version"
	case strings.Contains(cmd, "tar -x"):
		return "extract"
	case strings.Contains(cmd, "config --format json"):
		return "config"
	case strings.Contains(cmd, "cp -Rp"):
		return "replace"
	case strings.HasSuffix(cmd, " pull"):
		return "pull"
	case strings.Contains(cmd, " up -d"):
		return "up"
	case strings.Contains(cmd, " down"):
		return "down"
	case strings.HasPrefix(cmd, "rm -rf"):
		return "cleanup"
	case strings.HasPrefix(cmd, "rm -f"):
		return "remove"
	}
	return "unknown"
}

func (f *fakeRemote) connect(_ context.Context, _, hostID uint64, purpose string) (*models.DockerHost, Conn, error) {
	f.mu.Lock()
	f.purposes = append(f.purposes, purpose)
	f.mu.Unlock()
	h := &models.DockerHost{ID: hostID, AuthType: dockerssh.AuthPassword, PasswordEnc: []byte(sshPassword), SocketPath: "/var/run/docker.sock"}
	if f.root != "" {
		root := f.root
		h.ComposeRoot = &root
	}
	if f.dialErr != nil {
		return h, nil, f.dialErr
	}
	return h, &fakeConn{f: f}, nil
}

type fakeConn struct{ f *fakeRemote }

func (c *fakeConn) Run(ctx context.Context, cmd compose.Command, stdin io.Reader, limit int) (*dockerssh.RunResult, error) {
	s := cmd.String()
	step := stepOf(s)
	var in []byte
	if stdin != nil {
		in, _ = io.ReadAll(stdin)
	}
	c.f.mu.Lock()
	c.f.calls = append(c.f.calls, call{step: step, cmd: s, stdin: in})
	res, blocks, hook := c.f.results[step], c.f.block[step], c.f.onStep[step]
	c.f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if limit != 2*compose.MaxOutputBytes {
		return nil, errors.New("unexpected output limit")
	}
	if blocks {
		<-ctx.Done()
		return nil, &dockerssh.Error{Kind: dockerssh.KindTimeout}
	}
	if res == nil {
		res = &dockerssh.RunResult{}
	}
	cp := *res
	cp.Stdout = append([]byte(nil), res.Stdout...)
	return &cp, nil
}

func (c *fakeConn) Close() error {
	c.f.mu.Lock()
	c.f.closed++
	c.f.mu.Unlock()
	return nil
}

func (f *fakeRemote) steps() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.step)
	}
	return out
}

func (f *fakeRemote) cmd(t *testing.T, step string) call {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c.step == step {
			return c
		}
	}
	t.Fatalf("no %s command issued", step)
	return call{}
}

// --- git / env / cipher ------------------------------------------------------

// fakeGit mimics TOFU host-key pinning: serverFP is the key the Git server
// presents; a checkout fails with the mismatch error when a pinned key differs.
type fakeGit struct {
	mu       sync.Mutex
	files    map[string]string
	serverFP string
	pinned   string
	pins     int
}

func (g *fakeGit) Load(_ context.Context, id uint64) (*models.CredentialGitRepo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := &models.CredentialGitRepo{ID: id, URL: "https://example.com/o/r.git", AuthType: gitsrc.AuthToken}
	if g.pinned != "" {
		fp := g.pinned
		r.HostKeyFingerprint = &fp
	}
	return r, nil
}

func (g *fakeGit) Auth(_ context.Context, _ uint64, r *models.CredentialGitRepo, _ string) (gitsrc.Auth, error) {
	return gitsrc.Auth{Kind: gitsrc.AuthToken, Token: []byte(tokenSecret), PinnedHostKey: r.HostKeyFingerprint}, nil
}

func (g *fakeGit) PinObserved(_ context.Context, r *models.CredentialGitRepo, fp string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if fp == "" || (r.HostKeyFingerprint != nil && *r.HostKeyFingerprint != "") || g.pinned != "" {
		return nil
	}
	g.pinned = fp
	g.pins++
	return nil
}

func (g *fakeGit) checkout(_ context.Context, _, _, sha string, a gitsrc.Auth) (*gitsrc.Tree, error) {
	g.mu.Lock()
	serverFP := g.serverFP
	g.mu.Unlock()
	if a.PinnedHostKey != nil && *a.PinnedHostKey != "" && *a.PinnedHostKey != serverFP {
		return nil, apperr.New(apperr.CodeDockerHostKeyMismatch, "docker.git.host_key_mismatch", "git host key does not match the pinned fingerprint")
	}
	fs := memfs.New()
	for p, c := range g.files {
		w, err := fs.Create(p)
		if err != nil {
			return nil, err
		}
		_, _ = w.Write([]byte(c))
		_ = w.Close()
	}
	if sha == "" {
		sha = testSHA
	}
	return &gitsrc.Tree{FS: fs, SHA: sha, HostKeyFingerprint: serverFP}, nil
}

type fakeEnv struct{ vars map[string]string }

func (e *fakeEnv) EnvSecrets(context.Context, *models.DockerComposeApp) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range e.vars {
		out[k] = v
	}
	return out, nil
}

type plainCipher struct{}

func (plainCipher) Seal(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
func (plainCipher) Open(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

// --- fixture -----------------------------------------------------------------

const okConfig = `{"name":"demo","services":{"web":{"image":"nginx:1","volumes":[{"type":"volume","source":"data"}]}},` +
	`"volumes":{"data":{"name":"demo_data"},"ext":{"name":"ext","external":true}}}`

type fixture struct {
	r     *Runner
	store *memStore
	rem   *fakeRemote
	git   *fakeGit
	app   *models.DockerComposeApp
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	app := &models.DockerComposeApp{
		ID: 7, Name: "app", RepoID: 3, Branch: "main", Path: "app", HostID: 5,
		ProjectName: project, EnvRevision: 4, RuntimeState: "not_deployed",
	}
	st := newMemStore(app)
	rem := newFakeRemote()
	rem.results["version"] = &dockerssh.RunResult{Stdout: []byte("2.29.0\n")}
	rem.results["config"] = &dockerssh.RunResult{Stdout: []byte(okConfig)}
	g := &fakeGit{files: map[string]string{
		"app/compose.yaml": "services:\n  web:\n    image: nginx:${TAG}\n",
		"app/conf/a.conf":  "x\n",
	}}
	r := newRunner(deps{
		store:    st,
		connect:  rem.connect,
		git:      g,
		checkout: g.checkout,
		env:      &fakeEnv{vars: map[string]string{"TAG": "1", "DB_PASSWORD": envSecret}},
		cipher:   plainCipher{},
	})
	return &fixture{r: r, store: st, rem: rem, git: g, app: app}
}

func (f *fixture) enqueue(t *testing.T, req CreateRequest) *Summary {
	t.Helper()
	s, err := f.r.Enqueue(t.Context(), 1, "127.0.0.1", "test", f.app.ID, req)
	require.NoError(t, err)
	f.r.Wait()
	return s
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

func tarNames(t *testing.T, b []byte) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		require.NoError(t, err)
		out[h.Name] = h.Mode
	}
}

func jsonStrings(t *testing.T, b []byte) []string {
	t.Helper()
	var out []string
	require.NoError(t, json.Unmarshal(b, &out))
	sort.Strings(out)
	return out
}
