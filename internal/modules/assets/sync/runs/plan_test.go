package runs

import (
	"crypto/sha256"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCanonicalPlan(t *testing.T) {
	input := []string{"b", "a"}
	got, err := CanonicalPlan(input)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b"}, got)
	require.Equal(t, []string{"b", "a"}, input, "input must not be modified")

	for name, units := range map[string][]string{
		"empty list":    {},
		"nil list":      nil,
		"empty element": {""},
		"duplicate":     {"a", "a"},
		"late dup":      {"b", "a", "b"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CanonicalPlan(units)
			require.Error(t, err)
		})
	}
}

func TestPlanHash(t *testing.T) {
	require.NotEqual(t, PlanHash([]string{"ab", "c"}), PlanHash([]string{"a", "bc"}))
	require.NotEqual(t, PlanHash([]string{"1:a"}), PlanHash([]string{"a"}))

	// Independent vectors: the encoding is written out by hand.
	want := sha256.Sum256([]byte("1:a2:bc"))
	require.Equal(t, want[:], PlanHash([]string{"a", "bc"}))
	multi := sha256.Sum256([]byte("2:\xc3\xa9"))
	require.Equal(t, multi[:], PlanHash([]string{"é"}))
	digits := sha256.Sum256([]byte("3:1:a1:a"))
	require.Equal(t, digits[:], PlanHash([]string{"1:a", "a"}))
	require.Len(t, PlanHash([]string{"a"}), sha256.Size)
}

// TestPlanColumnsOnlyThroughFragment is a maintenance check (ruling 9): the
// plan columns and the plan table appear in Go string literals only in
// sync/runs/plan.go, plus the plan model's TableName. Field tags are not
// SQL and are skipped. No literal anywhere updates a plan row. SQL built
// at run time from other strings is beyond what this scan can see, and so
// are GORM struct writes: Save, Create or Updates of a model whose field
// tags name plan_id or planned_units (models.AssetsSyncRun.PlanID, the
// AssetsSyncPlan model) write plan columns without any SQL literal.
func TestPlanColumnsOnlyThroughFragment(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	planFile := filepath.Join(root, "modules", "assets", "sync", "runs", "plan.go")
	needles := []string{"planned_units", "plan_id", "assets_sync_plans"}
	update := regexp.MustCompile(`(?i)update\s+assets_sync_plans`)
	tableNames := 0
	var offenders []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		skip := map[*ast.BasicLit]bool{}
		allowed := map[*ast.BasicLit]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Field:
				if n.Tag != nil {
					skip[n.Tag] = true
				}
			case *ast.FuncDecl:
				if planTableName(n) {
					for _, lit := range returnLiterals(n) {
						allowed[lit] = true
						tableNames++
					}
				}
			}
			return true
		})
		inPlan := filepath.Clean(path) == filepath.Clean(planFile)
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || skip[lit] {
				return true
			}
			pos := fset.Position(lit.Pos())
			if update.MatchString(lit.Value) {
				offenders = append(offenders, pos.String()+": updates a plan row")
			}
			if inPlan || allowed[lit] {
				return true
			}
			for _, needle := range needles {
				if strings.Contains(lit.Value, needle) {
					offenders = append(offenders, pos.String()+": "+needle)
				}
			}
			return true
		})
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, tableNames, "exactly one return literal in AssetsSyncPlan.TableName")
	require.Empty(t, offenders, "plan columns outside sync/runs/plan.go")
}

// planTableName reports whether fn is models.AssetsSyncPlan.TableName.
func planTableName(fn *ast.FuncDecl) bool {
	if fn.Name.Name != "TableName" || fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	ident, ok := typ.(*ast.Ident)
	return ok && ident.Name == "AssetsSyncPlan"
}

// returnLiterals lists the string literals returned directly by fn.
func returnLiterals(fn *ast.FuncDecl) []*ast.BasicLit {
	var out []*ast.BasicLit
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ret, ok := n.(*ast.ReturnStmt); ok {
			for _, r := range ret.Results {
				if lit, ok := r.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					out = append(out, lit)
				}
			}
		}
		return true
	})
	return out
}
