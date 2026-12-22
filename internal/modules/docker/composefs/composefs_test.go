package composefs

import (
	"archive/tar"
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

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

func wantCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	be, ok := apperr.AsBiz(err)
	if !ok || be.Code != code {
		t.Fatalf("err = %v, want code %d", err, code)
	}
}
