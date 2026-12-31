package docs

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const overviewDef = "internal_modules_assets_overview."

// requiredOf reads the required list of one definition, which swaggerSchema
// does not carry.
func requiredOf(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile("../../docs/api/swagger.json")
	require.NoError(t, err)
	var doc struct {
		Definitions map[string]struct {
			Required []string `json:"required"`
		} `json:"definitions"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	def, ok := doc.Definitions[name]
	require.True(t, ok, name)
	return def.Required
}

// TestSwaggerOverviewSchema pins the overview route and its nullable and
// optional fields (Task 3).
func TestSwaggerOverviewSchema(t *testing.T) {
	doc := loadSwagger(t)
	op, ok := doc.Paths["/assets/overview"]["get"]
	require.True(t, ok, "/assets/overview is documented")
	byName := map[string]swaggerParam{}
	for _, p := range op.Parameters {
		byName[p.Name] = p
	}
	require.Len(t, byName, 1)
	provider, ok := byName["provider"]
	require.True(t, ok)
	require.Equal(t, "query", provider.In)
	require.Equal(t, []string{"aws", "aliyun", "gcp"}, provider.Enum)
	var dataRef string
	for _, part := range op.Responses["200"].Schema.AllOf {
		if d, ok := part.Properties["data"]; ok {
			dataRef = d.Ref
		}
	}
	require.Equal(t, "#/definitions/"+overviewDef+"Response", dataRef)
	for _, code := range []string{"400", "401", "403", "500"} {
		require.Contains(t, op.Responses, code)
	}

	def := func(name string) swaggerSchema {
		s, ok := doc.Definitions[name]
		require.True(t, ok, name)
		return s
	}
	refOf := func(s swaggerSchema) string {
		ref := s.Ref
		for _, part := range s.AllOf {
			if part.Ref != "" {
				ref = part.Ref
			}
		}
		require.NotEmpty(t, ref)
		return strings.TrimPrefix(ref, "#/definitions/")
	}

	resp := def(overviewDef + "Response")
	require.Equal(t, []string{"inline", "separate"}, resp.Properties["counts_mode"].Enum)
	for _, prop := range []string{"counts", "tag_gaps", "sync"} {
		require.True(t, resp.Properties[prop].Nullable, "%s carries x-nullable", prop)
	}
	for _, prop := range []string{"as_of", "counts_mode", "accounts", "recent_changes", "history"} {
		require.False(t, resp.Properties[prop].Nullable, "%s is always present", prop)
	}
	require.Equal(t, "string", resp.Properties["as_of"].Type)
	require.Equal(t, "date-time", resp.Properties["as_of"].Format)
	require.Equal(t, "array", resp.Properties["counts"].Type)
	require.Equal(t, "array", resp.Properties["tag_gaps"].Type)

	syncTile := def(refOf(resp.Properties["sync"]))
	require.True(t, syncTile.Properties["summary"].Nullable, "sync.summary carries x-nullable")
	require.Equal(t, "integer", syncTile.Properties["whole_account_accounts"].Type)

	gap := def(overviewDef + "TagGapRow")
	require.Equal(t, []string{"supported", "not_collected", "not_applicable"}, gap.Properties["capability"].Enum)
	for _, prop := range []string{"unknown", "untagged"} {
		require.Contains(t, gap.Properties, prop)
		require.NotContains(t, requiredOf(t, overviewDef+"TagGapRow"), prop, "%s is optional", prop)
	}
	require.ElementsMatch(t, []string{"family", "provider", "region", "live"}, keys(def(overviewDef+"CountRow").Properties))

	recent := def(refOf(resp.Properties["recent_changes"]))
	window := def(refOf(recent.Properties["window"]))
	for _, prop := range []string{"since", "until"} {
		require.Equal(t, "string", window.Properties[prop].Type, prop)
		require.Equal(t, "date-time", window.Properties[prop].Format, prop)
	}
	require.Equal(t, "integer", recent.Properties["window_hours"].Type)
}
