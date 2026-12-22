package composefs

import (
	"io"
	"path"
	"sort"

	"github.com/go-git/go-billy/v5"
)

// composeNames are the only file names recognised as Compose files.
var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// maxComposeFileBytes caps a Compose file returned for preview.
const maxComposeFileBytes = 1 << 20

// File is a repository file returned to callers.
type File struct{ Path, Content string }

func isComposeName(n string) bool {
	for _, c := range composeNames {
		if c == n {
			return true
		}
	}
	return false
}

// ComposeDirs returns every directory holding a Compose file, sorted, with
// the repository root as ".". At most limit directories are returned
// (limit <= 0 means no limit).
func ComposeDirs(fs billy.Filesystem, limit int) ([]string, error) {
	found := map[string]bool{}
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := fs.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				if name == ".git" {
					continue
				}
				if err := walk(path.Join(dir, name)); err != nil {
					return err
				}
				continue
			}
			if e.Mode().IsRegular() && isComposeName(name) {
				found[dir] = true
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(found))
	for d := range found {
		out = append(out, d)
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ComposeFiles returns the Compose files directly inside dir (at most 1 MiB each).
func ComposeFiles(fs billy.Filesystem, dir string) ([]File, error) {
	var out []File
	for _, n := range composeNames {
		p := path.Join(dir, n)
		fi, err := fs.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxComposeFileBytes {
			continue
		}
		f, err := fs.Open(p)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, maxComposeFileBytes))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, File{Path: p, Content: string(b)})
	}
	return out, nil
}
