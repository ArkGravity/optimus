package docs

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// swaggerDoc is the subset of the generated spec the schema tests read.
type swaggerDoc struct {
	Paths       map[string]map[string]swaggerOp `json:"paths"`
	Definitions map[string]swaggerSchema        `json:"definitions"`
}

type swaggerOp struct {
	Parameters []swaggerParam `json:"parameters"`
	Responses  map[string]struct {
		Schema struct {
			AllOf []struct {
				Properties map[string]swaggerSchema `json:"properties"`
			} `json:"allOf"`
		} `json:"schema"`
	} `json:"responses"`
}

type swaggerParam struct {
	Name     string   `json:"name"`
	In       string   `json:"in"`
	Type     string   `json:"type"`
	Format   string   `json:"format"`
	Enum     []string `json:"enum"`
	Minimum  *float64 `json:"minimum"`
	Maximum  *float64 `json:"maximum"`
	Default  any      `json:"default"`
	Required bool     `json:"required"`
}

type swaggerSchema struct {
	Ref        string                   `json:"$ref"`
	Type       string                   `json:"type"`
	Format     string                   `json:"format"`
	Nullable   bool                     `json:"x-nullable"`
	Enum       []string                 `json:"enum"`
	Properties map[string]swaggerSchema `json:"properties"`
	AllOf      []swaggerSchema          `json:"allOf"`
	Items      *swaggerSchema           `json:"items"`
}

func loadSwagger(t *testing.T) swaggerDoc {
	t.Helper()
	raw, err := os.ReadFile("../../docs/api/swagger.json")
	require.NoError(t, err)
	var doc swaggerDoc
	require.NoError(t, json.Unmarshal(raw, &doc))
	return doc
}

const historyDef = "internal_modules_assets_history."

func TestSwaggerHistorySchema(t *testing.T) {
	doc := loadSwagger(t)
	listParams := []string{"since", "until", "provider", "account_id", "family", "kind", "source", "region", "field", "cursor", "direction", "size"}
	timelineParams := []string{"asset_key", "cursor", "direction", "size"}
	paths := map[string]struct {
		params      []string
		data        string
		defaultSize float64
	}{
		"/assets/changes":                       {listParams, "ListResponse", 50},
		"/assets/instances/{asset_key}/changes": {timelineParams, "TimelineResponse", 20},
		"/assets/vpcs/{asset_key}/changes":      {timelineParams, "TimelineResponse", 20},
		"/assets/subnets/{asset_key}/changes":   {timelineParams, "TimelineResponse", 20},
		"/assets/firewalls/{asset_key}/changes": {timelineParams, "TimelineResponse", 20},
		"/assets/databases/{asset_key}/changes": {timelineParams, "TimelineResponse", 20},
	}
	for path, want := range paths {
		op, ok := doc.Paths[path]["get"]
		require.True(t, ok, "%s is documented", path)
		byName := map[string]swaggerParam{}
		var names []string
		for _, p := range op.Parameters {
			byName[p.Name] = p
			names = append(names, p.Name)
		}
		require.ElementsMatch(t, want.params, names, path)
		size := byName["size"]
		require.Equal(t, "integer", size.Type, path)
		require.NotNil(t, size.Maximum, path)
		require.EqualValues(t, 100, *size.Maximum, path)
		require.NotNil(t, size.Minimum, path)
		require.EqualValues(t, 1, *size.Minimum, path)
		require.EqualValues(t, want.defaultSize, size.Default, path)
		require.Equal(t, []string{"older", "newer"}, byName["direction"].Enum, path)
		require.Equal(t, "older", byName["direction"].Default, path)

		ok200, has := op.Responses["200"]
		require.True(t, has, path)
		var dataRef string
		for _, part := range ok200.Schema.AllOf {
			if d, ok := part.Properties["data"]; ok {
				dataRef = d.Ref
			}
		}
		require.Equal(t, "#/definitions/"+historyDef+want.data, dataRef, path)
	}
	list := doc.Paths["/assets/changes"]["get"]
	listByName := map[string]swaggerParam{}
	for _, p := range list.Parameters {
		listByName[p.Name] = p
	}
	require.Equal(t, []string{"aws", "aliyun", "gcp"}, listByName["provider"].Enum)
	require.Equal(t, []string{"instance", "vpc", "subnet", "firewall", "database"}, listByName["family"].Enum)
	require.Equal(t, []string{"sync", "scope_change", "account_delete"}, listByName["source"].Enum)
	require.EqualValues(t, 1, *listByName["account_id"].Minimum)
	for _, name := range []string{"since", "until"} {
		require.Equal(t, "date-time", listByName[name].Format, name)
	}

	def := func(name string) swaggerSchema {
		s, ok := doc.Definitions[historyDef+name]
		require.True(t, ok, name)
		return s
	}
	instants := map[string][]string{
		"ListResponse":     {"as_of"},
		"TimelineResponse": {"as_of", "earliest_retained_at"},
		"Window":           {"since", "until"},
		"ChangeItem":       {"observed_at", "previous_observed_at", "asset_deleted_at"},
		"HistoryFacts":     {"retention_horizon"},
		"UnitCoverage":     {"baseline_at", "gap_open_since", "previous_gap_ended_at"},
	}
	for name, props := range instants {
		for _, prop := range props {
			p := def(name).Properties[prop]
			require.Equal(t, "string", p.Type, "%s.%s", name, prop)
			require.Equal(t, "date-time", p.Format, "%s.%s", name, prop)
		}
	}
	installed := def("HistoryFacts").Properties["schema_installed_on"]
	require.Equal(t, "string", installed.Type)
	require.Equal(t, "date", installed.Format)

	nullable := map[string][]string{
		"ListResponse":     {"older_cursor", "newer_cursor"},
		"TimelineResponse": {"older_cursor", "newer_cursor", "earliest_retained_at", "coverage"},
		"ChangeItem":       {"before", "after", "previous_observed_at", "asset_deleted_at", "sync"},
		"HistoryFacts":     {"schema_installed_on", "retention_horizon"},
		"UnitCoverage":     {"baseline_at", "baseline_run_id", "gap_open_since", "previous_gap_ended_at"},
	}
	for name, props := range nullable {
		for _, prop := range props {
			require.True(t, def(name).Properties[prop].Nullable, "%s.%s carries x-nullable", name, prop)
		}
	}
	// Always-present values are not nullable.
	for _, prop := range []string{"changed_fields", "observed_at", "name", "asset_key"} {
		require.False(t, def("ChangeItem").Properties[prop].Nullable, prop)
	}
	require.Equal(t, "array", def("ChangeItem").Properties["changed_fields"].Type)

	// History pages are keyset pages: no total, and no internal columns.
	for _, name := range []string{"ListResponse", "TimelineResponse"} {
		require.NotContains(t, def(name).Properties, "total", name)
		require.NotContains(t, def(name).Properties, "page", name)
	}
	for _, prop := range []string{"triggered_by_user_id", "scope_revision"} {
		require.NotContains(t, def("ChangeItem").Properties, prop)
	}
	require.Equal(t, []string{"cron", "manual"}, def("SyncRef").Properties["trigger"].Enum)
	for name := range doc.Definitions {
		if strings.HasPrefix(name, historyDef) {
			require.NotContains(t, doc.Definitions[name].Properties, "total", name)
		}
	}
}

const subnetDef = "internal_modules_assets_subnet."

// TestSwaggerSubnetSchema pins the standalone subnet list and detail (Task 5).
func TestSwaggerSubnetSchema(t *testing.T) {
	doc := loadSwagger(t)
	dataRef := func(op swaggerOp) string {
		for _, part := range op.Responses["200"].Schema.AllOf {
			if d, ok := part.Properties["data"]; ok {
				return d.Ref
			}
		}
		return ""
	}
	params := func(op swaggerOp) map[string]swaggerParam {
		out := map[string]swaggerParam{}
		for _, p := range op.Parameters {
			out[p.Name] = p
		}
		return out
	}
	refOf := func(s swaggerSchema) string {
		if s.Ref != "" {
			return s.Ref
		}
		for _, part := range s.AllOf {
			if part.Ref != "" {
				return part.Ref
			}
		}
		return ""
	}

	list, ok := doc.Paths["/assets/subnets"]["get"]
	require.True(t, ok, "/assets/subnets is documented")
	lp := params(list)
	var names []string
	for name := range lp {
		names = append(names, name)
	}
	require.ElementsMatch(t, []string{"provider", "account_id", "project_id", "region", "zone", "q", "tag_key", "tag_op", "tag_value", "include_deleted", "related_to", "relation", "page", "size"}, names)
	require.Equal(t, []string{"aws", "aliyun", "gcp"}, lp["provider"].Enum)
	require.Equal(t, []string{"exists", "equals", "empty", "missing"}, lp["tag_op"].Enum)
	require.Equal(t, "boolean", lp["include_deleted"].Type)
	require.Equal(t, "integer", lp["size"].Type)
	require.EqualValues(t, 200, *lp["size"].Maximum)
	require.EqualValues(t, 1, *lp["size"].Minimum)
	require.EqualValues(t, 20, lp["size"].Default)
	require.EqualValues(t, 1, lp["page"].Default)
	require.Equal(t, "#/definitions/"+subnetDef+"ListResponse", dataRef(list))

	detail, ok := doc.Paths["/assets/subnets/{asset_key}"]["get"]
	require.True(t, ok, "/assets/subnets/{asset_key} is documented")
	dp := params(detail)
	require.Len(t, dp, 2)
	require.Equal(t, "path", dp["asset_key"].In)
	require.Equal(t, "boolean", dp["include_deleted"].Type)
	require.Equal(t, "#/definitions/"+subnetDef+"Detail", dataRef(detail))
	for _, code := range []string{"400", "403", "404"} {
		require.Contains(t, detail.Responses, code)
	}
	// The subnet timeline stays a separate route.
	require.Contains(t, doc.Paths, "/assets/subnets/{asset_key}/changes")

	def := func(name string) swaggerSchema {
		s, ok := doc.Definitions[name]
		require.True(t, ok, name)
		return s
	}
	resp := def(subnetDef + "ListResponse")
	require.Equal(t, "integer", resp.Properties["total"].Type)
	require.Equal(t, "array", resp.Properties["items"].Type)
	// swag names the cross-package summary by its module path; it is the
	// same vpc.SubnetSummary the nested list returns.
	require.Equal(t, "#/definitions/github_com_ArkGravity_optimus_internal_modules_assets_vpc.SubnetSummary", resp.Properties["items"].Items.Ref)
	require.Equal(t, keys(def("internal_modules_assets_vpc.SubnetSummary").Properties), keys(def("github_com_ArkGravity_optimus_internal_modules_assets_vpc.SubnetSummary").Properties))

	// Detail flattens the subnet summary next to parent.
	d := def(subnetDef + "Detail")
	for _, prop := range []string{"asset_key", "network_ref", "cidr_blocks", "tags", "tag_status", "deleted"} {
		require.Contains(t, d.Properties, prop)
	}
	require.True(t, d.Properties["tags_observed_at"].Nullable)
	require.Equal(t, "#/definitions/"+subnetDef+"Parent", refOf(d.Properties["parent"]))
	parent := def(subnetDef + "Parent")
	require.ElementsMatch(t, []string{"asset_key", "status"}, keys(parent.Properties))
	require.Equal(t, []string{"unavailable"}, parent.Properties["status"].Enum)
}

const runsDef = "internal_modules_assets_sync_runs."

// TestSwaggerRunFocusSchema pins the sync-runs focus parameter and the page
// and focused response fields (Task 6).
func TestSwaggerRunFocusSchema(t *testing.T) {
	doc := loadSwagger(t)
	op, ok := doc.Paths["/assets/sync-runs"]["get"]
	require.True(t, ok, "/assets/sync-runs is documented")
	byName := map[string]swaggerParam{}
	for _, p := range op.Parameters {
		byName[p.Name] = p
	}
	focus, ok := byName["focus_run"]
	require.True(t, ok, "focus_run is documented")
	require.Equal(t, "query", focus.In)
	require.Equal(t, "integer", focus.Type)
	require.NotNil(t, focus.Minimum)
	require.EqualValues(t, 1, *focus.Minimum)
	require.Contains(t, byName, "page")
	require.Contains(t, byName, "round_id")

	resp, ok := doc.Definitions[runsDef+"ListResponse"]
	require.True(t, ok)
	require.Equal(t, "integer", resp.Properties["page"].Type)
	require.False(t, resp.Properties["page"].Nullable, "page is always present")
	require.Equal(t, "boolean", resp.Properties["focused"].Type)
	require.True(t, resp.Properties["focused"].Nullable, "focused is optional")
	for _, prop := range []string{"items", "total", "as_of"} {
		require.Contains(t, resp.Properties, prop)
	}
}

func keys(m map[string]swaggerSchema) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
