package gitsrc

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
	"golang.org/x/crypto/ssh"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

func init() {
	// Serve file:// URLs in-process so tests need neither network nor git.
	client.InstallProtocol("file", server.NewClient(server.NewFilesystemLoader(osfs.New(""))))
}

type fixture struct {
	url           string
	first, hd     string
	firstAt, hdAt time.Time
	bareDir       string
}

// newRepo builds a bare repo with two commits on main and a dev branch.
func newRepo(t *testing.T) fixture {
	t.Helper()
	work := t.TempDir()
	r, err := git.PlainInit(work, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, _ := r.Worktree()
	write := func(name, content string, mode os.FileMode) {
		p := filepath.Join(work, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, mode)
		_, _ = wt.Add(name)
	}
	firstAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	hdAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	sig := func(at time.Time) *object.Signature {
		return &object.Signature{Name: "t", Email: "t@example.com", When: at}
	}
	write("compose.yaml", "services: {}\n", 0o644)
	h1, err := wt.Commit("one", &git.CommitOptions{Author: sig(firstAt)})
	if err != nil {
		t.Fatal(err)
	}
	write("app/docker-compose.yml", "services: {}\n", 0o644)
	write("app/run.sh", "#!/bin/sh\n", 0o755)
	h2, err := wt.Commit("two", &git.CommitOptions{Author: sig(firstAt), Committer: sig(hdAt)})
	if err != nil {
		t.Fatal(err)
	}
	// Make sure the default branch is "main" regardless of git defaults.
	if err := r.Storer.SetReference(plumbing.NewHashReference("refs/heads/main", h2)); err != nil {
		t.Fatal(err)
	}
	_ = r.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, "refs/heads/main"))
	_ = r.Storer.SetReference(plumbing.NewHashReference("refs/heads/dev", h2))
	bare := filepath.Join(t.TempDir(), "repo.git")
	br, err := git.PlainClone(bare, true, &git.CloneOptions{URL: filepath.Join(work, ".git")})
	if err != nil {
		t.Fatal(err)
	}
	_ = br.Storer.SetReference(plumbing.NewHashReference("refs/heads/dev", h2))
	return fixture{url: "file://" + bare, first: h1.String(), hd: h2.String(),
		firstAt: firstAt, hdAt: hdAt, bareDir: bare}
}

func TestLsRemote_ListsBranchesAndHead(t *testing.T) {
	f := newRepo(t)
	rem, shas, err := LsRemote(context.Background(), f.url, Auth{Kind: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if rem.DefaultBranch != "main" {
		t.Fatalf("default = %q", rem.DefaultBranch)
	}
	if strings.Join(rem.Branches, ",") != "dev,main" {
		t.Fatalf("branches = %v", rem.Branches)
	}
	if shas["main"] != f.hd {
		t.Fatalf("sha = %v", shas)
	}
}

func TestCheckout_HeadAndOlderSHA(t *testing.T) {
	f := newRepo(t)
	tree, err := Checkout(context.Background(), f.url, "main", "", Auth{Kind: "none"})
	if err != nil {
		t.Fatal(err)
	}
	fs, sha := tree.FS, tree.SHA
	if tree.HostKeyFingerprint != "" {
		t.Fatalf("non-SSH fingerprint = %q", tree.HostKeyFingerprint)
	}
	if sha != f.hd {
		t.Fatalf("sha = %s", sha)
	}
	// The committer time, not the author time, dates the checkout.
	if !tree.Time.Equal(f.hdAt) {
		t.Fatalf("time = %v, want %v", tree.Time, f.hdAt)
	}
	if _, err := fs.Stat("app/docker-compose.yml"); err != nil {
		t.Fatal(err)
	}
	tree, err = Checkout(context.Background(), f.url, "main", f.first, Auth{Kind: "none"})
	if err != nil {
		t.Fatal(err)
	}
	fs, sha = tree.FS, tree.SHA
	if sha != f.first {
		t.Fatalf("sha = %s", sha)
	}
	if !tree.Time.Equal(f.firstAt) {
		t.Fatalf("time = %v, want %v", tree.Time, f.firstAt)
	}
	if _, err := fs.Stat("app"); err == nil {
		t.Fatal("older checkout should not contain app/")
	}
}

func wantCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	be, ok := apperr.AsBiz(err)
	if !ok || be.Code != code {
		t.Fatalf("err = %v, want code %d", err, code)
	}
}

func TestCheckout_UnknownSHA_RefNotFound(t *testing.T) {
	f := newRepo(t)
	_, err := Checkout(context.Background(), f.url, "main", strings.Repeat("ab", 20), Auth{Kind: "none"})
	wantCode(t, err, apperr.CodeDockerGitRefNotFound)
	_, err = Checkout(context.Background(), f.url, "nope", "", Auth{Kind: "none"})
	wantCode(t, err, apperr.CodeDockerGitRefNotFound)
}

func put(t *testing.T, fs billy.Filesystem, name, content string) {
	t.Helper()
	if dir := filepath.Dir(name); dir != "." {
		_ = fs.MkdirAll(dir, 0o755)
	}
	f, err := fs.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(content))
	_ = f.Close()
}

func TestComposeDirs_FindsAllNames(t *testing.T) {
	fs := memfs.New()
	for _, n := range []string{"compose.yaml", "a/compose.yml", "b/docker-compose.yaml", "c/d/docker-compose.yml", "e/readme.md"} {
		put(t, fs, n, "x")
	}
	dirs, err := ComposeDirs(fs, 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dirs, ",") != ".,a,b,c/d" {
		t.Fatalf("dirs = %v", dirs)
	}
	files, err := ComposeFiles(fs, "a")
	if err != nil || len(files) != 1 || files[0].Path != "a/compose.yml" || files[0].Content != "x" {
		t.Fatalf("files = %+v err=%v", files, err)
	}
}

func readTar(t *testing.T, b []byte) map[string]struct {
	body string
	mode int64
} {
	t.Helper()
	out := map[string]struct {
		body string
		mode int64
	}{}
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		out[h.Name] = struct {
			body string
			mode int64
		}{string(body), h.Mode}
	}
}

var packAt = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

func TestPack_StampsEntriesWithCommitTime(t *testing.T) {
	fs := memfs.New()
	put(t, fs, "compose.yaml", "services: {}\n")
	put(t, fs, "conf/a.txt", "a")
	tb, _, err := Pack(fs, packAt, ".", map[string]string{"K": "v"})
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(tb))
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !h.ModTime.Equal(packAt) {
			t.Fatalf("%s mtime = %v, want %v", h.Name, h.ModTime, packAt)
		}
		n++
	}
	if n != 3 {
		t.Fatalf("entries = %d", n)
	}
}

func TestPack_ManifestExcludesEnvAndEnvIs0600(t *testing.T) {
	fs := memfs.New()
	put(t, fs, "app/compose.yaml", "services: {}\n")
	put(t, fs, "app/conf/a.txt", "a")
	put(t, fs, "other/x", "x")
	tb, manifest, err := Pack(fs, packAt, "app", map[string]string{"K": "v"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(manifest, ",") != "compose.yaml,conf/a.txt" {
		t.Fatalf("manifest = %v", manifest)
	}
	got := readTar(t, tb)
	if e, ok := got[".env"]; !ok || e.mode != 0o600 || e.body != "K=v\n" {
		t.Fatalf(".env = %+v", got[".env"])
	}
	if _, ok := got["other/x"]; ok {
		t.Fatal("packed outside dir")
	}
	// No env at all: no .env entry.
	tb, _, err = Pack(fs, packAt, "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readTar(t, tb)[".env"]; ok {
		t.Fatal("unexpected .env")
	}
}

func TestPack_MergesRepoEnvVaultWins(t *testing.T) {
	fs := memfs.New()
	put(t, fs, "compose.yaml", "services: {}\n")
	put(t, fs, ".env", "A=repo\nB=keep\n# note\n")
	tb, manifest, err := Pack(fs, packAt, ".", map[string]string{"A": "vault", "C": "has space"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(manifest, ",") != "compose.yaml" {
		t.Fatalf("manifest = %v", manifest)
	}
	e := readTar(t, tb)[".env"]
	if e.mode != 0o600 {
		t.Fatalf("mode = %o", e.mode)
	}
	if strings.Contains(e.body, "A=repo") || !strings.Contains(e.body, "A=vault\n") ||
		!strings.Contains(e.body, "B=keep\n") || !strings.Contains(e.body, "C='has space'\n") {
		t.Fatalf("env = %q", e.body)
	}
	// Repo .env alone is still written 0600 and not in the manifest.
	tb, _, err = Pack(fs, packAt, ".", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e := readTar(t, tb)[".env"]; e.mode != 0o600 || !strings.Contains(e.body, "B=keep") {
		t.Fatalf("env = %+v", e)
	}
}

func TestPack_RejectsUnsafeEntries(t *testing.T) {
	cases := map[string]func(fs billy.Filesystem){
		"symlink": func(fs billy.Filesystem) { _ = fs.Symlink("/etc/passwd", "link") },
		"-rf":     func(fs billy.Filesystem) { put(t, fs, "-rf", "x") },
		"a b":     func(fs billy.Filesystem) { put(t, fs, "a b", "x") },
		"big":     func(fs billy.Filesystem) { put(t, fs, "big.bin", strings.Repeat("x", 3<<20)) },
		"many": func(fs billy.Filesystem) {
			for i := 0; i < 501; i++ {
				put(t, fs, filepath.Join("d", strings.Repeat("f", 1)+string(rune('a'+i%26))+strings.Repeat("0", i/26)), "x")
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			fs := memfs.New()
			put(t, fs, "compose.yaml", "services: {}\n")
			setup(fs)
			_, _, err := Pack(fs, packAt, ".", nil)
			wantCode(t, err, apperr.CodeDockerComposeInvalid)
		})
	}
	// 500 files total is allowed.
	fs := memfs.New()
	for i := 0; i < 500; i++ {
		put(t, fs, "f"+strings.Repeat("0", i/26)+string(rune('a'+i%26)), "x")
	}
	if _, _, err := Pack(fs, packAt, ".", nil); err != nil {
		t.Fatalf("500 files: %v", err)
	}
}

func TestPack_TotalSizeLimit(t *testing.T) {
	fs := memfs.New()
	for i := 0; i < 6; i++ {
		put(t, fs, "f"+string(rune('a'+i)), strings.Repeat("x", 1900<<10))
	}
	_, _, err := Pack(fs, packAt, ".", nil)
	wantCode(t, err, apperr.CodeDockerComposeInvalid)
}

func TestGitSSH_HostKeyMismatch(t *testing.T) {
	gen := func() ssh.PublicKey {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		k, _ := ssh.NewPublicKey(pub)
		return k
	}
	k1, k2 := gen(), gen()
	observed := &hostKeyObserver{}
	// TOFU: nil and empty pin accept and report.
	if err := hostKeyCallback(nil, observed)("h", nil, k1); err != nil || observed.get() == "" {
		t.Fatalf("tofu: %v %q", err, observed.get())
	}
	empty := ""
	if err := hostKeyCallback(&empty, observed)("h", nil, k1); err != nil {
		t.Fatal(err)
	}
	pin := ssh.FingerprintSHA256(k1)
	if err := hostKeyCallback(&pin, observed)("h", nil, k1); err != nil {
		t.Fatal(err)
	}
	err := hostKeyCallback(&pin, observed)("h", nil, k2)
	if !errors.Is(err, errHostKeyMismatch) {
		t.Fatalf("err = %v", err)
	}
	if observed.get() != ssh.FingerprintSHA256(k2) {
		t.Fatal("observed not updated")
	}
	be := mapErr(err)
	if be.Code != apperr.CodeDockerHostKeyMismatch || be.MessageKey != "docker.git.host_key_mismatch" {
		t.Fatalf("mapped = %+v", be)
	}
}

func TestAuthWipe(t *testing.T) {
	a := Auth{PrivateKey: []byte("k"), Passphrase: []byte("p"), Token: []byte("t")}
	a.Wipe()
	if a.PrivateKey[0] != 0 || a.Passphrase[0] != 0 || a.Token[0] != 0 {
		t.Fatal("not wiped")
	}
}

func init() { allowFileProtocol = true }

func TestClassifyURL(t *testing.T) {
	ok := map[string]string{
		"https://example.com/o/r.git": "https",
		"HTTPS://example.com/o/r.git": "https",
		"ssh://git@example.com/o/r":   "ssh",
		"SSH://git@example.com/r":     "ssh",
		"git@example.com:o/r.git":     "ssh",
		"myhost:org/repo.git":         "ssh",
		"file:///tmp/x.git":           "file",
	}
	for u, want := range ok {
		got, err := classifyURL(u)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", u, got, err, want)
		}
	}
	for _, u := range []string{"http://example.com/r.git", "git://example.com/r.git", "/tmp/repo", "./repo", "relative/path", ""} {
		_, err := classifyURL(u)
		be, isBiz := apperr.AsBiz(err)
		if !isBiz || be.Code != apperr.CodeValidation || be.MessageKey != "docker.git.url_unsupported" {
			t.Errorf("%q err = %v", u, err)
		}
	}
	allowFileProtocol = false
	defer func() { allowFileProtocol = true }()
	if _, err := classifyURL("file:///tmp/x.git"); err == nil {
		t.Error("file must be rejected when not allowed")
	}
}

func TestBuildAuth_NeverAmbient(t *testing.T) {
	obs := &hostKeyObserver{}
	for _, u := range []string{"myhost:org/repo.git", "SSH://git@host/r", "git@host:o/r", "ssh://host/r"} {
		for _, kind := range []string{AuthNone, AuthToken, ""} {
			m, err := buildAuth(context.Background(), u, Auth{Kind: kind, Token: []byte("t")}, obs)
			if m != nil {
				t.Errorf("%q kind=%q returned auth %v", u, kind, m)
			}
			wantCode(t, err, apperr.CodeDockerGitAuthFailed)
		}
	}
	if m, err := buildAuth(context.Background(), "https://h/r", Auth{Kind: AuthNone}, obs); err != nil || m != nil {
		t.Fatalf("https none: %v %v", m, err)
	}
	if m, err := buildAuth(context.Background(), "https://h/r", Auth{Kind: AuthToken, Token: []byte("t")}, obs); err != nil || m == nil {
		t.Fatalf("https token: %v %v", m, err)
	}
	_, err := buildAuth(context.Background(), "http://h/r", Auth{Kind: AuthToken, Token: []byte("t")}, obs)
	if be, ok := apperr.AsBiz(err); !ok || be.Code != apperr.CodeValidation {
		t.Fatalf("http: %v", err)
	}
}

func TestQuoteEnv(t *testing.T) {
	cases := map[string]string{
		"plain":     "plain",
		"has space": "'has space'",
		"a$b":       "'a$b'",
		"it's":      `"it's"`,
		"it's $X":   `"it's $$X"`,
		`q"'\`:      `"q\"'\\"`,
		"l1\nl2'":   `"l1\nl2'"`,
		"$HOME":     "'$HOME'",
	}
	for in, want := range cases {
		if got := quoteEnv(in); got != want {
			t.Errorf("quoteEnv(%q) = %s, want %s", in, got, want)
		}
	}
	if strings.Contains(strings.ReplaceAll(quoteEnv("x"), "$$", ""), "$") {
		t.Error("raw $")
	}
}

func TestLsRemote_SSHStallReturnsUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // never speaks SSH
		}
	}()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, _ := ssh.MarshalPrivateKey(priv, "")
	pem := pemEncode(blk)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err = LsRemote(ctx, "ssh://git@"+ln.Addr().String()+"/r.git", Auth{Kind: AuthSSHKey, PrivateKey: pem})
	wantCode(t, err, apperr.CodeDockerGitUnreachable)
	if time.Since(start) > 3*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

func pemEncode(b *pem.Block) []byte { return pem.EncodeToMemory(b) }

// stalledSSH accepts TCP connections and never speaks SSH. release closes
// every held connection so abandoned handshakes return.
func stalledSSH(t *testing.T) (addr string, release func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	release = func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	}
	t.Cleanup(release)
	return ln.Addr().String(), release
}

func testKeyPEM(t *testing.T) []byte {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return pemEncode(blk)
}

// TestCheckout_TimeoutDoesNotRace times out against a stalled server, then
// lets the abandoned clone goroutine finish. Run with -race: the goroutine
// must not write anything the caller has already read.
func TestCheckout_TimeoutDoesNotRace(t *testing.T) {
	addr, release := stalledSSH(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := Checkout(ctx, "ssh://git@"+addr+"/r.git", "main", "", Auth{Kind: AuthSSHKey, PrivateKey: testKeyPEM(t)})
	wantCode(t, err, apperr.CodeDockerGitUnreachable)
	release()
	time.Sleep(300 * time.Millisecond) // let the abandoned goroutine return
}

func TestLsRemote_TimeoutDoesNotRace(t *testing.T) {
	addr, release := stalledSSH(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	rem, shas, err := LsRemote(ctx, "ssh://git@"+addr+"/r.git", Auth{Kind: AuthSSHKey, PrivateKey: testKeyPEM(t)})
	wantCode(t, err, apperr.CodeDockerGitUnreachable)
	if rem != nil || shas != nil {
		t.Fatalf("partial result: %v %v", rem, shas)
	}
	release()
	time.Sleep(300 * time.Millisecond)
}

// sshGitServer serves git-upload-pack for bareDir over SSH with a fresh host
// key. It returns the clone URL and the host key fingerprint.
func sshGitServer(t *testing.T, bareDir string) (string, string) {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	ep, err := transport.NewEndpoint(bareDir)
	if err != nil {
		t.Fatal(err)
	}
	srv := server.NewServer(server.NewFilesystemLoader(osfs.New("")))
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSSHGit(nc, cfg, srv, ep)
		}
	}()
	return "ssh://git@" + ln.Addr().String() + "/r.git", ssh.FingerprintSHA256(signer.PublicKey())
}

func serveSSHGit(nc net.Conn, cfg *ssh.ServerConfig, srv transport.Transport, ep *transport.Endpoint) {
	defer nc.Close()
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			_ = nch.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			return
		}
		go func() {
			defer ch.Close()
			for r := range creqs {
				if r.Type != "exec" {
					_ = r.Reply(false, nil)
					continue
				}
				_ = r.Reply(true, nil)
				sess, err := srv.NewUploadPackSession(ep, nil)
				if err == nil {
					if ar, err := sess.AdvertisedReferences(); err == nil && ar.Encode(ch) == nil {
						req := packp.NewUploadPackRequest()
						if req.Decode(ch) == nil {
							if resp, err := sess.UploadPack(context.Background(), req); err == nil {
								_ = resp.Encode(ch)
							}
						}
					}
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				return
			}
		}()
	}
}

func TestCheckout_SSHReportsAndEnforcesHostKey(t *testing.T) {
	f := newRepo(t)
	url, fp := sshGitServer(t, f.bareDir)
	key := testKeyPEM(t)

	// The test server lacks shallow support, so check out explicit commits
	// (full single-branch clones).
	tree, err := Checkout(context.Background(), url, "main", f.hd, Auth{Kind: AuthSSHKey, PrivateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	if tree.SHA != f.hd || tree.HostKeyFingerprint != fp {
		t.Fatalf("tree = %s %q, want %s %q", tree.SHA, tree.HostKeyFingerprint, f.hd, fp)
	}
	if _, err := tree.FS.Stat("app/docker-compose.yml"); err != nil {
		t.Fatal(err)
	}

	pinned := fp
	tree, err = Checkout(context.Background(), url, "main", f.first, Auth{Kind: AuthSSHKey, PrivateKey: key, PinnedHostKey: &pinned})
	if err != nil || tree.SHA != f.first {
		t.Fatalf("pinned checkout: %v", err)
	}

	other := "SHA256:not-the-server-key"
	_, err = Checkout(context.Background(), url, "main", f.hd, Auth{Kind: AuthSSHKey, PrivateKey: key, PinnedHostKey: &other})
	wantCode(t, err, apperr.CodeDockerHostKeyMismatch)
	_, _, err = LsRemote(context.Background(), url, Auth{Kind: AuthSSHKey, PrivateKey: key, PinnedHostKey: &other})
	wantCode(t, err, apperr.CodeDockerHostKeyMismatch)

	rem, _, err := LsRemote(context.Background(), url, Auth{Kind: AuthSSHKey, PrivateKey: key})
	if err != nil || rem.HostKeyFingerprint != fp {
		t.Fatalf("ls-remote: %v %+v", err, rem)
	}
}
