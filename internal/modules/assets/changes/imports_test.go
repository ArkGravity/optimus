package changes

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestChangesImportsOnlyAllowedPackages keeps changes a leaf over scalar
// context: it never imports account, sync, query or scope.
func TestChangesImportsOnlyAllowedPackages(t *testing.T) {
	allowed := map[string]bool{
		"github.com/ArkGravity/optimus/internal/models":                  true,
		"github.com/ArkGravity/optimus/internal/modules/assets/unitspec": true,
		"gorm.io/gorm":      true,
		"gorm.io/datatypes": true,
	}
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		require.NoError(t, err)
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			require.NoError(t, err)
			stdlib := !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
			require.True(t, stdlib || allowed[path], "%s imports %s", name, path)
		}
		checked++
	}
	require.Positive(t, checked)
}
