package client

import (
	"bytes"
	"context"
	"errors"
	"io"

	"golang.org/x/crypto/ssh"

	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

// RunResult is the captured outcome of one remote command. A non-zero
// ExitCode is data, not a transport failure.
type RunResult struct {
	Stdout, Stderr []byte
	ExitCode       int
}

// cappedBuffer keeps at most limit bytes and silently discards the rest so
// the remote process is never blocked by a full pipe.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		b.buf.Write(p[:room])
	}
	return len(p), nil
}

// Run executes one allow-listed command in its own session. Output is capped
// at limit bytes per stream. Context expiry closes the session and returns a
// KindTimeout error. Stdin and outputs are never logged.
func Run(ctx context.Context, c *ssh.Client, cmd compose.Command, stdin io.Reader, limit int) (*RunResult, error) {
	stdout := &cappedBuffer{limit: limit}
	stderr := &cappedBuffer{limit: limit}
	sessCh := make(chan *ssh.Session, 1)
	done := make(chan error, 1)
	// Session open and run share one goroutine so the select below covers a
	// host that goes silent after the handshake.
	go func() {
		sess, err := c.NewSession()
		if err != nil {
			done <- err
			return
		}
		sessCh <- sess
		sess.Stdin = stdin
		sess.Stdout = stdout
		sess.Stderr = stderr
		done <- sess.Run(cmd.String())
		_ = sess.Close()
	}()
	select {
	case <-ctx.Done():
		select {
		case sess := <-sessCh:
			_ = sess.Close()
		default:
			// Still opening: closing the connection unblocks NewSession.
			_ = c.Close()
		}
		return nil, &Error{Kind: KindTimeout, err: ctx.Err()}
	case err := <-done:
		res := &RunResult{Stdout: stdout.buf.Bytes(), Stderr: stderr.buf.Bytes()}
		if err == nil {
			return res, nil
		}
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			res.ExitCode = exit.ExitStatus()
			return res, nil
		}
		return nil, &Error{Kind: KindUnreachable, err: err}
	}
}
