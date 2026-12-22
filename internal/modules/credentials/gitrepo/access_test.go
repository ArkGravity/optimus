//go:build dbtest

package gitrepo_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/gitsrc"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/credentials/gitrepo"
	"github.com/ArkGravity/optimus/internal/modules/credentials/sshkey"
)

// recordingKeys wraps the real SSH key service and records each consumption.
type recordingKeys struct {
	inner    gitrepo.SSHKeyConsumer
	actors   []*uint64
	purposes []string
}

func (r *recordingKeys) Consume(ctx context.Context, actor *uint64, id uint64, purpose string) (*sshkey.ConsumeRecord, error) {
	r.actors = append(r.actors, actor)
	r.purposes = append(r.purposes, purpose)
	return r.inner.Consume(ctx, actor, id, purpose)
}

// consumeAudits returns the purposes of credentials.consume rows for Git repositories.
func (f *fixture) consumeAudits(t *testing.T, id uint64) []string {
	t.Helper()
	var rows []models.AuditLog
	require.NoError(t, f.db.Where("action = ? AND target_type = ?", "credentials.consume", "credentials.git_repo").
		Order("id").Find(&rows).Error)
	var out []string
	for _, r := range rows {
		var p map[string]any
		require.NoError(t, json.Unmarshal(r.Payload, &p))
		if r.TargetID == uintToString(id) {
			out = append(out, p["purpose"].(string))
		}
	}
	return out
}

func (f *fixture) createUser(t *testing.T, name string) uint64 {
	t.Helper()
	u := &models.User{Username: name, Email: name + "@example.test", PasswordHash: "x"}
	require.NoError(t, f.db.Create(u).Error)
	return u.ID
}

func TestRemote_TokenAuditedAndWiped(t *testing.T) {
	f := newFixture(t)
	d := f.createTokenRepo(t)
	var raw []byte
	f.svc.SetGit(func(_ context.Context, _ string, a gitsrc.Auth) (*gitsrc.Remote, map[string]string, error) {
		raw = a.Token
		require.Equal(t, "tok", string(a.Token))
		return &gitsrc.Remote{Branches: []string{"main"}, DefaultBranch: "main"}, map[string]string{"main": "abc"}, nil
	}, nil)

	actor := f.createUser(t, "operator")
	rem, shas, err := f.svc.Remote(t.Context(), actor, d.ID, "docker.compose.app.status")
	require.NoError(t, err)
	require.Equal(t, "main", rem.DefaultBranch)
	require.Equal(t, "abc", shas["main"])
	require.NotEmpty(t, raw)
	for _, b := range raw {
		require.Zero(t, b, "token material is wiped after the call")
	}
	require.Equal(t, []string{"docker.compose.app.status"}, f.consumeAudits(t, d.ID))
}

func TestRemote_SystemTokenAuditPurpose(t *testing.T) {
	f := newFixture(t)
	d := f.createTokenRepo(t)
	_, _, err := f.svc.Remote(t.Context(), 0, d.ID, "docker.compose.deploy")
	require.NoError(t, err)
	require.Equal(t, []string{"system:docker.compose.deploy"}, f.consumeAudits(t, d.ID))
}

func TestRemote_NoneAuthNoAudit(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "pub", URL: "https://example.com/o/p.git", AuthType: "none"})
	require.NoError(t, err)
	_, _, err = f.svc.Remote(t.Context(), 0, d.ID, "docker.compose.app.status")
	require.NoError(t, err)
	require.Empty(t, f.consumeAudits(t, d.ID))
}

func TestRemote_SystemPurpose(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	keys := &recordingKeys{inner: f.keys}
	svc := gitrepo.NewService(gitrepo.NewRepo(f.db), f.cipher, keys, nil)
	svc.SetGit(f.git.ls, f.git.checkout)
	actor := f.createUser(t, "operator")
	d, err := svc.Create(t.Context(), actor, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)

	_, err = svc.Checkout(t.Context(), 0, d.ID, "main", "", "docker.compose.deploy")
	require.NoError(t, err)
	last := len(keys.purposes) - 1
	require.Nil(t, keys.actors[last])
	require.Equal(t, "system:docker.compose.deploy", keys.purposes[last])

	_, _, err = svc.Remote(t.Context(), actor, d.ID, "docker.compose.app.branch")
	require.NoError(t, err)
	last = len(keys.purposes) - 1
	require.Equal(t, actor, *keys.actors[last])
	require.Equal(t, "docker.compose.app.branch", keys.purposes[last])
}

func TestCheckout_PinsWhenUnset(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)
	require.NoError(t, f.svc.Retrust(t.Context(), 0, "", "", d.ID))
	f.git.fingerprint = "SHA256:a"

	tree, err := f.svc.Checkout(t.Context(), 0, d.ID, "main", "", "docker.compose.deploy")
	require.NoError(t, err)
	require.Equal(t, "abc123", tree.SHA)
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, "SHA256:a", got.HostKeyFingerprint)
}

func TestCheckout_KeepsPinnedOnMismatch(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)
	var pinned *string
	f.svc.SetGit(nil, func(_ context.Context, _, _, _ string, a gitsrc.Auth) (*gitsrc.Tree, error) {
		pinned = a.PinnedHostKey
		return nil, apperr.New(apperr.CodeDockerHostKeyMismatch, "credentials.git_repo.host_key_mismatch", "git host key does not match the pinned fingerprint")
	})

	_, err = f.svc.Checkout(t.Context(), 0, d.ID, "main", "", "docker.compose.deploy")
	requireBiz(t, err, apperr.CodeDockerHostKeyMismatch, "credentials.git_repo.host_key_mismatch")
	require.NotNil(t, pinned)
	require.Equal(t, "SHA256:first", *pinned, "the stored pin is enforced")
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, "SHA256:first", got.HostKeyFingerprint)
}

func TestMeta_ReturnsNonSecretFields(t *testing.T) {
	f := newFixture(t)
	d := f.createTokenRepo(t)
	m, err := f.svc.Meta(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, gitrepo.Meta{ID: d.ID, Name: "r", URL: "https://example.com/o/r.git"}, *m)
	_, err = f.svc.Meta(t.Context(), d.ID+100)
	requireBiz(t, err, apperr.CodeNotFound, "credentials.git_repo.not_found")
}
