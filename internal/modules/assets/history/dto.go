// Package history serves the read side of asset change records: the scoped
// change list, per-asset timelines and their coverage facts.
package history

import (
	"encoding/json"
	"time"
)

// instantLayout is the wire form of every history instant: UTC with exactly
// six fractional digits.
const instantLayout = "2006-01-02T15:04:05.000000Z"

// Instant is a timestamp that always marshals as UTC with microseconds.
type Instant time.Time

// MarshalJSON writes the instant as UTC "2006-01-02T15:04:05.000000Z".
func (i Instant) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(i).UTC().Format(instantLayout))
}

// UnmarshalJSON reads any RFC 3339 instant and keeps it in UTC.
func (i *Instant) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return err
	}
	*i = Instant(t.UTC())
	return nil
}

// SyncRef names the sync run and round that produced a sync change.
type SyncRef struct {
	Trigger string `json:"trigger" enums:"cron,manual"`
	RunID   uint64 `json:"run_id"`
	RoundID uint64 `json:"round_id"`
}

// ChangeItem is one readable change record. Name, AssetDeleted and
// CloudAccountName come from the current asset and account rows; every other
// field comes from the change row.
type ChangeItem struct {
	ID                 uint64          `json:"id"`
	AssetKey           string          `json:"asset_key"`
	Provider           string          `json:"provider"`
	Family             string          `json:"family"`
	NativeID           string          `json:"native_id"`
	Name               string          `json:"name"`
	CloudAccountID     uint64          `json:"cloud_account_id"`
	CloudAccountName   string          `json:"cloud_account_name"`
	Region             string          `json:"region"`
	Kind               string          `json:"kind"`
	Evidence           string          `json:"evidence"`
	Source             string          `json:"source"`
	ChangedFields      []string        `json:"changed_fields"` // never null
	Before             json.RawMessage `json:"before" swaggertype:"object" extensions:"x-nullable"`
	After              json.RawMessage `json:"after" swaggertype:"object" extensions:"x-nullable"`
	ProjectionVersion  int16           `json:"projection_version"`
	ObservedAt         Instant         `json:"observed_at" swaggertype:"string" format:"date-time"`
	PreviousObservedAt *Instant        `json:"previous_observed_at" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
	AssetDeletedAt     *Instant        `json:"asset_deleted_at" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
	AssetDeleted       bool            `json:"asset_deleted"`
	Sync               *SyncRef        `json:"sync" extensions:"x-nullable"`
}

// Window echoes the normalized absolute bounds of a change list.
type Window struct {
	Since Instant `json:"since" swaggertype:"string" format:"date-time"`
	Until Instant `json:"until" swaggertype:"string" format:"date-time"`
}

// HistoryFacts are configuration and installation facts that reveal no row.
// The stutter is intentional: the name is part of the phase contract.
//
//nolint:revive // intentional stutter, see above
type HistoryFacts struct {
	SchemaInstalledOn *string  `json:"schema_installed_on" swaggertype:"string" format:"date" extensions:"x-nullable"`
	RecordingEnabled  bool     `json:"recording_enabled"`
	RetentionDays     int      `json:"retention_days"`
	RetentionHorizon  *Instant `json:"retention_horizon" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
}

// ListResponse is one page of the change list.
type ListResponse struct {
	AsOf        Instant      `json:"as_of" swaggertype:"string" format:"date-time"`
	Window      Window       `json:"window"`
	Items       []ChangeItem `json:"items"`
	OlderCursor *string      `json:"older_cursor" extensions:"x-nullable"`
	NewerCursor *string      `json:"newer_cursor" extensions:"x-nullable"`
	History     HistoryFacts `json:"history"`
}

// UnitRef is the public identity of a sync unit.
type UnitRef struct {
	ResourceType string `json:"resource_type"`
	LocationType string `json:"location_type"`
	Location     string `json:"location"`
}

// UnitCoverage reports the recording coverage of the asset's sync unit.
type UnitCoverage struct {
	Unit               UnitRef  `json:"unit"`
	UnitKnown          bool     `json:"unit_known"`
	BaselineAt         *Instant `json:"baseline_at" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
	BaselineRunID      *uint64  `json:"baseline_run_id" extensions:"x-nullable"`
	GapOpenSince       *Instant `json:"gap_open_since" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
	PreviousGapEndedAt *Instant `json:"previous_gap_ended_at" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
}

// TimelineAsset identifies the asset a timeline belongs to.
type TimelineAsset struct {
	AssetKey string `json:"asset_key"`
	Name     string `json:"name"`
	Deleted  bool   `json:"deleted"`
}

// TimelineResponse is one page of an asset's change timeline.
type TimelineResponse struct {
	AsOf               Instant       `json:"as_of" swaggertype:"string" format:"date-time"`
	Asset              TimelineAsset `json:"asset"`
	Items              []ChangeItem  `json:"items"`
	OlderCursor        *string       `json:"older_cursor" extensions:"x-nullable"`
	NewerCursor        *string       `json:"newer_cursor" extensions:"x-nullable"`
	History            HistoryFacts  `json:"history"`
	EarliestRetainedAt *Instant      `json:"earliest_retained_at" swaggertype:"string" format:"date-time" extensions:"x-nullable"`
	Coverage           *UnitCoverage `json:"coverage" extensions:"x-nullable"`
}

// ListQuery binds the change-list parameters presence-aware: an absent
// parameter is nil, an explicit one (even empty) is validated.
type ListQuery struct {
	Since     *string `form:"since"`
	Until     *string `form:"until"`
	Provider  *string `form:"provider"`
	AccountID *string `form:"account_id"`
	Family    *string `form:"family"`
	Kind      *string `form:"kind"`
	Source    *string `form:"source"`
	Region    *string `form:"region"`
	Field     *string `form:"field"`
	Cursor    *string `form:"cursor"`
	Direction *string `form:"direction"`
	Size      *string `form:"size"`
}

// TimelineQuery binds the timeline parameters presence-aware.
type TimelineQuery struct {
	Cursor    *string `form:"cursor"`
	Direction *string `form:"direction"`
	Size      *string `form:"size"`
}
