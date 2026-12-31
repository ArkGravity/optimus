package docs

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

const relatedDef = "internal_modules_assets_related."

// TestSwaggerRelatedSchema pins the five related routes, the response
// shape (instants, nullable fields, enums, item properties) and the
// drill-down query parameters of the four target lists (Task 8).
func TestSwaggerRelatedSchema(t *testing.T) {
	doc := loadSwagger(t)
	for _, plural := range []string{"instances", "vpcs", "subnets", "firewalls", "databases"} {
		path := "/assets/" + plural + "/{asset_key}/related"
		op, ok := doc.Paths[path]["get"]
		require.True(t, ok, "%s is documented", path)
		require.Len(t, op.Parameters, 1, path)
		require.Equal(t, "asset_key", op.Parameters[0].Name, path)
		require.Equal(t, "path", op.Parameters[0].In, path)
		var dataRef string
		for _, part := range op.Responses["200"].Schema.AllOf {
			if d, ok := part.Properties["data"]; ok {
				dataRef = d.Ref
			}
		}
		require.Equal(t, "#/definitions/"+relatedDef+"Response", dataRef, path)
		for _, code := range []string{"400", "401", "403", "404", "500"} {
			require.Contains(t, op.Responses, code, path)
		}
	}

	def := func(name string) swaggerSchema {
		s, ok := doc.Definitions[relatedDef+name]
		require.True(t, ok, name)
		return s
	}
	keys := func(m map[string]swaggerSchema) []string {
		out := []string{}
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}

	resp := def("Response")
	require.Equal(t, []string{"as_of", "asset_key", "groups"}, keys(resp.Properties))
	require.Equal(t, "string", resp.Properties["as_of"].Type)
	require.Equal(t, "date-time", resp.Properties["as_of"].Format)
	require.Equal(t, "array", resp.Properties["groups"].Type)
	require.Equal(t, "#/definitions/"+relatedDef+"Group", resp.Properties["groups"].Items.Ref)

	group := def("Group")
	require.Equal(t, []string{"capability", "class", "direction", "drill_down", "group", "items", "name", "relation", "status", "target_family", "total", "unknown_candidates"}, keys(group.Properties))
	require.Equal(t, []string{"supported", "not_collected", "not_applicable"}, group.Properties["capability"].Enum)
	require.Equal(t, []string{"ok", "empty", "partial", "not_collected", "not_applicable", "out_of_scope"}, group.Properties["status"].Enum)
	require.Equal(t, []string{"forward", "reverse"}, group.Properties["direction"].Enum)
	require.Equal(t, []string{"source_owned", "inferred", "reverse"}, group.Properties["class"].Enum)
	require.Equal(t, []string{"instance", "vpc", "subnet", "firewall", "database"}, group.Properties["target_family"].Enum)
	for _, f := range []string{"total", "unknown_candidates", "drill_down"} {
		require.True(t, group.Properties[f].Nullable, "%s is x-nullable", f)
	}
	for _, f := range []string{"capability", "status", "items", "group", "relation"} {
		require.False(t, group.Properties[f].Nullable, "%s is not nullable", f)
	}
	require.Equal(t, "integer", group.Properties["total"].Type)
	require.Equal(t, "integer", group.Properties["unknown_candidates"].Type)
	require.Equal(t, "#/definitions/"+relatedDef+"Item", group.Properties["items"].Items.Ref)
	drillRef := group.Properties["drill_down"].Ref
	if drillRef == "" && len(group.Properties["drill_down"].AllOf) == 1 {
		drillRef = group.Properties["drill_down"].AllOf[0].Ref
	}
	require.Equal(t, "#/definitions/"+relatedDef+"DrillDown", drillRef)

	item := def("Item")
	require.Equal(t, []string{"asset_key", "last_seen_at", "name", "native_status", "provider", "ref", "region", "visible"}, keys(item.Properties))
	require.Equal(t, "boolean", item.Properties["visible"].Type)
	require.Equal(t, "string", item.Properties["last_seen_at"].Type)
	require.Equal(t, "date-time", item.Properties["last_seen_at"].Format)

	require.Equal(t, []string{"related_to", "relation"}, keys(def("DrillDown").Properties))

	// Drill-down query parameters: optional on the four target lists, absent
	// on the VPC list.
	for _, path := range []string{"/assets/instances", "/assets/subnets", "/assets/firewalls", "/assets/databases"} {
		op, ok := doc.Paths[path]["get"]
		require.True(t, ok, path)
		found := map[string]swaggerParam{}
		for _, p := range op.Parameters {
			if p.Name == "related_to" || p.Name == "relation" {
				found[p.Name] = p
			}
		}
		require.Len(t, found, 2, "%s has related_to and relation", path)
		for name, p := range found {
			require.Equal(t, "query", p.In, "%s %s", path, name)
			require.Equal(t, "string", p.Type, "%s %s", path, name)
			require.False(t, p.Required, "%s %s is optional", path, name)
		}
		require.NotEmpty(t, found["relation"].Enum, "%s relation enumerates its groups", path)
	}
	vpcs, ok := doc.Paths["/assets/vpcs"]["get"]
	require.True(t, ok)
	for _, p := range vpcs.Parameters {
		require.NotContains(t, []string{"related_to", "relation"}, p.Name, "/assets/vpcs has no drill-down parameter")
	}
}
