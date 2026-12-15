package compose_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

const stg = "/r/.staging/web-1"

var tgt = compose.Target{Project: "web", Dir: "/opt/optimus/compose/web", Socket: "/var/run/docker.sock"}

func TestUp_RendersExactArgv(t *testing.T) {
	require.Equal(t,
		`DOCKER_HOST='unix:///var/run/docker.sock' docker compose -p 'web' --project-directory '/opt/optimus/compose/web' up -d --remove-orphans`,
		compose.Up(tgt).String())
}

func TestConfigPullVersionRender(t *testing.T) {
	require.Equal(t,
		`DOCKER_HOST='unix:///var/run/docker.sock' docker compose -p 'web' --project-directory '/opt/optimus/compose/web' config --format json`,
		compose.Config(tgt).String())
	require.Contains(t, compose.Pull(tgt).String(), " pull")
	require.Equal(t, `DOCKER_HOST='unix:///var/run/docker.sock' docker compose version --short`,
		compose.Version("/var/run/docker.sock").String())
}

func TestDown_VolumesFlagOnlyWhenRequested(t *testing.T) {
	require.NotContains(t, compose.Down(tgt, false).String(), "-v")
	require.True(t, strings.HasSuffix(compose.Down(tgt, true).String(), " down -v"))
}

func TestValidators(t *testing.T) {
	for _, ok := range []string{"apps/nginx/compose.yaml", "compose.yaml", ".env", "a-b/c_d@1+2"} {
		require.True(t, compose.ValidRelPath(ok), ok)
	}
	for _, bad := range []string{"../x", "a/./b", "-rf", "a/-b", "a b", "a'b", "", "/abs", "a//b", "a/", "."} {
		require.False(t, compose.ValidRelPath(bad), bad)
	}
	require.True(t, compose.ValidProject("web_1-a"))
	require.False(t, compose.ValidProject("Web"))
	require.False(t, compose.ValidProject("-web"))
	require.False(t, compose.ValidProject(""))
	require.False(t, compose.ValidProject(strings.Repeat("a", 64)))
	require.True(t, compose.ValidProject(strings.Repeat("a", 63)))
	require.True(t, compose.ValidAbsDir("/opt/optimus/compose"))
	require.False(t, compose.ValidAbsDir("/opt/../etc"))
	require.False(t, compose.ValidAbsDir("relative"))
	require.False(t, compose.ValidAbsDir("/a b"))
	require.False(t, compose.ValidAbsDir("/"))
}

func TestDirHelpers(t *testing.T) {
	const root = "/home/deploy/optimus-compose"
	require.Equal(t, root+"/.staging/web-7", compose.StagingDir(root, "web", 7))
	require.Equal(t, root+"/web", compose.ManagedDir(root, "web"))
}

func TestRootFromHome(t *testing.T) {
	for in, want := range map[string]string{
		"/home/deploy\n": "/home/deploy/optimus-compose",
		"/root\r\n":      "/root/optimus-compose",
		"/data/home/u":   "/data/home/u/optimus-compose",
	} {
		got, ok := compose.RootFromHome([]byte(in))
		require.True(t, ok, in)
		require.Equal(t, want, got)
	}
	for _, bad := range []string{"", "\n", "/\n", "relative", "/home/a b", "/home/../etc", "/home/x\n/y", "/" + strings.Repeat("a", compose.MaxRootLen)} {
		_, ok := compose.RootFromHome([]byte(bad))
		require.False(t, ok, bad)
	}
}

func TestHostChecks(t *testing.T) {
	require.Equal(t, `printf '%s\n' "$HOME"`, compose.HomeDir().String())
	require.Equal(t, `mkdir -p -- '/home/deploy/optimus-compose' && test -w '/home/deploy/optimus-compose'`,
		compose.PrepareRoot("/home/deploy/optimus-compose").String())
	require.True(t, compose.ValidRoot("/srv/compose"))
	require.False(t, compose.ValidRoot("/"))
	require.False(t, compose.ValidRoot("/"+strings.Repeat("a", compose.MaxRootLen)))
	require.Panics(t, func() { compose.PrepareRoot("/a b") })
	require.Panics(t, func() { compose.PrepareRoot("/") })
}

func TestConstructors_PanicOnInvalidToken(t *testing.T) {
	bad := compose.Target{Project: "web;rm", Dir: tgt.Dir, Socket: tgt.Socket}
	require.Panics(t, func() { compose.Up(bad) })
	require.Panics(t, func() { compose.Up(compose.Target{Project: "web", Dir: "/a b", Socket: tgt.Socket}) })
	require.Panics(t, func() { compose.Up(compose.Target{Project: "web", Dir: tgt.Dir, Socket: "/s'; id"}) })
	require.Panics(t, func() { compose.Version("x") })
	require.Panics(t, func() { compose.Extract("/a/../b") })
	require.Panics(t, func() { compose.Replace(stg, "/d", []string{"../x"}) })
	require.Panics(t, func() { compose.RemoveFiles("/d", []string{"-rf"}) })
}

func TestReplace_QuotesEveryPath(t *testing.T) {
	got := compose.Replace("/opt/optimus/compose/.staging/web-1", "/opt/optimus/compose/web", []string{"old.yaml", "sub/x.env"}).String()
	require.Equal(t, `mkdir -p -- '/opt/optimus/compose/web' && rm -f -- '/opt/optimus/compose/web/old.yaml' '/opt/optimus/compose/web/sub/x.env' && cp -Rp -- '/opt/optimus/compose/.staging/web-1/.' '/opt/optimus/compose/web/' && rm -rf -- '/opt/optimus/compose/.staging/web-1'`, got)
	require.NotContains(t, compose.Replace(stg, "/d", nil).String(), "rm -f")
}

func TestExtractAndRemoveFiles(t *testing.T) {
	require.Equal(t, `mkdir -p -- '/r/.staging/web-1' && tar -x -f - -C '/r/.staging/web-1'`, compose.Extract(stg).String())
	require.Equal(t, `rm -f -- '/d/a.yaml'`, compose.RemoveFiles("/d", []string{"a.yaml"}).String())
}

func TestPathHelpers_PanicOnUnsafeInput(t *testing.T) {
	require.Panics(t, func() { compose.StagingDir("/opt/c", "../web", 7) })
	require.Panics(t, func() { compose.StagingDir("/opt/c", "", 7) })
	require.Panics(t, func() { compose.ManagedDir("/opt/c", "") })
	require.Panics(t, func() { compose.ManagedDir("/opt/c", "../x") })
	require.Panics(t, func() { compose.ManagedDir("/opt/c/.", "web") })
	require.Panics(t, func() { compose.ManagedDir("relative", "web") })
}

func TestValidAbsDir_RequiresCanonical(t *testing.T) {
	for _, bad := range []string{"/.", "//", "/./", "/a/", "/a//b", "/a/./b", "/"} {
		require.False(t, compose.ValidAbsDir(bad), bad)
	}
	require.True(t, compose.ValidAbsDir("/a/b"))
}

func TestReplaceExtract_RequireStagingLayout(t *testing.T) {
	require.Panics(t, func() { compose.Replace("/opt/c/web-1", "/opt/c/web", nil) })
	require.Panics(t, func() { compose.Replace("/opt/c/other/web-1", "/opt/c/web", nil) })
	require.Panics(t, func() { compose.Replace("/opt/c/.staging/web", "/opt/c/.staging/web", nil) })
	require.Panics(t, func() { compose.Extract("/opt/c/web") })
	require.NotPanics(t, func() { compose.Replace("/opt/c/.staging/web-1", "/opt/c/web", nil) })
}

func TestRemoveStaging_OnlyStagingLayout(t *testing.T) {
	require.Equal(t, `rm -rf -- '/r/.staging/web-1'`, compose.RemoveStaging(stg).String())
	require.Panics(t, func() { compose.RemoveStaging("/opt/c/web") })
	require.Panics(t, func() { compose.RemoveStaging("/opt/c/.staging") })
	require.Panics(t, func() { compose.RemoveStaging("relative/.staging/x") })
}
