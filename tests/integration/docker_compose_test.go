//go:build dbtest

package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/credentials/vault"
	"github.com/ArkGravity/optimus/internal/modules/docker"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
	"github.com/ArkGravity/optimus/internal/seed"
)

// TestCompose_CRUDAndInUseRefusals covers the reference rules between SSH
// keys, Docker hosts, Git repositories and compose applications.
func TestCompose_CRUDAndInUseRefusals(t *testing.T) {
	gdb, teardown := db.StartTestPostgres(t, filepath.Join("..", "..", "migrations"))
	t.Cleanup(teardown)
	ctx := context.Background()
	_, err := permissions.Register(ctx, gdb, permissions.All)
	require.NoError(t, err)
	_, err = seed.Run(ctx, gdb, seed.Options{AdminUsername: "admin", AdminEmail: "a@x", BcryptCost: 4})
	require.NoError(t, err)
	var admin models.User
	require.NoError(t, gdb.Where("username = ?", "admin").First(&admin).Error)

	cipher, err := vault.NewCipher(make([]byte, vault.KeyLen))
	require.NoError(t, err)
	rec := audit.NewRecorder(gdb)
	creds := credentials.New(gdb, cipher, rec)
	dockerMod := docker.New(gdb, cipher, creds.Consumer, creds.GitRepo, rec)
	creds.GitRepo.SetInUseCounter(dockerMod.ComposeApp.Repo())
	require.NoError(t, dockerMod.Start(ctx))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.CtxKeyUserID, admin.ID)
		c.Next()
	})
	cache := rbac.NewPermissionCache(gdb, time.Minute)
	protected := r.Group("/api/v1")
	creds.MountRoutes(protected, cache)
	dockerMod.MountRoutes(protected, cache)

	call := func(method, path string) (int, int) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		var env struct {
			Code int `json:"code"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
		return w.Code, env.Code
	}
	id := func(v uint64) string { return strconv.FormatUint(v, 10) }

	hostKey := &models.CredentialSSHKey{Name: "host-key", Username: "u", PrivateKeyEnc: []byte("x")}
	repoKey := &models.CredentialSSHKey{Name: "repo-key", Username: "git", PrivateKeyEnc: []byte("x")}
	require.NoError(t, gdb.Create(hostKey).Error)
	require.NoError(t, gdb.Create(repoKey).Error)
	h := &models.DockerHost{Name: "h", Host: "10.0.0.1", Port: 22, AuthType: "ssh_key", SSHKeyID: &hostKey.ID, Username: "u"}
	require.NoError(t, gdb.Create(h).Error)
	repo := &models.CredentialGitRepo{Name: "r", URL: "ssh://git@example.test/r.git", AuthType: "ssh_key", SSHKeyID: &repoKey.ID}
	require.NoError(t, gdb.Create(repo).Error)
	app := &models.DockerComposeApp{Name: "a", RepoID: repo.ID, Branch: "main", Path: ".", HostID: h.ID, ProjectName: "demo"}
	require.NoError(t, gdb.Create(app).Error)

	// Reads work through the full route tree.
	status, code := call("GET", "/api/v1/credentials/git-repos")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 0, code)
	status, _ = call("GET", "/api/v1/docker/compose-apps/"+id(app.ID))
	require.Equal(t, http.StatusOK, status)

	// Keys referenced by a host or a repository cannot be deleted.
	status, _ = call("DELETE", "/api/v1/credentials/ssh-keys/"+id(hostKey.ID))
	require.Equal(t, http.StatusConflict, status)
	status, code = call("DELETE", "/api/v1/credentials/ssh-keys/"+id(repoKey.ID))
	require.Equal(t, http.StatusConflict, status)
	require.Equal(t, 45002, code)

	// A live application blocks host and repository deletion.
	status, code = call("DELETE", "/api/v1/docker/hosts/"+id(h.ID))
	require.Equal(t, http.StatusConflict, status)
	require.Equal(t, 44002, code)
	status, code = call("DELETE", "/api/v1/credentials/git-repos/"+id(repo.ID))
	require.Equal(t, http.StatusConflict, status)
	require.Equal(t, 45001, code)

	// Detaching the application releases the host and repository.
	status, _ = call("DELETE", "/api/v1/docker/compose-apps/"+id(app.ID)+"?mode=detach")
	require.Equal(t, http.StatusOK, status)
	status, _ = call("DELETE", "/api/v1/credentials/git-repos/"+id(repo.ID))
	require.Equal(t, http.StatusOK, status)
	var detached int64
	require.NoError(t, gdb.Unscoped().Model(&models.DockerComposeApp{}).Where("id = ? AND repo_id IS NULL", app.ID).Count(&detached).Error)
	require.EqualValues(t, 1, detached, "the detached application no longer references the deleted repository")
	status, _ = call("DELETE", "/api/v1/docker/hosts/"+id(h.ID))
	require.Equal(t, http.StatusOK, status)
	status, _ = call("DELETE", "/api/v1/credentials/ssh-keys/"+id(repoKey.ID))
	require.Equal(t, http.StatusOK, status)
	status, _ = call("DELETE", "/api/v1/credentials/ssh-keys/"+id(hostKey.ID))
	require.Equal(t, http.StatusOK, status)
}
