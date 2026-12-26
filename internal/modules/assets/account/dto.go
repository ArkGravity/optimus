package account

import (
	"encoding/json"
	"time"
)

type Summary struct {
	ID                uint64     `json:"id"`
	Name              string     `json:"name"`
	Provider          string     `json:"provider"`
	ProjectID         string     `json:"project_id"`
	ExternalAccountID string     `json:"external_account_id"`
	ScopeRevision     int64      `json:"scope_revision"`
	CloudKeyID        uint64     `json:"cloudkey_id"`
	CloudKeyName      string     `json:"cloudkey_name"`
	RegionsCount      int        `json:"regions_count"`
	Enabled           bool       `json:"enabled"`
	LastSyncAt        *time.Time `json:"last_sync_at,omitempty"`
	LastSyncStatus    string     `json:"last_sync_status,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	// Limited marks a summary for a caller without detail access. Limited rows
	// serialise only id, name, provider and the three flags.
	Limited   bool `json:"limited"`
	CanSync   bool `json:"can_sync"`
	CanManage bool `json:"can_manage"`
	// CanViewSyncHistory is serialised only on the full summary: a
	// whole-account read grant, independent of CanManage.
	CanViewSyncHistory bool `json:"can_view_sync_history"`
	// LastRound is the latest non-skipped sync round, present only for a
	// caller holding assets:sync:read and assets:resource:read with a
	// whole-account read grant on the row.
	LastRound *LastRound `json:"last_round,omitempty"`
}

// LastRound is an account's latest non-skipped sync round head (admission
// order) with its derived state and coverage (null unless running, complete
// or partial).
type LastRound struct {
	RoundID   uint64    `json:"round_id"`
	State     string    `json:"state"`
	Coverage  *float64  `json:"coverage"`
	StartedAt time.Time `json:"started_at"`
}

// limit zeroes every field reserved for full detail readers.
func (s *Summary) limit() {
	s.Limited = true
	s.ProjectID = ""
	s.ExternalAccountID = ""
	s.CloudKeyID = 0
	s.CloudKeyName = ""
	s.RegionsCount = 0
	s.LastSyncAt = nil
	s.LastSyncStatus = ""
	s.ScopeRevision = 0
	s.Enabled = false
	s.CreatedAt = time.Time{}
	s.UpdatedAt = time.Time{}
	s.CanViewSyncHistory = false
	s.LastRound = nil
}

// limitedSummary is the only shape a limited row serialises to.
type limitedSummary struct {
	ID        uint64 `json:"id"`
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	Limited   bool   `json:"limited"`
	CanSync   bool   `json:"can_sync"`
	CanManage bool   `json:"can_manage"`
}

// summaryFields drops Summary's MarshalJSON so the full shape can be encoded.
type summaryFields Summary

func (s Summary) MarshalJSON() ([]byte, error) {
	if s.Limited {
		return json.Marshal(limitedSummary{ID: s.ID, Name: s.Name, Provider: s.Provider, Limited: true, CanSync: s.CanSync, CanManage: s.CanManage})
	}
	return json.Marshal(summaryFields(s))
}

type Detail struct {
	Summary
	EnabledRegions []string `json:"enabled_regions"`
	Description    string   `json:"description"`
}

// MarshalJSON is required because Summary's promoted MarshalJSON would
// otherwise drop the detail fields.
func (d Detail) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		summaryFields
		EnabledRegions []string `json:"enabled_regions"`
		Description    string   `json:"description"`
	}{summaryFields(d.Summary), d.EnabledRegions, d.Description})
}

type CreateRequest struct {
	Name           string   `json:"name"            binding:"required,min=1,max=128"`
	Provider       string   `json:"provider"        binding:"required"`
	ProjectID      string   `json:"project_id"`
	CloudKeyID     uint64   `json:"cloudkey_id"     binding:"required"`
	EnabledRegions []string `json:"enabled_regions" binding:"required,min=1,dive,min=1"`
	Enabled        *bool    `json:"enabled"`
	Description    string   `json:"description"     binding:"max=2000"`
}

type UpdateRequest struct {
	Provider       *string  `json:"provider,omitempty"`
	ProjectID      *string  `json:"project_id,omitempty"`
	CloudKeyID     *uint64  `json:"cloudkey_id,omitempty"`
	Name           *string  `json:"name,omitempty"            binding:"omitempty,min=1,max=128"`
	EnabledRegions []string `json:"enabled_regions,omitempty" binding:"omitempty,dive,min=1"`
	Enabled        *bool    `json:"enabled,omitempty"`
	Description    *string  `json:"description,omitempty"     binding:"omitempty,max=2000"`
}

type ListQuery struct {
	Q        string `form:"q"`
	Provider string `form:"provider"`
	Enabled  *bool  `form:"enabled"`
	Page     int    `form:"page,default=1"  binding:"min=1"`
	Size     int    `form:"size,default=20" binding:"min=1,max=200"`
}

type ListResponse struct {
	Items []Summary `json:"items"`
	Total int64     `json:"total"`
}
