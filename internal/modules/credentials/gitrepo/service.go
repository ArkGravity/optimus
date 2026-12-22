package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/gitsrc"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials/sshkey"
	"github.com/ArkGravity/optimus/internal/modules/docker/composefs"
)

const (
	maxURLLen      = 512
	composeDirsMax = 500
)

// LsRemoteFunc and CheckoutFunc abstract the Git transport; production uses
// gitsrc.LsRemote and gitsrc.Checkout.
type (
	LsRemoteFunc func(ctx context.Context, url string, a gitsrc.Auth) (*gitsrc.Remote, map[string]string, error)
	CheckoutFunc func(ctx context.Context, url, branch, sha string, a gitsrc.Auth) (*gitsrc.Tree, error)
)

// Cipher is the shared vault cipher used for the write-only token.
type Cipher interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(ciphertext []byte) ([]byte, error)
}

// SSHKeyConsumer decrypts an SSH key credential and audits the consumption;
// production uses *sshkey.Service. actor nil means a system caller whose
// purpose starts with "system:".
type SSHKeyConsumer interface {
	Consume(ctx context.Context, actor *uint64, id uint64, purpose string) (*sshkey.ConsumeRecord, error)
}

// InUseCounter is implemented by features that reference repositories.
// Both methods run inside the repository delete transaction.
type InUseCounter interface {
	CountLiveByRepoID(ctx context.Context, tx *gorm.DB, repoID uint64) (int64, error)
	DetachDeletedByRepoID(ctx context.Context, tx *gorm.DB, repoID uint64) error
}

type Service struct {
	repo     *Repo
	cipher   Cipher
	keys     SSHKeyConsumer
	inUse    InUseCounter
	ls       LsRemoteFunc
	checkout CheckoutFunc
	audit    *audit.Recorder
}

func NewService(repo *Repo, cipher Cipher, keys SSHKeyConsumer, rec *audit.Recorder) *Service {
	return &Service{repo: repo, cipher: cipher, keys: keys, ls: gitsrc.LsRemote, checkout: gitsrc.Checkout, audit: rec}
}

// SetInUseCounter registers the consumer reference check used by Delete.
// Without one, deletion assumes no references.
func (s *Service) SetInUseCounter(c InUseCounter) { s.inUse = c }

// SetGit replaces the Git transport; intended for tests.
func (s *Service) SetGit(ls LsRemoteFunc, co CheckoutFunc) {
	if ls != nil {
		s.ls = ls
	}
	if co != nil {
		s.checkout = co
	}
}

func (s *Service) Repo() *Repo { return s.repo }

// --- queries ---------------------------------------------------------------

func (s *Service) List(ctx context.Context, q ListQuery) (*ListResponse, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 200 {
		q.PageSize = 20
	}
	rows, total, err := s.repo.List(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(rows))
	for i := range rows {
		out = append(out, toSummary(&rows[i]))
	}
	return &ListResponse{Items: out, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

func (s *Service) Get(ctx context.Context, id uint64) (*Detail, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	d := toSummary(m)
	return &d, nil
}

// Load returns the stored row (including the sealed token) for in-process
// callers such as the compose application service.
func (s *Service) Load(ctx context.Context, id uint64) (*models.CredentialGitRepo, error) {
	return s.load(ctx, id)
}

// --- mutations -------------------------------------------------------------

// Create probes the remote first and fails closed: an unreachable or
// unauthorized repository is never saved. The pinned host key is the one the
// probe observed, never a client-supplied value.
func (s *Service) Create(ctx context.Context, actorID uint64, ip, ua string, req CreateRequest) (*Detail, error) {
	m := &models.CredentialGitRepo{
		Name:        strings.TrimSpace(req.Name),
		Description: req.Description,
		URL:         strings.TrimSpace(req.URL),
		AuthType:    req.AuthType,
		Username:    strings.TrimSpace(req.Username),
	}
	if m.Name == "" {
		return nil, validation("credentials.git_repo.name_required", "name is required")
	}
	proto, err := validateURL(m.URL)
	if err != nil {
		return nil, err
	}
	if err := checkScheme(proto, m.AuthType); err != nil {
		return nil, err
	}
	switch m.AuthType {
	case gitsrc.AuthSSHKey:
		if req.Token != "" {
			return nil, validation("credentials.git_repo.token_not_allowed", "token is only accepted for token authentication")
		}
		key, err := s.sshKeyMeta(ctx, req.SSHKeyID)
		if err != nil {
			return nil, err
		}
		m.SSHKeyID = &key.ID
		m.Username = ""
	case gitsrc.AuthToken:
		if req.SSHKeyID != nil {
			return nil, validation("credentials.git_repo.ssh_key_not_allowed", "ssh_key_id is only accepted for SSH key authentication")
		}
		if req.Token == "" {
			return nil, validation("credentials.git_repo.token_required", "token is required for token authentication")
		}
		enc, err := s.seal(req.Token)
		if err != nil {
			return nil, err
		}
		m.TokenEnc = enc
	default:
		if req.SSHKeyID != nil || req.Token != "" {
			return nil, validation("credentials.git_repo.credentials_not_allowed", "credentials are not accepted without authentication")
		}
		m.Username = ""
	}
	if err := s.ensureNameFree(ctx, m.Name); err != nil {
		return nil, err
	}

	rem, err := s.lsRemote(ctx, actorID, m, "docker.compose.git.create")
	if err != nil {
		return nil, err
	}
	if rem.HostKeyFingerprint != "" {
		fp := rem.HostKeyFingerprint
		m.HostKeyFingerprint = &fp
	}
	now := time.Now()
	ok := true
	m.LastCheckedAt, m.LastCheckOK = &now, &ok
	m.CreatedByUserID = ptrIfNonZero(actorID)
	if err := s.repo.Create(ctx, m); err != nil {
		return nil, err
	}
	s.writeAudit(ctx, actorID, "credentials.git_repo.create", m.ID, ip, ua, map[string]any{
		"name":       m.Name,
		"url":        m.URL,
		"auth_type":  m.AuthType,
		"ssh_key_id": m.SSHKeyID,
	})
	return s.Get(ctx, m.ID)
}

func (s *Service) Update(ctx context.Context, actorID uint64, ip, ua string, id uint64, req UpdateRequest) (*Detail, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	final := *m
	fields := map[string]any{}
	var changed []string
	set := func(column string, value any) {
		fields[column] = value
		changed = append(changed, column)
	}

	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" {
			return nil, validation("credentials.git_repo.name_required", "name is required")
		}
		if n != m.Name {
			final.Name = n
			set("name", n)
		}
	}
	if req.Description != nil && *req.Description != m.Description {
		set("description", *req.Description)
	}
	urlChanged := false
	if req.URL != nil {
		if u := strings.TrimSpace(*req.URL); u != m.URL {
			final.URL = u
			urlChanged = true
			set("url", u)
		}
	}
	proto, err := validateURL(final.URL)
	if err != nil {
		return nil, err
	}
	if req.AuthType != nil {
		final.AuthType = *req.AuthType
	}
	if err := checkScheme(proto, final.AuthType); err != nil {
		return nil, err
	}
	newToken := ""
	if req.Token != nil {
		newToken = *req.Token
	}
	username := m.Username
	if req.Username != nil {
		username = strings.TrimSpace(*req.Username)
	}
	rotated := false
	switch final.AuthType {
	case gitsrc.AuthSSHKey:
		if newToken != "" {
			return nil, validation("credentials.git_repo.token_not_allowed", "token is only accepted for token authentication")
		}
		keyID := m.SSHKeyID
		if req.SSHKeyID != nil {
			keyID = req.SSHKeyID
		}
		key, err := s.sshKeyMeta(ctx, keyID)
		if err != nil {
			return nil, err
		}
		if m.SSHKeyID == nil || *m.SSHKeyID != key.ID {
			set("ssh_key_id", key.ID)
		}
		if len(m.TokenEnc) > 0 {
			set("token_enc", nil)
		}
		final.SSHKeyID, final.TokenEnc = &key.ID, nil
		username = ""
	case gitsrc.AuthToken:
		if req.SSHKeyID != nil {
			return nil, validation("credentials.git_repo.ssh_key_not_allowed", "ssh_key_id is only accepted for SSH key authentication")
		}
		if newToken == "" && len(m.TokenEnc) == 0 {
			return nil, validation("credentials.git_repo.token_required", "token is required for token authentication")
		}
		if newToken != "" {
			enc, err := s.seal(newToken)
			if err != nil {
				return nil, err
			}
			set("token_enc", enc)
			final.TokenEnc = enc
			rotated = true
		}
		if m.SSHKeyID != nil {
			set("ssh_key_id", nil)
		}
		final.SSHKeyID = nil
	default:
		if req.SSHKeyID != nil || newToken != "" {
			return nil, validation("credentials.git_repo.credentials_not_allowed", "credentials are not accepted without authentication")
		}
		if m.SSHKeyID != nil {
			set("ssh_key_id", nil)
		}
		if len(m.TokenEnc) > 0 {
			set("token_enc", nil)
		}
		final.SSHKeyID, final.TokenEnc = nil, nil
		username = ""
	}
	final.Username = username
	if final.AuthType != m.AuthType {
		set("auth_type", final.AuthType)
	}
	if username != m.Username {
		set("username", username)
	}
	if final.Name != m.Name {
		if err := s.ensureNameFree(ctx, final.Name); err != nil {
			return nil, err
		}
	}
	if len(fields) == 0 {
		return s.Get(ctx, id)
	}
	if connectionChanged(fields) {
		// Fail closed: the new endpoint/credentials must reach the remote
		// before anything is saved. A changed URL may present a different host
		// key, so it is probed unpinned and the observed key is stored.
		final.HostKeyFingerprint = m.HostKeyFingerprint
		if urlChanged {
			final.HostKeyFingerprint = nil
		}
		rem, err := s.lsRemote(ctx, actorID, &final, "docker.compose.git.update")
		if err != nil {
			return nil, err
		}
		fields["last_checked_at"] = time.Now()
		fields["last_check_ok"] = true
		fields["last_check_error"] = ""
		if urlChanged {
			var fp any
			if rem.HostKeyFingerprint != "" {
				fp = rem.HostKeyFingerprint
			}
			fields["host_key_fingerprint"] = fp
			if fp != nil || m.HostKeyFingerprint != nil {
				changed = append(changed, "host_key_fingerprint")
			}
		}
	}
	if err := s.repo.Update(ctx, id, fields); err != nil {
		return nil, err
	}
	for i, c := range changed {
		if c == "token_enc" {
			changed[i] = "token"
		}
	}
	s.writeAudit(ctx, actorID, "credentials.git_repo.update", id, ip, ua, map[string]any{
		"name":           final.Name,
		"changed_fields": changed,
		"secret_rotated": rotated,
	})
	return s.Get(ctx, id)
}

// Delete refuses while live consumers reference the repository, detaches
// references from soft-deleted consumer rows and hard-deletes the row with its
// audit event in one transaction.
func (s *Service) Delete(ctx context.Context, actorID uint64, ip, ua string, id uint64) error {
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		m, err := s.repo.GetForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if s.inUse != nil {
			n, err := s.inUse.CountLiveByRepoID(ctx, tx, id)
			if err != nil {
				return err
			}
			if n > 0 {
				return apperr.New(apperr.CodeGitRepoInUse, "credentials.git_repo.in_use",
					fmt.Sprintf("Git repository is referenced by %d resource(s)", n))
			}
			if err := s.inUse.DetachDeletedByRepoID(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := s.repo.DeleteTx(ctx, tx, id); err != nil {
			return err
		}
		if s.audit != nil {
			return s.audit.WithTx(tx).Record(ctx, audit.Event{
				UserID: ptrIfNonZero(actorID), Action: "credentials.git_repo.delete",
				TargetType: "credentials.git_repo", TargetID: strconv.FormatUint(id, 10),
				Payload: map[string]any{"name": m.Name}, IP: ip, UserAgent: ua,
			})
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return notFound()
	}
	return err
}

// Probe checks submitted parameters without writing rows. Remote failures are
// reported in the result with a fixed safe message.
func (s *Service) Probe(ctx context.Context, actorID uint64, req ProbeRequest) (*TestResult, error) {
	m := &models.CredentialGitRepo{
		URL:      strings.TrimSpace(req.URL),
		AuthType: req.AuthType,
		Username: strings.TrimSpace(req.Username),
	}
	proto, err := validateURL(m.URL)
	if err != nil {
		return nil, err
	}
	if err := checkScheme(proto, m.AuthType); err != nil {
		return nil, err
	}
	switch m.AuthType {
	case gitsrc.AuthSSHKey:
		if req.Token != "" {
			return nil, validation("credentials.git_repo.token_not_allowed", "token is only accepted for token authentication")
		}
		key, err := s.sshKeyMeta(ctx, req.SSHKeyID)
		if err != nil {
			return nil, err
		}
		m.SSHKeyID = &key.ID
		m.Username = ""
		if req.RepoID != nil {
			existing, err := s.load(ctx, *req.RepoID)
			if err != nil {
				return nil, err
			}
			if existing.URL == m.URL {
				m.HostKeyFingerprint = existing.HostKeyFingerprint
			}
		}
	case gitsrc.AuthToken:
		if req.SSHKeyID != nil {
			return nil, validation("credentials.git_repo.ssh_key_not_allowed", "ssh_key_id is only accepted for SSH key authentication")
		}
		switch {
		case req.Token != "":
			enc, err := s.seal(req.Token)
			if err != nil {
				return nil, err
			}
			m.TokenEnc = enc
		case req.RepoID != nil:
			existing, err := s.load(ctx, *req.RepoID)
			if err != nil {
				return nil, err
			}
			if existing.AuthType != gitsrc.AuthToken || len(existing.TokenEnc) == 0 {
				return nil, validation("credentials.git_repo.token_required", "token is required for token authentication")
			}
			// Stored secrets may only go to the saved URL.
			if existing.URL != m.URL {
				return nil, validation("credentials.git_repo.stored_secret_url_changed", "URL changed; resubmit the token to probe the new URL")
			}
			m.TokenEnc = existing.TokenEnc
		default:
			return nil, validation("credentials.git_repo.token_required", "token is required for token authentication")
		}
	default:
		if req.SSHKeyID != nil || req.Token != "" {
			return nil, validation("credentials.git_repo.credentials_not_allowed", "credentials are not accepted without authentication")
		}
		m.Username = ""
	}
	res := &TestResult{}
	rem, err := s.lsRemote(ctx, actorID, m, "docker.compose.git.probe")
	res.CheckedAt = time.Now()
	if err != nil {
		be, ok := apperr.AsBiz(err)
		if !ok {
			return nil, err
		}
		res.Message = be.Message
		return res, nil
	}
	fillResult(res, rem)
	return res, nil
}

// Test checks the saved repository and records the outcome. A first
// successful SSH contact pins the observed host key.
func (s *Service) Test(ctx context.Context, actorID uint64, ip, ua string, id uint64) (*TestResult, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	res := &TestResult{}
	rem, err := s.lsRemote(ctx, actorID, m, "docker.compose.git.test")
	if err != nil {
		be, ok := apperr.AsBiz(err)
		if !ok {
			return nil, err
		}
		res.Message = be.Message
	} else {
		fillResult(res, rem)
	}
	res.CheckedAt = time.Now()
	// Persist even when the probe consumed the request deadline.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.repo.UpdateCheck(persistCtx, id, res.OK, res.Message, res.CheckedAt); err != nil {
		return nil, err
	}
	if res.OK && res.HostKeyFingerprint != "" {
		if err := s.PinIfUnset(persistCtx, id, res.HostKeyFingerprint); err != nil {
			return nil, err
		}
	}
	s.writeAudit(persistCtx, actorID, "credentials.git_repo.test", id, ip, ua, map[string]any{
		"name": m.Name, "ok": res.OK, "error": res.Message,
	})
	return res, nil
}

// Retrust clears the pinned host key so the next successful SSH contact pins
// whatever key the server presents.
func (s *Service) Retrust(ctx context.Context, actorID uint64, ip, ua string, id uint64) error {
	m, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if err := s.repo.ClearHostKey(ctx, id); err != nil {
		return err
	}
	s.writeAudit(ctx, actorID, "credentials.git_repo.retrust", id, ip, ua, map[string]any{
		"name":                 m.Name,
		"previous_fingerprint": m.HostKeyFingerprint,
	})
	return nil
}

// PinIfUnset stores fp only while no fingerprint is pinned, so concurrent
// first contacts cannot overwrite each other.
func (s *Service) PinIfUnset(ctx context.Context, id uint64, fp string) error {
	if fp == "" {
		return nil
	}
	return s.repo.PinHostKey(ctx, id, fp)
}

// Branches lists the advertised branches of a saved repository.
func (s *Service) Branches(ctx context.Context, actorID, id uint64) (*BranchesResult, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	rem, err := s.lsRemote(ctx, actorID, m, "docker.compose.git.branches")
	if err != nil {
		return nil, err
	}
	if err := s.PinObserved(ctx, m, rem.HostKeyFingerprint); err != nil {
		return nil, err
	}
	branches := rem.Branches
	if branches == nil {
		branches = []string{}
	}
	return &BranchesResult{Branches: branches, DefaultBranch: rem.DefaultBranch}, nil
}

// ComposeDirs checks out the branch head and lists directories that contain a
// Compose file.
func (s *Service) ComposeDirs(ctx context.Context, actorID, id uint64, branch string) (*ComposeDirsResult, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil, validation("credentials.git_repo.branch_required", "branch is required")
	}
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	a, err := s.Auth(ctx, actorID, m, "docker.compose.git.dirs")
	if err != nil {
		return nil, err
	}
	defer a.Wipe()
	tree, err := s.checkout(ctx, m.URL, branch, "", a)
	if err != nil {
		return nil, err
	}
	if err := s.PinObserved(ctx, m, tree.HostKeyFingerprint); err != nil {
		return nil, err
	}
	dirs, err := composefs.ComposeDirs(tree.FS, composeDirsMax)
	if err != nil {
		return nil, err
	}
	if dirs == nil {
		dirs = []string{}
	}
	return &ComposeDirsResult{Branch: branch, Dirs: dirs}, nil
}

// Auth builds the Git credential material for r. The caller must Wipe it.
func (s *Service) Auth(ctx context.Context, actorID uint64, r *models.CredentialGitRepo, purpose string) (gitsrc.Auth, error) {
	a := gitsrc.Auth{Kind: r.AuthType, Username: r.Username, PinnedHostKey: r.HostKeyFingerprint}
	actor := ptrIfNonZero(actorID)
	if actor == nil {
		purpose = "system:" + purpose
	}
	switch r.AuthType {
	case gitsrc.AuthSSHKey:
		if r.SSHKeyID == nil {
			return gitsrc.Auth{}, authInvalid()
		}
		key, err := s.keys.Consume(ctx, actor, *r.SSHKeyID, purpose)
		if err != nil {
			return gitsrc.Auth{}, err
		}
		a.PrivateKey, a.Passphrase = key.PrivateKey, key.Passphrase
	case gitsrc.AuthToken:
		tok, err := s.cipher.Open(r.TokenEnc)
		if err != nil || len(tok) == 0 {
			return gitsrc.Auth{}, authInvalid()
		}
		a.Token = tok
	case gitsrc.AuthNone:
		return a, nil
	default:
		return gitsrc.Auth{}, authInvalid()
	}
	// Saved repositories record each use of their credential; unsaved probes
	// have no row to attribute.
	if r.ID != 0 {
		s.writeAuditActor(ctx, actor, "credentials.consume", r.ID, map[string]any{
			"name": r.Name, "purpose": purpose,
		})
	}
	return a, nil
}

// --- helpers ---------------------------------------------------------------

func (s *Service) lsRemote(ctx context.Context, actorID uint64, m *models.CredentialGitRepo, purpose string) (*gitsrc.Remote, error) {
	a, err := s.Auth(ctx, actorID, m, purpose)
	if err != nil {
		return nil, err
	}
	defer a.Wipe()
	rem, _, err := s.ls(ctx, m.URL, a)
	if err != nil {
		return nil, err
	}
	return rem, nil
}

// PinObserved pins fp (trust on first use) when the repository has no pinned
// host key yet.
func (s *Service) PinObserved(ctx context.Context, m *models.CredentialGitRepo, fp string) error {
	if fp == "" || (m.HostKeyFingerprint != nil && *m.HostKeyFingerprint != "") {
		return nil
	}
	return s.PinIfUnset(ctx, m.ID, fp)
}

func fillResult(res *TestResult, rem *gitsrc.Remote) {
	res.OK = true
	res.Branches = rem.Branches
	res.DefaultBranch = rem.DefaultBranch
	res.HostKeyFingerprint = rem.HostKeyFingerprint
}

func (s *Service) load(ctx context.Context, id uint64) (*models.CredentialGitRepo, error) {
	m, err := s.repo.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound()
	}
	return m, err
}

func (s *Service) sshKeyMeta(ctx context.Context, id *uint64) (*models.CredentialSSHKey, error) {
	if id == nil || *id == 0 {
		return nil, validation("credentials.git_repo.ssh_key_required", "ssh_key_id is required for SSH key authentication")
	}
	key, err := s.repo.SSHKeyMeta(ctx, *id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperr.New(apperr.CodeNotFound, "credentials.not_found", "credential not found")
	}
	return key, err
}

func (s *Service) ensureNameFree(ctx context.Context, name string) error {
	_, err := s.repo.FindByName(ctx, name)
	switch {
	case err == nil:
		return apperr.New(apperr.CodeConflict, "credentials.git_repo.name_taken", "Git repository name already exists")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil
	default:
		return err
	}
}

func (s *Service) seal(token string) ([]byte, error) {
	enc, err := s.cipher.Seal([]byte(token))
	if err != nil {
		return nil, apperr.New(apperr.CodeInternal, "credentials.crypto_seal_failed", "seal failed")
	}
	return enc, nil
}

// writeAuditActor records a consumption without request metadata; best effort.
func (s *Service) writeAuditActor(ctx context.Context, actor *uint64, action string, id uint64, payload map[string]any) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, audit.Event{
		UserID: actor, Action: action, TargetType: "credentials.git_repo",
		TargetID: strconv.FormatUint(id, 10), Payload: payload,
	})
}

func (s *Service) writeAudit(ctx context.Context, actorID uint64, action string, id uint64, ip, ua string, payload map[string]any) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, audit.Event{
		UserID:     ptrIfNonZero(actorID),
		Action:     action,
		TargetType: "credentials.git_repo",
		TargetID:   strconv.FormatUint(id, 10),
		Payload:    payload,
		IP:         ip,
		UserAgent:  ua,
	})
}

// validateURL accepts only https and ssh (including scp-like) URLs of at most
// 512 characters with no embedded password, and returns the protocol.
func validateURL(raw string) (string, error) {
	if len(raw) > maxURLLen {
		return "", validation("credentials.git_repo.url_too_long", "URL must be at most 512 characters")
	}
	if hasEmbeddedSecret(raw) {
		return "", validation("credentials.git_repo.url_credentials_not_allowed", "URL must not embed credentials; use token or SSH key authentication")
	}
	proto, err := gitsrc.ValidateURL(raw)
	if err != nil {
		return "", err
	}
	return proto, nil
}

// hasEmbeddedSecret reports URL userinfo that could carry a secret: any
// userinfo on a scheme URL other than a plain ssh:// user, and a scp-like
// user part containing ':'. A bare "user@" SSH user is allowed.
func hasEmbeddedSecret(raw string) bool {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.User == nil {
			return false
		}
		if strings.EqualFold(u.Scheme, "ssh") {
			_, has := u.User.Password()
			return has
		}
		return true
	}
	if at := strings.Index(raw, "@"); at >= 0 {
		return strings.Contains(raw[:at], ":")
	}
	return false
}

// checkScheme enforces that SSH URLs use an SSH key and HTTPS URLs use none
// or a token.
func checkScheme(proto, authType string) error {
	ok := false
	switch proto {
	case "ssh":
		ok = authType == gitsrc.AuthSSHKey
	case "https":
		ok = authType == gitsrc.AuthNone || authType == gitsrc.AuthToken
	}
	if !ok {
		return validation("credentials.git_repo.auth_scheme_mismatch", "authentication type does not match the URL scheme")
	}
	return nil
}

func connectionChanged(fields map[string]any) bool {
	for _, c := range []string{"url", "auth_type", "ssh_key_id", "username", "token_enc"} {
		if _, ok := fields[c]; ok {
			return true
		}
	}
	return false
}

func validation(key, msg string) error { return apperr.New(apperr.CodeValidation, key, msg) }

func notFound() error {
	return apperr.New(apperr.CodeNotFound, "credentials.git_repo.not_found", "Git repository not found")
}

func authInvalid() error {
	return apperr.New(apperr.CodeGitAuthFailed, "credentials.git_repo.auth_failed", "git authentication failed")
}

func ptrIfNonZero(v uint64) *uint64 {
	if v == 0 {
		return nil
	}
	return &v
}

func toSummary(m *models.CredentialGitRepo) Summary {
	out := Summary{
		ID:             m.ID,
		Name:           m.Name,
		Description:    m.Description,
		URL:            m.URL,
		AuthType:       m.AuthType,
		SSHKeyID:       m.SSHKeyID,
		Username:       m.Username,
		HasToken:       len(m.TokenEnc) > 0,
		LastCheckedAt:  m.LastCheckedAt,
		LastCheckOK:    m.LastCheckOK,
		LastCheckError: m.LastCheckError,
		CreatedAt:      m.CreatedAt,
		UpdatedAt:      m.UpdatedAt,
	}
	if m.SSHKey != nil {
		out.SSHKeyName = m.SSHKey.Name
	}
	if m.HostKeyFingerprint != nil {
		out.HostKeyFingerprint = *m.HostKeyFingerprint
	}
	return out
}
