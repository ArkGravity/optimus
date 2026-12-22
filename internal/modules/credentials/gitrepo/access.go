package gitrepo

import (
	"context"

	"github.com/ArkGravity/optimus/internal/infra/gitsrc"
)

// Meta is the non-secret view of a repository for consumers that show or
// validate a reference.
type Meta struct {
	ID   uint64
	Name string
	URL  string
}

// Meta returns the repository's non-secret identity.
func (s *Service) Meta(ctx context.Context, id uint64) (*Meta, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Meta{ID: m.ID, Name: m.Name, URL: m.URL}, nil
}

// Remote lists the repository's advertised branches and head SHAs on behalf
// of a consumer. actorID 0 marks a system caller. Credential material is
// decrypted for this call only, its use is audited with purpose, an observed
// SSH host key is pinned while none is pinned, and a pinned key that does not
// match fails with CodeDockerHostKeyMismatch.
func (s *Service) Remote(ctx context.Context, actorID, id uint64, purpose string) (*gitsrc.Remote, map[string]string, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	a, err := s.Auth(ctx, actorID, m, purpose)
	if err != nil {
		return nil, nil, err
	}
	defer a.Wipe()
	rem, shas, err := s.ls(ctx, m.URL, a)
	if err != nil {
		return nil, nil, err
	}
	if err := s.PinObserved(ctx, m, rem.HostKeyFingerprint); err != nil {
		return nil, nil, err
	}
	return rem, shas, nil
}

// Checkout returns an in-memory tree at the branch head, or at sha when set,
// with the same credential, audit and host key handling as Remote.
func (s *Service) Checkout(ctx context.Context, actorID, id uint64, branch, sha, purpose string) (*gitsrc.Tree, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	a, err := s.Auth(ctx, actorID, m, purpose)
	if err != nil {
		return nil, err
	}
	defer a.Wipe()
	tree, err := s.checkout(ctx, m.URL, branch, sha, a)
	if err != nil {
		return nil, err
	}
	if err := s.PinObserved(ctx, m, tree.HostKeyFingerprint); err != nil {
		return nil, err
	}
	return tree, nil
}
