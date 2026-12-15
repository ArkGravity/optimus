package host

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ArkGravity/optimus/internal/models"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

// ComposeCheckTimeout bounds the compose readiness checks of one probe or
// test, after the SSH connection is open.
const ComposeCheckTimeout = 20 * time.Second

// checkOutputLimit caps the output read from each check command.
const checkOutputLimit = 4 << 10

var composeVersionRe = regexp.MustCompile(`^[0-9A-Za-z.+_-]{1,64}$`)

// RunFunc runs one allow-listed command over an open SSH connection;
// production uses dockerssh.Run.
type RunFunc func(ctx context.Context, c *ssh.Client, cmd compose.Command, stdin io.Reader, limit int) (*dockerssh.RunResult, error)

// SetRun replaces the remote command runner; intended for tests.
func (s *Service) SetRun(r RunFunc) { s.run = r }

// checkCompose resolves the compose root (root, else the SSH user's
// <home>/optimus-compose), creates it and checks that it is writable, then
// checks the compose plugin. Every failure is reported as a fixed safe message.
func (s *Service) checkCompose(ctx context.Context, c *ssh.Client, m *models.DockerHost, root string) *ComposeCheck {
	ctx, cancel := context.WithTimeout(ctx, ComposeCheckTimeout)
	defer cancel()
	out := &ComposeCheck{}
	if root == "" {
		res, err := s.run(ctx, c, compose.HomeDir(), nil, checkOutputLimit)
		if err != nil {
			return out.execFailed(err)
		}
		derived, ok := compose.RootFromHome(res.Stdout)
		if res.ExitCode != 0 || !ok {
			return out.fail("docker.host.compose.home_unknown",
				"could not determine the SSH user's home directory; set the compose directory manually")
		}
		root = derived
	}
	out.Root = root

	res, err := s.run(ctx, c, compose.PrepareRoot(root), nil, checkOutputLimit)
	if err != nil {
		return out.execFailed(err)
	}
	if res.ExitCode != 0 {
		return out.fail("docker.host.compose.root_not_writable",
			fmt.Sprintf("compose directory %s cannot be created or written by SSH user %s", root, m.Username))
	}

	socket := m.SocketPath
	if socket == "" {
		socket = dockerssh.DefaultSocketPath
	}
	res, err = s.run(ctx, c, compose.Version(socket), nil, checkOutputLimit)
	if err != nil {
		return out.execFailed(err)
	}
	if res.ExitCode != 0 {
		return out.fail("docker.host.compose.unavailable", "docker compose is not available to the SSH user")
	}
	if v := strings.TrimSpace(string(res.Stdout)); composeVersionRe.MatchString(v) {
		out.Version = v
	}
	out.OK = true
	return out
}

func (c *ComposeCheck) fail(key, msg string) *ComposeCheck {
	c.OK, c.MessageKey, c.Message = false, key, msg
	return c
}

func (c *ComposeCheck) execFailed(err error) *ComposeCheck {
	return c.fail("docker.host.compose.exec_failed", dockerssh.SafeMessage(dockerssh.Classify(err)))
}

// composeProbe opens a second SSH connection with the material of a probe and
// runs the compose checks. The connection must present the host key the
// Engine probe observed.
func (s *Service) composeProbe(ctx context.Context, m *models.DockerHost, mat dockerssh.Material, fp, root string) *ComposeCheck {
	probe := *m
	if fp != "" {
		probe.HostKeyFingerprint = &fp
	}
	c, _, err := s.sshDial(ctx, &probe, mat)
	if err != nil {
		return (&ComposeCheck{Root: root}).execFailed(err)
	}
	if c != nil {
		defer func() { _ = c.Close() }()
	}
	return s.checkCompose(ctx, c, m, root)
}

// composeTest runs the compose checks for a saved host whose Engine check
// just succeeded (so its host key is pinned) and, when the host has no
// compose root yet and the checks pass, pins the derived root. It reports
// whether this call set the root.
func (s *Service) composeTest(ctx context.Context, m *models.DockerHost, mat dockerssh.Material) (*ComposeCheck, bool) {
	c, _, err := s.sshDial(ctx, m, mat)
	if err != nil {
		return (&ComposeCheck{}).execFailed(err), false
	}
	if c != nil {
		defer func() { _ = c.Close() }()
	}
	stored := ""
	if m.ComposeRoot != nil {
		stored = *m.ComposeRoot
	}
	out := s.checkCompose(ctx, c, m, stored)
	if stored != "" || !out.OK {
		return out, false
	}
	pinCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	set, err := s.repo.PinComposeRoot(pinCtx, m.ID, out.Root)
	if err != nil {
		return out.fail("docker.host.compose.save_failed", "compose directory could not be saved"), false
	}
	// set is false when a concurrent update stored a root first; that root
	// wins and is checked by the next test.
	return out, set
}

// validRootInput trims and validates an operator-supplied compose root.
func validRootInput(raw string) (string, error) {
	root := strings.TrimSpace(raw)
	if root != "" && !compose.ValidRoot(root) {
		return "", validation("docker.host.compose_root_invalid",
			"compose_root must be an absolute path of letters, digits, '.', '_', '-' and '/'")
	}
	return root, nil
}

func cloneMaterial(m dockerssh.Material) dockerssh.Material {
	cp := func(b []byte) []byte {
		if b == nil {
			return nil
		}
		return append([]byte(nil), b...)
	}
	return dockerssh.Material{PrivateKey: cp(m.PrivateKey), Passphrase: cp(m.Passphrase), Password: cp(m.Password)}
}
