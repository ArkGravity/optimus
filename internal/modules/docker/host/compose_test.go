//go:build dbtest

package host_test

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
)

// fakeShell stands in for the raw SSH connection used by the compose checks.
// Steps: "home" (HomeDir), "prepare" (PrepareRoot), "version" (Version).
type fakeShell struct {
	mu      sync.Mutex
	cmds    []string
	dialed  []models.DockerHost
	dialErr error
	results map[string]*dockerssh.RunResult
}

func newFakeShell() *fakeShell {
	return &fakeShell{results: map[string]*dockerssh.RunResult{
		"home":    {Stdout: []byte("/home/root\n")},
		"prepare": {},
		"version": {Stdout: []byte("2.29.0\n")},
	}}
}

func (s *fakeShell) sshDial(_ context.Context, h *models.DockerHost, _ dockerssh.Material) (*ssh.Client, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dialed = append(s.dialed, *h)
	if s.dialErr != nil {
		return nil, "", s.dialErr
	}
	return nil, "SHA256:first", nil
}

func (s *fakeShell) run(_ context.Context, _ *ssh.Client, cmd compose.Command, _ io.Reader, _ int) (*dockerssh.RunResult, error) {
	str := cmd.String()
	step := "unknown"
	switch {
	case strings.Contains(str, "$HOME"):
		step = "home"
	case strings.Contains(str, "test -w"):
		step = "prepare"
	case strings.Contains(str, "compose version"):
		step = "version"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cmds = append(s.cmds, str)
	if r := s.results[step]; r != nil {
		cp := *r
		return &cp, nil
	}
	return &dockerssh.RunResult{}, nil
}

func (s *fakeShell) commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

func probeReq() host.ProbeRequest {
	return host.ProbeRequest{Host: "10.0.0.9", AuthType: "password", Username: "deploy", Password: hostPassword}
}

func TestProbe_ComposeCheckDerivesRootFromHome(t *testing.T) {
	f := newFixture(t)
	f.shell.results["home"] = &dockerssh.RunResult{Stdout: []byte("/home/deploy\n")}
	res, err := f.svc.Probe(t.Context(), 0, probeReq())
	require.NoError(t, err)
	require.True(t, res.OK)
	require.NotNil(t, res.Compose)
	require.True(t, res.Compose.OK, res.Compose.Message)
	require.Equal(t, "/home/deploy/optimus-compose", res.Compose.Root)
	require.Equal(t, "2.29.0", res.Compose.Version)
	require.Equal(t, []string{
		`printf '%s\n' "$HOME"`,
		`mkdir -p -- '/home/deploy/optimus-compose' && test -w '/home/deploy/optimus-compose'`,
		`DOCKER_HOST='unix:///var/run/docker.sock' docker compose version --short`,
	}, f.shell.commands())
	// The second connection must present the key the Engine probe observed.
	require.Len(t, f.shell.dialed, 1)
	require.NotNil(t, f.shell.dialed[0].HostKeyFingerprint)
	require.Equal(t, "SHA256:first", *f.shell.dialed[0].HostKeyFingerprint)
}

func TestProbe_ComposeCheckUsesSubmittedRoot(t *testing.T) {
	f := newFixture(t)
	req := probeReq()
	req.ComposeRoot = " /srv/compose "
	res, err := f.svc.Probe(t.Context(), 0, req)
	require.NoError(t, err)
	require.True(t, res.Compose.OK)
	require.Equal(t, "/srv/compose", res.Compose.Root)
	for _, c := range f.shell.commands() {
		require.NotContains(t, c, "$HOME", "a submitted root needs no home lookup")
	}

	req.ComposeRoot = "/srv/a b"
	_, err = f.svc.Probe(t.Context(), 0, req)
	requireBiz(t, err, apperr.CodeValidation, "docker.host.compose_root_invalid")
}

func TestProbe_ComposeFailuresAreReportedNotRaised(t *testing.T) {
	cases := map[string]struct {
		set     func(*fakeShell)
		key     string
		message string
		root    string
	}{
		"not writable": {
			set: func(s *fakeShell) {
				s.results["prepare"] = &dockerssh.RunResult{ExitCode: 1, Stderr: []byte("Permission denied")}
			},
			key:     "docker.host.compose.root_not_writable",
			message: "compose directory /home/root/optimus-compose cannot be created or written by SSH user deploy",
			root:    "/home/root/optimus-compose",
		},
		"no plugin": {
			set:     func(s *fakeShell) { s.results["version"] = &dockerssh.RunResult{ExitCode: 125} },
			key:     "docker.host.compose.unavailable",
			message: "docker compose is not available to the SSH user",
			root:    "/home/root/optimus-compose",
		},
		"odd home": {
			set:     func(s *fakeShell) { s.results["home"] = &dockerssh.RunResult{Stdout: []byte("/home/a b\n")} },
			key:     "docker.host.compose.home_unknown",
			message: "could not determine the SSH user's home directory; set the compose directory manually",
		},
		"second dial fails": {
			set:     func(s *fakeShell) { s.dialErr = &dockerssh.Error{Kind: dockerssh.KindAuth} },
			key:     "docker.host.compose.exec_failed",
			message: dockerssh.SafeMessage(dockerssh.KindAuth),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tc.set(f.shell)
			res, err := f.svc.Probe(t.Context(), 0, probeReq())
			require.NoError(t, err)
			require.True(t, res.OK, "the Engine check still passes")
			require.False(t, res.Compose.OK)
			require.Equal(t, tc.key, res.Compose.MessageKey)
			require.Equal(t, tc.message, res.Compose.Message)
			require.Equal(t, tc.root, res.Compose.Root)
		})
	}
}

func TestTest_PinsDerivedComposeRootOnce(t *testing.T) {
	f := newFixture(t)
	d := f.createPasswordHost(t, "root-pin")
	require.Empty(t, d.ComposeRoot)

	res, err := f.svc.Test(t.Context(), 0, "", "", d.ID)
	require.NoError(t, err)
	require.True(t, res.Compose.OK)
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, "/home/root/optimus-compose", got.ComposeRoot)
	var payload string
	require.NoError(t, f.db.Model(&models.AuditLog{}).Where("action = ?", "docker.host.test").
		Order("id DESC").Limit(1).Pluck("payload", &payload).Error)
	require.Contains(t, payload, `"compose_root_set": "/home/root/optimus-compose"`)

	// A stored root is checked as is and never re-derived.
	f.shell.results["home"] = &dockerssh.RunResult{Stdout: []byte("/home/other\n")}
	n := len(f.shell.commands())
	res, err = f.svc.Test(t.Context(), 0, "", "", d.ID)
	require.NoError(t, err)
	require.Equal(t, "/home/root/optimus-compose", res.Compose.Root)
	for _, c := range f.shell.commands()[n:] {
		require.NotContains(t, c, "$HOME")
	}
}

func TestTest_FailedComposeCheckPinsNothing(t *testing.T) {
	f := newFixture(t)
	d := f.createPasswordHost(t, "root-nopin")
	f.shell.results["prepare"] = &dockerssh.RunResult{ExitCode: 1}
	res, err := f.svc.Test(t.Context(), 0, "", "", d.ID)
	require.NoError(t, err)
	require.True(t, res.OK)
	require.False(t, res.Compose.OK)
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Empty(t, got.ComposeRoot)

	// An Engine failure skips the compose checks entirely.
	f.dialer.err = &dockerssh.Error{Kind: dockerssh.KindUnreachable}
	res, err = f.svc.Test(t.Context(), 0, "", "", d.ID)
	require.NoError(t, err)
	require.False(t, res.OK)
	require.Nil(t, res.Compose)
}

func TestCreateAndUpdate_ComposeRoot(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", host.CreateRequest{
		Name: "with-root", Host: "10.0.0.5", AuthType: "password", Username: "root", Password: hostPassword,
		ComposeRoot: "/srv/compose",
	})
	require.NoError(t, err)
	require.Equal(t, "/srv/compose", d.ComposeRoot)

	_, err = f.svc.Create(t.Context(), 0, "", "", host.CreateRequest{
		Name: "bad-root", Host: "10.0.0.5", AuthType: "password", Username: "root", Password: hostPassword,
		ComposeRoot: "/srv/../etc",
	})
	requireBiz(t, err, apperr.CodeValidation, "docker.host.compose_root_invalid")

	// Free to change while nothing was deployed; empty clears it.
	d, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("/home/root/apps")})
	require.NoError(t, err)
	require.Equal(t, "/home/root/apps", d.ComposeRoot)
	d, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("")})
	require.NoError(t, err)
	require.Empty(t, d.ComposeRoot)
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("relative")})
	requireBiz(t, err, apperr.CodeValidation, "docker.host.compose_root_invalid")
}

func TestUpdate_ComposeRootLockedOnceAppsMayHaveFiles(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", host.CreateRequest{
		Name: "locked", Host: "10.0.0.5", AuthType: "password", Username: "root", Password: hostPassword,
		ComposeRoot: "/srv/compose",
	})
	require.NoError(t, err)
	repo := &models.CredentialGitRepo{Name: "r", URL: "https://example.com/o/r.git", AuthType: "none"}
	require.NoError(t, f.db.Create(repo).Error)
	app := &models.DockerComposeApp{Name: "a", RepoID: repo.ID, Branch: "main", Path: "app", HostID: d.ID, ProjectName: "web"}
	require.NoError(t, f.db.Create(app).Error)

	// A never-deployed app does not lock the root.
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("/srv/one")})
	require.NoError(t, err)

	// A pending deployment may be delivering right now.
	dep := &models.DockerComposeDeployment{AppID: app.ID, Action: "up", Status: "pending"}
	require.NoError(t, f.db.Create(dep).Error)
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("/srv/two")})
	requireBiz(t, err, apperr.CodeDockerComposeInUse, "docker.host.compose_root_locked")

	// A delivered app keeps it locked after the deployment ends.
	require.NoError(t, f.db.Model(dep).Update("status", "failed").Error)
	require.NoError(t, f.db.Model(app).Update("ever_deployed", true).Error)
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("/srv/two")})
	requireBiz(t, err, apperr.CodeDockerComposeInUse, "docker.host.compose_root_locked")
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, "/srv/one", got.ComposeRoot)

	// Other fields stay editable.
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{Description: sptr("still editable")})
	require.NoError(t, err)

	// Once the app is deleted the root is free again.
	require.NoError(t, f.db.Model(app).Update("deleted_at", "now()").Error)
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, host.UpdateRequest{ComposeRoot: sptr("/srv/two")})
	require.NoError(t, err)
}
