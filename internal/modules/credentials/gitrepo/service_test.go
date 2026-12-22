//go:build dbtest

package gitrepo_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/gitsrc"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/internal/modules/credentials/gitrepo"
	"github.com/ArkGravity/optimus/internal/modules/credentials/sshkey"
	"github.com/ArkGravity/optimus/internal/modules/credentials/vault"
)

type fakeGit struct {
	mu          sync.Mutex
	err         error
	fingerprint string
	calls       int
	seen        []gitsrc.Auth
	urls        []string
}

func (f *fakeGit) ls(_ context.Context, url string, a gitsrc.Auth) (*gitsrc.Remote, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.urls = append(f.urls, url)
	f.seen = append(f.seen, gitsrc.Auth{
		Kind: a.Kind, Username: a.Username, PinnedHostKey: a.PinnedHostKey,
		PrivateKey: append([]byte(nil), a.PrivateKey...), Token: append([]byte(nil), a.Token...),
	})
	if f.err != nil {
		return nil, nil, f.err
	}
	return &gitsrc.Remote{Branches: []string{"dev", "main"}, DefaultBranch: "main", HostKeyFingerprint: f.fingerprint}, nil, nil
}

func (f *fakeGit) checkout(_ context.Context, _, _, _ string, _ gitsrc.Auth) (*gitsrc.Tree, error) {
	fs := memfs.New()
	_ = fs.MkdirAll("app", 0o755)
	w, _ := fs.Create("app/compose.yaml")
	_, _ = w.Write([]byte("services: {}\n"))
	_ = w.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	return &gitsrc.Tree{FS: fs, SHA: "abc123", HostKeyFingerprint: f.fingerprint}, nil
}

type fixture struct {
	svc    *gitrepo.Service
	keys   *sshkey.Service
	cipher *vault.Cipher
	git    *fakeGit
	db     *gorm.DB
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
	fg := &fakeGit{fingerprint: "SHA256:first"}
	svc := gitrepo.NewService(gitrepo.NewRepo(gdb), cipher, creds.SSH, rec)
	svc.SetGit(fg.ls, fg.checkout)
	return &fixture{svc: svc, keys: creds.SSH, cipher: cipher, git: fg, db: gdb}
}

func (f *fixture) createKey(t *testing.T, name string) *sshkey.Detail {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	require.NoError(t, err)
	k, err := f.keys.Create(t.Context(), 0, "", "", sshkey.CreateRequest{Name: name, Username: "git", PrivateKey: string(pem.EncodeToMemory(blk))})
	require.NoError(t, err)
	return k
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

func uptr(v uint64) *uint64 { return &v }
func sptr(v string) *string { return &v }

func (f *fixture) auditCount(t *testing.T, action string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.db.Model(&models.AuditLog{}).Where("action = ?", action).Count(&n).Error)
	return n
}

func TestCreate_InfersAuthMismatchRejected(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	for _, c := range []gitrepo.CreateRequest{
		{Name: "a", URL: "https://example.com/o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)},
		{Name: "b", URL: "git@example.com:o/r.git", AuthType: "token", Token: "t"},
		{Name: "c", URL: "git@example.com:o/r.git", AuthType: "none"},
		{Name: "d", URL: "ssh://git@example.com/o/r.git", AuthType: "token", Token: "t"},
	} {
		_, err := f.svc.Create(t.Context(), 0, "", "", c)
		requireBiz(t, err, apperr.CodeValidation, "credentials.git_repo.auth_scheme_mismatch")
	}
	require.Zero(t, f.git.calls, "mismatches are rejected before any network call")
}

func TestCreate_RejectsUnsafeURLs(t *testing.T) {
	f := newFixture(t)
	long := "https://example.com/" + string(make([]byte, 0))
	for i := 0; i < 520; i++ {
		long += "a"
	}
	for _, u := range []string{"http://example.com/r.git", "file:///tmp/r", "https://u:p@example.com/r.git", "https://token@example.com/r.git", "git:secret@example.com:o/r.git", long, ""} {
		_, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "x", URL: u, AuthType: "none"})
		be, ok := apperr.AsBiz(err)
		require.True(t, ok, u)
		require.Equal(t, apperr.CodeValidation, be.Code, u)
	}
	require.Zero(t, f.git.calls)
}

func TestCreate_ProbesAndFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.git.err = apperr.New(apperr.CodeGitUnreachable, "credentials.git_repo.unreachable", "git repository is unreachable")
	_, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/o/r.git", AuthType: "none"})
	requireBiz(t, err, apperr.CodeGitUnreachable, "credentials.git_repo.unreachable")
	var n int64
	require.NoError(t, f.db.Model(&models.CredentialGitRepo{}).Count(&n).Error)
	require.Zero(t, n)
	require.Zero(t, f.auditCount(t, "credentials.git_repo.create"))
}

func TestCreate_PinsFingerprintFromProbe(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "1.1.1.1", "ua", gitrepo.CreateRequest{
		Name: " r ", URL: "git@example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID),
	})
	require.NoError(t, err)
	require.Equal(t, "r", d.Name)
	require.Equal(t, "SHA256:first", d.HostKeyFingerprint)
	require.Equal(t, "k", d.SSHKeyName)
	require.NotNil(t, d.LastCheckOK)
	require.True(t, *d.LastCheckOK)
	require.NotEmpty(t, f.git.seen[0].PrivateKey, "probe receives vault key material")
	require.Equal(t, int64(1), f.auditCount(t, "credentials.git_repo.create"))

	_, err = f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/x.git", AuthType: "none"})
	requireBiz(t, err, apperr.CodeConflict, "credentials.git_repo.name_taken")
}

func TestUpdate_EmptyTokenKeepsStored(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/o/r.git", AuthType: "token", Username: "bot", Token: "s3cret"})
	require.NoError(t, err)
	require.True(t, d.HasToken)
	var before models.CredentialGitRepo
	require.NoError(t, f.db.First(&before, d.ID).Error)

	d2, err := f.svc.Update(t.Context(), 0, "", "", d.ID, gitrepo.UpdateRequest{Description: sptr("hi"), Token: sptr("")})
	require.NoError(t, err)
	require.Equal(t, "hi", d2.Description)
	require.True(t, d2.HasToken)
	var after models.CredentialGitRepo
	require.NoError(t, f.db.First(&after, d.ID).Error)
	require.Equal(t, before.TokenEnc, after.TokenEnc)
	require.Equal(t, int64(1), f.auditCount(t, "credentials.git_repo.update"))

	// Switching to token auth from none requires a token.
	n, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "n", URL: "https://example.com/n.git", AuthType: "none"})
	require.NoError(t, err)
	_, err = f.svc.Update(t.Context(), 0, "", "", n.ID, gitrepo.UpdateRequest{AuthType: sptr("token")})
	requireBiz(t, err, apperr.CodeValidation, "credentials.git_repo.token_required")
}

func TestUpdate_URLChangeRepinsFromProbe(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)
	require.NotEmpty(t, d.HostKeyFingerprint)
	d2, err := f.svc.Update(t.Context(), 0, "", "", d.ID, gitrepo.UpdateRequest{URL: sptr("git@b.example.com:o/r.git")})
	require.NoError(t, err)
	require.Equal(t, "SHA256:first", d2.HostKeyFingerprint, "re-pinned from the update probe")
	require.True(t, *d2.LastCheckOK)
	var ev models.AuditLog
	require.NoError(t, f.db.Where("action = ?", "credentials.git_repo.update").First(&ev).Error)
	require.Contains(t, string(ev.Payload), "host_key_fingerprint")
}

func TestGet_NeverReturnsToken(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/o/r.git", AuthType: "token", Token: "s3cret-token"})
	require.NoError(t, err)
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.True(t, got.HasToken)
	b, err := jsonOf(got)
	require.NoError(t, err)
	require.NotContains(t, b, "s3cret-token")
	list, err := f.svc.List(t.Context(), gitrepo.ListQuery{})
	require.NoError(t, err)
	b, _ = jsonOf(list)
	require.NotContains(t, b, "s3cret-token")
	require.EqualValues(t, 1, list.Total)
}

// fakeInUse records counter calls; live is what CountLiveByRepoID returns.
type fakeInUse struct {
	live     int64
	detached []uint64
	inTx     bool
}

func (c *fakeInUse) CountLiveByRepoID(_ context.Context, tx *gorm.DB, _ uint64) (int64, error) {
	c.inTx = tx != nil
	return c.live, nil
}

func (c *fakeInUse) DetachDeletedByRepoID(_ context.Context, tx *gorm.DB, id uint64) error {
	c.inTx = c.inTx && tx != nil
	c.detached = append(c.detached, id)
	return nil
}

func (f *fixture) createTokenRepo(t *testing.T) *gitrepo.Detail {
	t.Helper()
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/o/r.git", AuthType: "token", Token: "tok"})
	require.NoError(t, err)
	return d
}

func TestDelete_RefusedByLiveApp(t *testing.T) {
	f := newFixture(t)
	d := f.createTokenRepo(t)
	counter := &fakeInUse{live: 2}
	f.svc.SetInUseCounter(counter)

	err := f.svc.Delete(t.Context(), 0, "", "", d.ID)
	requireBiz(t, err, apperr.CodeGitRepoInUse, "credentials.git_repo.in_use")
	require.Empty(t, counter.detached, "refusal must not detach")
	_, err = f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Zero(t, f.auditCount(t, "credentials.git_repo.delete"))
}

func TestDelete_DetachesThenDeletes(t *testing.T) {
	f := newFixture(t)
	d := f.createTokenRepo(t)
	counter := &fakeInUse{}
	f.svc.SetInUseCounter(counter)

	require.NoError(t, f.svc.Delete(t.Context(), 0, "", "", d.ID))
	require.Equal(t, []uint64{d.ID}, counter.detached)
	require.True(t, counter.inTx, "counter calls run inside the delete transaction")
	var n int64
	require.NoError(t, f.db.Model(&models.CredentialGitRepo{}).Where("id = ?", d.ID).Count(&n).Error)
	require.Zero(t, n, "repositories are hard-deleted")
	var ev models.AuditLog
	require.NoError(t, f.db.Where("action = ?", "credentials.git_repo.delete").First(&ev).Error)
	require.Equal(t, "credentials.git_repo", ev.TargetType)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(ev.Payload, &payload))
	require.Equal(t, "r", payload["name"])
	_, err := f.svc.Get(t.Context(), d.ID)
	requireBiz(t, err, apperr.CodeNotFound, "credentials.git_repo.not_found")
}

func TestDelete_NilCounter(t *testing.T) {
	f := newFixture(t)
	d := f.createTokenRepo(t)
	require.NoError(t, f.svc.Delete(t.Context(), 0, "", "", d.ID))
	_, err := f.svc.Get(t.Context(), d.ID)
	requireBiz(t, err, apperr.CodeNotFound, "credentials.git_repo.not_found")
}

func TestTest_RecordsResultAndPinsIfUnset(t *testing.T) {
	f := newFixture(t)
	// Insert directly so no fingerprint is pinned.
	enc, err := f.cipher.Seal([]byte("tok"))
	require.NoError(t, err)
	m := &models.CredentialGitRepo{Name: "r", URL: "https://example.com/o/r.git", AuthType: "token", TokenEnc: enc, Username: "bot"}
	require.NoError(t, f.db.Create(m).Error)

	res, err := f.svc.Test(t.Context(), 0, "", "", m.ID)
	require.NoError(t, err)
	require.True(t, res.OK)
	require.Equal(t, []string{"dev", "main"}, res.Branches)
	require.Equal(t, "tok", string(f.git.seen[0].Token))
	require.Equal(t, "bot", f.git.seen[0].Username)
	got, _ := f.svc.Get(t.Context(), m.ID)
	require.True(t, *got.LastCheckOK)
	require.Equal(t, "SHA256:first", got.HostKeyFingerprint)

	// A different observed key does not overwrite the pin.
	require.NoError(t, f.svc.PinIfUnset(t.Context(), m.ID, "SHA256:other"))
	got, _ = f.svc.Get(t.Context(), m.ID)
	require.Equal(t, "SHA256:first", got.HostKeyFingerprint)

	f.git.err = apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
	res, err = f.svc.Test(t.Context(), 0, "", "", m.ID)
	require.NoError(t, err)
	require.False(t, res.OK)
	require.Equal(t, "git authentication failed", res.Message)
	got, _ = f.svc.Get(t.Context(), m.ID)
	require.False(t, *got.LastCheckOK)
	require.Equal(t, "git authentication failed", got.LastCheckError)

	f.git.err = errors.New("raw dial tcp 10.1.1.1: secret detail")
	_, err = f.svc.Test(t.Context(), 0, "", "", m.ID)
	require.Error(t, err)
	_, isBiz := apperr.AsBiz(err)
	require.False(t, isBiz, "unexpected raw errors are not mapped into results")
}

func TestRetrust_ClearsPinAndAudits(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)
	require.NoError(t, f.svc.Retrust(t.Context(), 0, "", "", d.ID))
	got, _ := f.svc.Get(t.Context(), d.ID)
	require.Empty(t, got.HostKeyFingerprint)
	require.Equal(t, int64(1), f.auditCount(t, "credentials.git_repo.retrust"))
}

func TestProbe_UsesStoredTokenOnlyForSavedURL(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/o/r.git", AuthType: "token", Token: "tok"})
	require.NoError(t, err)
	calls := f.git.calls
	res, err := f.svc.Probe(t.Context(), 0, gitrepo.ProbeRequest{RepoID: &d.ID, URL: "https://example.com/o/r.git", AuthType: "token"})
	require.NoError(t, err)
	require.True(t, res.OK)
	require.Equal(t, "tok", string(f.git.seen[calls].Token))
	_, err = f.svc.Probe(t.Context(), 0, gitrepo.ProbeRequest{RepoID: &d.ID, URL: "https://evil.example.com/o/r.git", AuthType: "token"})
	requireBiz(t, err, apperr.CodeValidation, "credentials.git_repo.stored_secret_url_changed")
}

func TestBranchesAndComposeDirs(t *testing.T) {
	f := newFixture(t)
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "https://example.com/o/r.git", AuthType: "none"})
	require.NoError(t, err)
	b, err := f.svc.Branches(t.Context(), 0, d.ID)
	require.NoError(t, err)
	require.Equal(t, "main", b.DefaultBranch)
	dirs, err := f.svc.ComposeDirs(t.Context(), 0, d.ID, "main")
	require.NoError(t, err)
	require.Equal(t, []string{"app"}, dirs.Dirs)
}

func TestComposeDirs_PinsObservedHostKeyAfterRetrust(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)
	require.NoError(t, f.svc.Retrust(t.Context(), 0, "", "", d.ID))
	f.git.fingerprint = "SHA256:rotated"
	_, err = f.svc.ComposeDirs(t.Context(), 0, d.ID, "main")
	require.NoError(t, err)
	got, err := f.svc.Get(t.Context(), d.ID)
	require.NoError(t, err)
	require.Equal(t, "SHA256:rotated", got.HostKeyFingerprint, "the checkout pins the observed key")
}

func TestUpdate_ProbesAndFailsClosed(t *testing.T) {
	f := newFixture(t)
	key := f.createKey(t, "k")
	d, err := f.svc.Create(t.Context(), 0, "", "", gitrepo.CreateRequest{Name: "r", URL: "git@a.example.com:o/r.git", AuthType: "ssh_key", SSHKeyID: uptr(key.ID)})
	require.NoError(t, err)
	calls := f.git.calls

	f.git.err = apperr.New(apperr.CodeGitUnreachable, "credentials.git_repo.unreachable", "git repository is unreachable")
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, gitrepo.UpdateRequest{URL: sptr("git@b.example.com:o/r.git")})
	requireBiz(t, err, apperr.CodeGitUnreachable, "credentials.git_repo.unreachable")
	require.Equal(t, calls+1, f.git.calls)
	got, _ := f.svc.Get(t.Context(), d.ID)
	require.Equal(t, "git@a.example.com:o/r.git", got.URL)
	require.Equal(t, "SHA256:first", got.HostKeyFingerprint)

	f.git.err = nil
	f.git.fingerprint = "SHA256:second"
	got, err = f.svc.Update(t.Context(), 0, "", "", d.ID, gitrepo.UpdateRequest{URL: sptr("git@b.example.com:o/r.git")})
	require.NoError(t, err)
	require.Equal(t, "git@b.example.com:o/r.git", got.URL)
	require.Equal(t, "SHA256:second", got.HostKeyFingerprint)
	require.True(t, *got.LastCheckOK)
	require.Nil(t, f.git.seen[len(f.git.seen)-1].PinnedHostKey, "changed URL must not use the old pin")

	// Non-connection edits do not probe.
	calls = f.git.calls
	_, err = f.svc.Update(t.Context(), 0, "", "", d.ID, gitrepo.UpdateRequest{Description: sptr("x")})
	require.NoError(t, err)
	require.Equal(t, calls, f.git.calls)
}

func uintToString(v uint64) string { return strconv.FormatUint(v, 10) }
