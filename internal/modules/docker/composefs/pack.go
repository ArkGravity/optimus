package composefs

import (
	"archive/tar"
	"bufio"
	"bytes"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

var (
	envKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	envPlainRe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+,=-]*$`)
)

// pathNotFound reports a compose directory missing at the checked-out commit.
func pathNotFound() *apperr.BizError {
	return apperr.New(apperr.CodeGitRefNotFound, "credentials.git_repo.ref_not_found", "git branch or revision not found")
}

func invalid(key, msg string) *apperr.BizError {
	return apperr.New(apperr.CodeDockerComposeInvalid, "docker.compose.pack."+key, msg)
}

type packFile struct {
	rel  string
	data []byte
	mode int64
}

// Pack tars the files under dir. Symlinks, unsafe names and oversize
// projects are rejected. The .env entry is the repository's .env merged with
// env (env keys win), written with mode 0600 and omitted from the manifest;
// no .env entry is written when both are empty. Every entry carries mtime,
// normally the commit time (Tree.Time), so delivered files show when their
// content was committed; a zero mtime falls back to the current time.
func Pack(fs billy.Filesystem, mtime time.Time, dir string, env map[string]string) ([]byte, []string, error) {
	if dir == "" {
		dir = "."
	}
	if dir != "." && !compose.ValidRelPath(dir) {
		return nil, nil, invalid("path_invalid", "invalid directory path")
	}
	if dir != "." {
		if fi, err := fs.Stat(dir); err != nil || !fi.IsDir() {
			return nil, nil, pathNotFound()
		}
	}
	for k := range env {
		if !envKeyRe.MatchString(k) {
			return nil, nil, invalid("env_key_invalid", "invalid environment variable name")
		}
	}

	var (
		files   []packFile
		total   int64
		repoEnv []byte
		haveEnv bool
	)
	var walk func(abs, rel string) error
	walk = func(abs, rel string) error {
		entries, err := fs.ReadDir(abs)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			if !compose.ValidRelPath(childRel) {
				return invalid("path_invalid", "file path is not allowed")
			}
			childAbs := path.Join(abs, name)
			// ReadDir may follow links; Lstat is authoritative.
			fi, err := fs.Lstat(childAbs)
			if err != nil {
				return err
			}
			mode := fi.Mode()
			switch {
			case mode&os.ModeSymlink != 0:
				return invalid("symlink", "symbolic links are not allowed")
			case fi.IsDir():
				if err := walk(childAbs, childRel); err != nil {
					return err
				}
			case mode.IsRegular():
				if len(files)+btoi(haveEnv) >= compose.MaxFiles {
					return invalid("too_many_files", "too many files")
				}
				if fi.Size() > compose.MaxFileBytes {
					return invalid("file_too_large", "file is too large")
				}
				f, err := fs.Open(childAbs)
				if err != nil {
					return err
				}
				b, err := io.ReadAll(io.LimitReader(f, compose.MaxFileBytes+1))
				_ = f.Close()
				if err != nil {
					return err
				}
				if len(b) > compose.MaxFileBytes {
					return invalid("file_too_large", "file is too large")
				}
				total += int64(len(b))
				if total > compose.MaxPackBytes {
					return invalid("pack_too_large", "project is too large")
				}
				if childRel == ".env" {
					repoEnv, haveEnv = b, true
					continue
				}
				m := int64(0o644)
				if mode&0o111 != 0 {
					m = 0o755
				}
				files = append(files, packFile{rel: childRel, data: b, mode: m})
			default:
				return invalid("special_file", "special files are not allowed")
			}
		}
		return nil
	}
	if err := walk(dir, ""); err != nil {
		return nil, nil, err
	}

	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	manifest := make([]string, len(files))
	for i, f := range files {
		manifest[i] = f.rel
	}

	all := files
	if merged := mergeEnv(repoEnv, env); len(merged) > 0 {
		if int64(len(merged))+total-int64(len(repoEnv)) > compose.MaxPackBytes {
			return nil, nil, invalid("pack_too_large", "project is too large")
		}
		all = append(append([]packFile{}, files...), packFile{rel: ".env", data: merged, mode: 0o600})
	}

	if mtime.IsZero() {
		mtime = time.Now()
	}
	mtime = mtime.UTC().Truncate(time.Second)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range all {
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg, Name: f.rel, Mode: f.mode, Size: int64(len(f.data)),
			ModTime: mtime, Format: tar.FormatPAX,
		}); err != nil {
			return nil, nil, err
		}
		if _, err := tw.Write(f.data); err != nil {
			return nil, nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), manifest, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// mergeEnv returns repo .env content with every key in env replaced, plus the
// env entries sorted by key. It returns nil when there is nothing to write.
func mergeEnv(repo []byte, env map[string]string) []byte {
	if len(repo) == 0 && len(env) == 0 {
		return nil
	}
	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(repo))
	sc.Buffer(make([]byte, 64<<10), compose.MaxFileBytes)
	for sc.Scan() {
		line := sc.Text()
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if k, _, ok := strings.Cut(t, "="); ok {
			if _, over := env[strings.TrimSpace(k)]; over {
				continue
			}
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out.WriteString(k + "=" + quoteEnv(env[k]) + "\n")
	}
	return out.Bytes()
}

// quoteEnv renders a value safe for a Compose .env file.
func quoteEnv(v string) string {
	if envPlainRe.MatchString(v) {
		return v
	}
	if !strings.ContainsAny(v, "'\n\r") {
		return "'" + v + "'"
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", "$$", "\n", `\n`, "\r", `\r`)
	return `"` + r.Replace(v) + `"`
}
