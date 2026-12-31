// Package overview serves the asset overview: every tile of the page read in
// one snapshot under the caller's data scope.
package overview

import (
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

// Query binds the overview parameters presence-aware: an absent provider is
// nil, an explicit one (even empty) is validated.
type Query struct {
	Provider *string `form:"provider"`
}

// AccountsTile counts the live accounts covered by at least one read grant.
type AccountsTile struct {
	InReadScope int64 `json:"in_read_scope"`
}

// CountRow is the number of live rows of one public family in one provider
// and region. Global rows have region "".
type CountRow struct {
	Family   string `json:"family"`
	Provider string `json:"provider"`
	Region   string `json:"region"`
	Live     int64  `json:"live"`
}

// TagGapRow is the tag evidence of one (family, provider) pair summed over
// regions. Unknown and Untagged are present only for supported pairs.
type TagGapRow struct {
	Family     string `json:"family"`
	Provider   string `json:"provider"`
	Capability string `json:"capability" enums:"supported,not_collected,not_applicable"`
	Live       int64  `json:"live"`
	Unknown    *int64 `json:"unknown,omitempty"`
	Untagged   *int64 `json:"untagged,omitempty"`
}

// SyncTile is the round summary of the accounts the caller reads whole.
// Summary is null when no such account exists.
type SyncTile struct {
	WholeAccountAccounts int64              `json:"whole_account_accounts"`
	Summary              *runs.RoundSummary `json:"summary" extensions:"x-nullable"`
}

// Response is the overview. Counts and TagGaps are [] (never null) in
// inline mode and null in separate mode; Sync is null without both
// assets:sync:read and assets:resource:read.
type Response struct {
	AsOf          history.Instant       `json:"as_of" swaggertype:"string" format:"date-time"`
	CountsMode    string                `json:"counts_mode" enums:"inline,separate"`
	Accounts      AccountsTile          `json:"accounts"`
	Counts        []CountRow            `json:"counts" extensions:"x-nullable"`
	TagGaps       []TagGapRow           `json:"tag_gaps" extensions:"x-nullable"`
	Sync          *SyncTile             `json:"sync" extensions:"x-nullable"`
	RecentChanges history.RecentChanges `json:"recent_changes"`
	History       history.HistoryFacts  `json:"history"`
}
