// Package gitsrc fetches a Compose Git repository in memory and packs one
// application directory for upload. Nothing is written to disk.
package gitsrc

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"golang.org/x/crypto/ssh"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

// Auth kinds.
const (
	AuthNone   = "none"
	AuthSSHKey = "ssh_key"
	AuthToken  = "token"
)

// Auth carries the credential material for one Git operation.
type Auth struct {
	Kind          string // none|ssh_key|token
	PrivateKey    []byte
	Passphrase    []byte
	Token         []byte
	Username      string
	PinnedHostKey *string
}

// Wipe zeroes all secret byte slices.
func (a *Auth) Wipe() {
	for _, b := range [][]byte{a.PrivateKey, a.Passphrase, a.Token} {
		for i := range b {
			b[i] = 0
		}
	}
}

var errHostKeyMismatch = errors.New("git host key does not match pinned fingerprint")

// hostKeyObserver records the host key fingerprint presented during an SSH
// handshake. The handshake runs on a goroutine that may outlive the caller,
// so access is synchronized.
type hostKeyObserver struct {
	mu sync.Mutex
	fp string
}

func (o *hostKeyObserver) set(fp string) {
	o.mu.Lock()
	o.fp = fp
	o.mu.Unlock()
}

func (o *hostKeyObserver) get() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.fp
}

// hostKeyCallback implements trust on first use, mirroring the Docker host
// SSH dialer: no stored fingerprint accepts the key; otherwise it must match.
// observed is always set so callers can pin it.
func hostKeyCallback(stored *string, observed *hostKeyObserver) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		fp := client.Fingerprint(key)
		observed.set(fp)
		if stored == nil || *stored == "" {
			return nil
		}
		if subtle.ConstantTimeCompare([]byte(*stored), []byte(fp)) == 1 {
			return nil
		}
		return errHostKeyMismatch
	}
}

// buildAuth returns the go-git auth method for url. observed receives the
// SSH host key fingerprint when the transport is SSH.
func buildAuth(ctx context.Context, rawURL string, a Auth, observed *hostKeyObserver) (transport.AuthMethod, error) {
	proto, err := classifyURL(rawURL)
	if err != nil {
		return nil, err
	}
	ssh := proto == "ssh"
	switch a.Kind {
	case AuthSSHKey:
		if !ssh {
			return nil, apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
		}
		user := "git"
		if ep, err := transport.NewEndpoint(rawURL); err == nil && ep.User != "" {
			user = ep.User
		}
		var (
			m   *gitssh.PublicKeys
			err error
		)
		if len(a.Passphrase) > 0 {
			m, err = gitssh.NewPublicKeys(user, a.PrivateKey, string(a.Passphrase))
		} else {
			m, err = gitssh.NewPublicKeys(user, a.PrivateKey, "")
		}
		if err != nil {
			return nil, apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
		}
		m.HostKeyCallback = hostKeyCallback(a.PinnedHostKey, observed)
		return &timedKeys{PublicKeys: m, timeout: sshDialTimeout(ctx)}, nil
	case AuthToken:
		if ssh || proto != "https" || len(a.Token) == 0 {
			return nil, apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
		}
		user := a.Username
		if user == "" {
			user = "git"
		}
		return &http.BasicAuth{Username: user, Password: string(a.Token)}, nil
	default:
		if ssh {
			// Never fall back to an ambient ssh-agent or known_hosts.
			return nil, apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
		}
		return nil, nil
	}
}

// allowFileProtocol permits file:// URLs; only tests set it.
var allowFileProtocol bool

// classifyURL returns the lower-case protocol of rawURL using go-git's own
// endpoint parser, so classification can never disagree with the transport.
// Only https and ssh (including scp-like syntax) are accepted.
func classifyURL(rawURL string) (string, error) {
	unsupported := apperr.New(apperr.CodeValidation, "credentials.git_repo.url_unsupported", "unsupported git URL")
	if strings.TrimSpace(rawURL) == "" {
		return "", unsupported
	}
	ep, err := transport.NewEndpoint(rawURL)
	if err != nil {
		return "", unsupported
	}
	switch p := strings.ToLower(ep.Protocol); p {
	case "https", "ssh":
		return p, nil
	case "file":
		if allowFileProtocol && strings.HasPrefix(strings.ToLower(rawURL), "file://") {
			return p, nil
		}
	}
	return "", unsupported
}

// sshDialTimeout returns the connect/handshake bound for ctx.
func sshDialTimeout(ctx context.Context) time.Duration {
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d > 0 {
			return d
		}
	}
	return compose.GitTimeout
}

// timedKeys applies a connect timeout to the SSH client configuration.
type timedKeys struct {
	*gitssh.PublicKeys
	timeout time.Duration
}

func (t *timedKeys) ClientConfig() (*ssh.ClientConfig, error) {
	cfg, err := t.PublicKeys.ClientConfig()
	if err != nil {
		return nil, err
	}
	cfg.Timeout = t.timeout
	return cfg, nil
}

// runCtx runs fn in a goroutine and returns early with ctx.Err() when ctx
// ends first, since SSH handshakes in go-git cannot be cancelled. The result
// travels only through the channel: an abandoned goroutine writes nothing the
// caller can observe, so fn must not assign captured variables.
func runCtx[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := fn()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// mapErr converts a go-git or transport error to a safe business error.
// Raw error text is never exposed.
func mapErr(err error) *apperr.BizError {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return apperr.New(apperr.CodeGitUnreachable, "credentials.git_repo.unreachable", "git repository is unreachable")
	case errors.Is(err, errHostKeyMismatch):
		return apperr.New(apperr.CodeDockerHostKeyMismatch, "credentials.git_repo.host_key_mismatch", "git host key does not match the pinned fingerprint")
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed),
		errors.Is(err, transport.ErrInvalidAuthMethod), errors.Is(err, transport.ErrEmptyUploadPackRequest):
		return apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
	case strings.Contains(err.Error(), "unable to authenticate"), strings.Contains(err.Error(), "handshake failed"):
		return apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
	default:
		return apperr.New(apperr.CodeGitUnreachable, "credentials.git_repo.unreachable", "git repository is unreachable")
	}
}

// ValidateURL reports the protocol ("https" or "ssh") of a supported Git URL
// or a validation error with key credentials.git_repo.url_unsupported.
func ValidateURL(raw string) (string, error) { return classifyURL(raw) }
