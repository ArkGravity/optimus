package client_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dockerclient "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

func TestRun_CapturesExitCodeAndStdin(t *testing.T) {
	srv := startFakeSSH(t, nil)
	var gotCmd string
	srv.setExec(func(cmd string, stdin io.Reader, stdout, stderr io.Writer) int {
		gotCmd = cmd
		b, _ := io.ReadAll(stdin)
		_, _ = stdout.Write([]byte("in:" + string(b)))
		_, _ = stderr.Write([]byte("oops"))
		return 3
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, _, err := dockerclient.DialSSH(ctx, hostFor(t, srv.addr, dockerclient.AuthPassword, ""), dockerclient.Material{Password: []byte(testPassword)})
	require.NoError(t, err)
	defer c.Close()

	cmd := compose.Extract("/tmp/.staging/s")
	res, err := dockerclient.Run(ctx, c, cmd, strings.NewReader("payload"), 1024)
	require.NoError(t, err)
	require.Equal(t, 3, res.ExitCode)
	require.Equal(t, "in:payload", string(res.Stdout))
	require.Equal(t, "oops", string(res.Stderr))
	require.Equal(t, cmd.String(), gotCmd)

	// Output is capped at limit.
	srv.setExec(func(_ string, _ io.Reader, stdout, _ io.Writer) int {
		_, _ = stdout.Write([]byte(strings.Repeat("a", 100)))
		return 0
	})
	res, err = dockerclient.Run(ctx, c, cmd, nil, 10)
	require.NoError(t, err)
	require.Len(t, res.Stdout, 10)
	require.Zero(t, res.ExitCode)
}

func TestRun_TimeoutClosesSession(t *testing.T) {
	srv := startFakeSSH(t, nil)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	srv.setExec(func(string, io.Reader, io.Writer, io.Writer) int {
		<-release
		return 0
	})
	c, _, err := dockerclient.DialSSH(t.Context(), hostFor(t, srv.addr, dockerclient.AuthPassword, ""), dockerclient.Material{Password: []byte(testPassword)})
	require.NoError(t, err)
	defer c.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = dockerclient.Run(ctx, c, compose.Version("/var/run/docker.sock"), nil, 1024)
	require.Error(t, err)
	require.Equal(t, dockerclient.KindTimeout, dockerclient.Classify(err))
	require.Less(t, time.Since(start), 5*time.Second)
}

func TestRun_TimeoutWhileOpeningSession(t *testing.T) {
	srv := startFakeSSH(t, nil)
	srv.mu.Lock()
	srv.hangSession = true
	srv.mu.Unlock()
	c, _, err := dockerclient.DialSSH(t.Context(), hostFor(t, srv.addr, dockerclient.AuthPassword, ""), dockerclient.Material{Password: []byte(testPassword)})
	require.NoError(t, err)
	defer c.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = dockerclient.Run(ctx, c, compose.Version("/var/run/docker.sock"), nil, 1024)
	require.Error(t, err)
	require.Equal(t, dockerclient.KindTimeout, dockerclient.Classify(err))
	require.Less(t, time.Since(start), 5*time.Second)
}
