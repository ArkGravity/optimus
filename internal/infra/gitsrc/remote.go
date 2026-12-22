package gitsrc

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/storage/memory"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

// Remote describes a repository's advertised branches.
type Remote struct {
	Branches           []string
	DefaultBranch      string
	HostKeyFingerprint string
}

func refNotFound() *apperr.BizError {
	return apperr.New(apperr.CodeGitRefNotFound, "credentials.git_repo.ref_not_found", "git branch or revision not found")
}

// LsRemote lists the branches of a repository without cloning it.
func LsRemote(ctx context.Context, url string, a Auth) (*Remote, map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, compose.GitTimeout)
	defer cancel()
	observed := &hostKeyObserver{}
	auth, err := buildAuth(ctx, url, a, observed)
	if err != nil {
		return nil, nil, err
	}
	rem := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{Name: "origin", URLs: []string{url}})
	refs, err := runCtx(ctx, func() ([]*plumbing.Reference, error) {
		return rem.ListContext(ctx, &git.ListOptions{Auth: auth})
	})
	if err != nil {
		return nil, nil, mapErr(err)
	}
	shas := map[string]string{}
	var headHash plumbing.Hash
	var headTarget string
	for _, r := range refs {
		switch {
		case r.Name() == plumbing.HEAD:
			if r.Type() == plumbing.SymbolicReference {
				headTarget = r.Target().Short()
			} else {
				headHash = r.Hash()
			}
		case r.Name().IsBranch():
			shas[r.Name().Short()] = r.Hash().String()
		}
	}
	out := &Remote{HostKeyFingerprint: observed.get()}
	for b := range shas {
		out.Branches = append(out.Branches, b)
	}
	sort.Strings(out.Branches)
	switch {
	case headTarget != "":
		out.DefaultBranch = headTarget
	case !headHash.IsZero():
		for _, c := range append([]string{"main", "master"}, out.Branches...) {
			if shas[c] == headHash.String() {
				out.DefaultBranch = c
				break
			}
		}
	}
	return out, shas, nil
}

// Tree is one commit checked out in memory.
type Tree struct {
	FS  billy.Filesystem
	SHA string
	// Time is the commit's committer time; Pack stamps it on delivered files.
	Time time.Time
	// HostKeyFingerprint is the SSH host key the server presented; empty for
	// HTTPS. Callers pin it (trust on first use) after a successful checkout.
	HostKeyFingerprint string
}

// Checkout clones one branch into memory and returns its worktree, the
// resolved commit and the observed SSH host key. An empty sha means the
// branch head (shallow clone).
func Checkout(ctx context.Context, url, branch, sha string, a Auth) (*Tree, error) {
	ctx, cancel := context.WithTimeout(ctx, compose.GitTimeout)
	defer cancel()
	if branch == "" {
		return nil, refNotFound()
	}
	observed := &hostKeyObserver{}
	auth, err := buildAuth(ctx, url, a, observed)
	if err != nil {
		return nil, err
	}
	type cloned struct {
		fs   billy.Filesystem
		repo *git.Repository
	}
	clone := func(depth int) (cloned, error) {
		opts := &git.CloneOptions{
			URL:           url,
			Auth:          auth,
			ReferenceName: plumbing.NewBranchReferenceName(branch),
			SingleBranch:  true,
			Tags:          git.NoTags,
			Depth:         depth,
		}
		return runCtx(ctx, func() (cloned, error) {
			fs := memfs.New()
			repo, err := git.CloneContext(ctx, memory.NewStorage(), fs, opts)
			return cloned{fs: fs, repo: repo}, err
		})
	}
	depth := 0
	if sha == "" {
		depth = 1
	}
	c, err := clone(depth)
	if err != nil && depth > 0 && strings.Contains(err.Error(), "unsupported capability: shallow") {
		// Servers without shallow support (and the in-process test server)
		// still serve a full single-branch clone.
		c, err = clone(0)
	}
	if err != nil {
		if errors.Is(err, plumbing.ErrReferenceNotFound) || errors.Is(err, git.NoMatchingRefSpecError{}) ||
			strings.Contains(err.Error(), "couldn't find remote ref") {
			return nil, refNotFound()
		}
		return nil, mapErr(err)
	}
	fs, repo := c.fs, c.repo
	head, err := repo.Head()
	if err != nil {
		return nil, mapErr(err)
	}
	if sha == "" {
		commit, err := repo.CommitObject(head.Hash())
		if err != nil {
			return nil, mapErr(err)
		}
		return &Tree{FS: fs, SHA: head.Hash().String(), Time: commit.Committer.When,
			HostKeyFingerprint: observed.get()}, nil
	}
	if len(sha) != 40 || !plumbing.IsHash(sha) {
		return nil, refNotFound()
	}
	h := plumbing.NewHash(sha)
	commit, err := repo.CommitObject(h)
	if err != nil {
		return nil, refNotFound()
	}
	wt, err := repo.Worktree()
	if err != nil {
		return nil, mapErr(err)
	}
	if err := wt.Checkout(&git.CheckoutOptions{Hash: h, Force: true}); err != nil {
		return nil, mapErr(err)
	}
	return &Tree{FS: fs, SHA: h.String(), Time: commit.Committer.When,
		HostKeyFingerprint: observed.get()}, nil
}
