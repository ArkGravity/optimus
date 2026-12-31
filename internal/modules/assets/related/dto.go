// Package related serves the one-hop relationship read of an asset: the
// fixed groups of its source family, each scoped by the target family's
// data policy, in one read-only snapshot.
package related

import (
	"encoding/json"
	"time"

	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
)

// Response is the related read of one live source asset.
type Response struct {
	AsOf     history.Instant `json:"as_of" swaggertype:"string" format:"date-time"`
	AssetKey string          `json:"asset_key"`
	Groups   []Group         `json:"groups"` // never null
}

// Group is one relationship group in the fixed order of the source family.
type Group struct {
	Relation     string `json:"relation"`
	Group        string `json:"group"`
	Name         string `json:"name"`
	Direction    string `json:"direction" enums:"forward,reverse"`
	Class        string `json:"class" enums:"source_owned,inferred,reverse"`
	TargetFamily string `json:"target_family" enums:"instance,vpc,subnet,firewall,database"`
	// Capability is the static provider capability of the edge; it never
	// changes with per-row evidence.
	Capability string `json:"capability" enums:"supported,not_collected,not_applicable"`
	Status     string `json:"status" enums:"ok,empty,partial,not_collected,not_applicable,out_of_scope"`
	// Total and UnknownCandidates are null when the group runs no statement
	// (out_of_scope, not_applicable, not_collected).
	Total             *int64 `json:"total" extensions:"x-nullable"`
	UnknownCandidates *int64 `json:"unknown_candidates" extensions:"x-nullable"`
	// Items lists every stored reference of a source-owned group, or the
	// first 20 members by name of a reverse or inferred group; never null.
	Items []Item `json:"items"`
	// DrillDown links the target family list when a reverse or inferred
	// group has more than 20 members.
	DrillDown *DrillDown `json:"drill_down" extensions:"x-nullable"`
}

// Item is one neighbour. A placeholder (a stored reference whose live
// target the caller cannot read, or that is deleted or absent) marshals
// exactly {"visible":false,"ref":"…"}; every other field is omitted.
type Item struct {
	Visible      bool   `json:"visible"`
	AssetKey     string `json:"asset_key"`
	Ref          string `json:"ref"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Region       string `json:"region"`
	NativeStatus string `json:"native_status"`
	// LastSeenAt is the evidence row's last_seen_at: the source row for
	// source-owned groups, the item row for reverse and inferred groups.
	LastSeenAt history.Instant `json:"last_seen_at" swaggertype:"string" format:"date-time"`
}

// placeholder is the only wire form of an invisible item.
type placeholder struct {
	Visible bool   `json:"visible"`
	Ref     string `json:"ref"`
}

// MarshalJSON writes placeholders as {"visible":false,"ref":"…"} and
// visible items with every field.
func (i Item) MarshalJSON() ([]byte, error) {
	if !i.Visible {
		return json.Marshal(placeholder{Ref: i.Ref})
	}
	type plain Item
	return json.Marshal(plain(i))
}

// DrillDown carries the list parameters of an exact drill-down.
type DrillDown struct {
	RelatedTo string `json:"related_to"`
	Relation  string `json:"relation"`
}

func newResponse(asOf time.Time, assetKey string, groups []query.RelatedGroup) *Response {
	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		out = append(out, toGroup(assetKey, g))
	}
	return &Response{AsOf: history.Instant(asOf), AssetKey: assetKey, Groups: out}
}

// toGroup maps one query group. An out_of_scope group carries no totals,
// items or drill-down whatever the query returned.
func toGroup(sourceKey string, g query.RelatedGroup) Group {
	out := Group{
		Relation: g.Relation, Group: g.ID, Name: g.Name,
		Direction: g.Direction, Class: g.Class, TargetFamily: g.Target,
		Capability: string(g.Capability), Status: g.Status,
		Items: make([]Item, 0, len(g.Items)),
	}
	if g.Status == query.RelatedStatusOutOfScope {
		return out
	}
	out.Total = copyCount(g.Total)
	out.UnknownCandidates = copyCount(g.UnknownCandidates)
	for _, it := range g.Items {
		item := Item{
			Visible: it.Visible, AssetKey: it.AssetKey, Ref: it.Ref, Name: it.Name,
			Provider: it.Provider, Region: it.Region, NativeStatus: it.NativeStatus,
		}
		if it.LastSeenAt != nil {
			item.LastSeenAt = history.Instant(*it.LastSeenAt)
		}
		out.Items = append(out.Items, item)
	}
	if g.DrillDown && g.Drillable() {
		out.DrillDown = &DrillDown{RelatedTo: sourceKey, Relation: g.ID}
	}
	return out
}

func copyCount(v *int64) *int64 {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}
