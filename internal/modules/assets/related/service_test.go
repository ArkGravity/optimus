package related

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
)

func TestItemMarshal(t *testing.T) {
	t.Run("placeholder", func(t *testing.T) {
		raw, err := json.Marshal(Item{Ref: "sg-1"})
		require.NoError(t, err)
		require.JSONEq(t, `{"visible":false,"ref":"sg-1"}`, string(raw))
		require.Equal(t, `{"visible":false,"ref":"sg-1"}`, string(raw))
	})
	t.Run("placeholder drops stray fields", func(t *testing.T) {
		raw, err := json.Marshal(Item{Ref: "sg-1", AssetKey: "aws:firewall:9", Name: "x", LastSeenAt: history.Instant(time.Unix(1, 0))})
		require.NoError(t, err)
		require.Equal(t, `{"visible":false,"ref":"sg-1"}`, string(raw))
	})
	t.Run("visible gcp global", func(t *testing.T) {
		seen := time.Date(2026, 12, 31, 10, 0, 0, 123456000, time.UTC)
		raw, err := json.Marshal(Item{
			Visible: true, AssetKey: "gcp:vpc:7", Ref: "global/networks/n-1", Name: "n-1",
			Provider: "gcp", Region: "", NativeStatus: "", LastSeenAt: history.Instant(seen),
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"visible":true,"asset_key":"gcp:vpc:7","ref":"global/networks/n-1","name":"n-1",
			"provider":"gcp","region":"","native_status":"","last_seen_at":"2026-12-31T10:00:00.123456Z"}`, string(raw))
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		require.Contains(t, m, "region", "a global item keeps region \"\"")
	})
	t.Run("slice of items", func(t *testing.T) {
		raw, err := json.Marshal([]Item{{Ref: "a"}})
		require.NoError(t, err)
		require.Equal(t, `[{"visible":false,"ref":"a"}]`, string(raw))
	})
}

func ptr(v int64) *int64 { return &v }

func TestGroupMapping(t *testing.T) {
	rev := query.EdgeGroup{ID: "R1.rev", Relation: "R1", Name: "instances", Source: "vpc", Target: "instance",
		Direction: query.DirectionReverse, Class: query.ClassReverse, Edge: "instance.vpc"}
	seen := time.Date(2026, 12, 1, 0, 0, 5, 0, time.UTC)
	items := make([]query.RelatedItem, 20)
	for i := range items {
		items[i] = query.RelatedItem{Visible: true, AssetKey: "aws:instance:1", Ref: "i-1", Name: "n", Provider: "aws", Region: "eu-west-1", NativeStatus: "running", LastSeenAt: &seen}
	}

	t.Run("drill-down only when drillable and flagged", func(t *testing.T) {
		g := toGroup("aws:vpc:9", query.RelatedGroup{EdgeGroup: rev, Capability: resource.RelSupported, Status: query.RelatedStatusOK,
			Total: ptr(21), UnknownCandidates: ptr(0), Items: items, DrillDown: true})
		require.Equal(t, &DrillDown{RelatedTo: "aws:vpc:9", Relation: "R1.rev"}, g.DrillDown)
		require.Equal(t, Group{
			Relation: "R1", Group: "R1.rev", Name: "instances", Direction: "reverse", Class: "reverse",
			TargetFamily: "instance", Capability: "supported", Status: "ok",
			Total: ptr(21), UnknownCandidates: ptr(0), Items: g.Items, DrillDown: g.DrillDown,
		}, g)
		require.Len(t, g.Items, 20)
		require.Equal(t, Item{Visible: true, AssetKey: "aws:instance:1", Ref: "i-1", Name: "n", Provider: "aws",
			Region: "eu-west-1", NativeStatus: "running", LastSeenAt: history.Instant(seen)}, g.Items[0])

		g = toGroup("aws:vpc:9", query.RelatedGroup{EdgeGroup: rev, Capability: resource.RelSupported, Status: query.RelatedStatusOK,
			Total: ptr(20), UnknownCandidates: ptr(0), Items: items})
		require.Nil(t, g.DrillDown)
		raw, err := json.Marshal(g)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"drill_down":null`)
	})
	t.Run("full group id in drill-down", func(t *testing.T) {
		decl := query.EdgeGroup{ID: "R3.declared", Relation: "R3", Name: "firewall_declared_targets", Source: "instance", Target: "firewall",
			Direction: query.DirectionForward, Class: query.ClassInferred}
		g := toGroup("gcp:instance:3", query.RelatedGroup{EdgeGroup: decl, Capability: resource.RelSupported, Status: query.RelatedStatusOK,
			Total: ptr(21), UnknownCandidates: ptr(0), Items: items, DrillDown: true})
		require.Equal(t, &DrillDown{RelatedTo: "gcp:instance:3", Relation: "R3.declared"}, g.DrillDown)
		require.Equal(t, "R3", g.Relation)
		require.Equal(t, "firewall_declared_targets", g.Name)
	})
	t.Run("out_of_scope has null totals and empty items", func(t *testing.T) {
		g := toGroup("aws:vpc:9", query.RelatedGroup{EdgeGroup: rev, Capability: resource.RelSupported, Status: query.RelatedStatusOutOfScope,
			Total: ptr(3), UnknownCandidates: ptr(1), Items: items, DrillDown: true})
		require.Nil(t, g.Total)
		require.Nil(t, g.UnknownCandidates)
		require.Nil(t, g.DrillDown)
		require.NotNil(t, g.Items)
		require.Empty(t, g.Items)
		raw, err := json.Marshal(g)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"total":null,"unknown_candidates":null,"items":[],"drill_down":null`)
	})
	t.Run("items never null", func(t *testing.T) {
		g := toGroup("aws:vpc:9", query.RelatedGroup{EdgeGroup: rev, Capability: resource.RelNotCollected, Status: query.RelatedStatusNotCollected})
		require.NotNil(t, g.Items)
		raw, err := json.Marshal(g)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"items":[]`)
		require.Contains(t, string(raw), `"capability":"not_collected"`)
	})
	t.Run("groups never null", func(t *testing.T) {
		raw, err := json.Marshal(newResponse(time.Unix(0, 0), "aws:vpc:9", nil))
		require.NoError(t, err)
		require.Equal(t, `{"as_of":"1970-01-01T00:00:00.000000Z","asset_key":"aws:vpc:9","groups":[]}`, string(raw))
	})
}
