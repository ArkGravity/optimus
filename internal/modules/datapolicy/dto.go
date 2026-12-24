// Package datapolicy administers asset data policies: who (a user, user group
// or role) may read which asset families on which cloud accounts, and which
// account actions they may run. Grants are resolved per request by
// assets/scope; nothing here touches the RBAC permission cache.
package datapolicy

import "time"

// Subject types.
const (
	SubjectUser  = "user"
	SubjectGroup = "group"
	SubjectRole  = "role"
)

// Grant sources reported by Effective.
const (
	SourceDirect = "direct"
	SourceGroup  = "group"
	SourceRole   = "role"
)

// PolicyInput is the create, update and preview payload. Update replaces the
// whole policy.
type PolicyInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// SubjectType is user, group or role.
	SubjectType string `json:"subject_type"`
	SubjectID   uint64 `json:"subject_id"`
	// Kind is resource_read or account_action.
	Kind string `json:"kind"`
	// AccountMode is one (CloudAccountID required) or all (every account,
	// including accounts added later; requires ConfirmAllAccounts).
	AccountMode    string            `json:"account_mode"`
	CloudAccountID *uint64           `json:"cloud_account_id"`
	Families       []string          `json:"families"`
	Regions        []string          `json:"regions"`
	NamePattern    string            `json:"name_pattern"`
	TagExact       map[string]string `json:"tag_exact"`
	TagPresent     []string          `json:"tag_present"`
	// Action is operate or manage (account_action only).
	Action             string `json:"action"`
	ConfirmAllAccounts bool   `json:"confirm_all_accounts"`
	// ExpectedUpdatedAt is the updated_at of the version the editor opened.
	// Update requires it and refuses a stale value with 46103, so a full
	// save never overwrites a change committed after the form was opened.
	// Create and preview ignore it.
	ExpectedUpdatedAt *time.Time `json:"expected_updated_at,omitempty"`
}

// PolicyView is one policy as administrators see it.
type PolicyView struct {
	ID             uint64            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	SubjectType    string            `json:"subject_type"`
	SubjectID      uint64            `json:"subject_id"`
	SubjectName    string            `json:"subject_name"`
	Kind           string            `json:"kind"`
	AccountMode    string            `json:"account_mode"`
	CloudAccountID *uint64           `json:"cloud_account_id"`
	AccountName    string            `json:"account_name"`
	Families       []string          `json:"families"`
	Regions        []string          `json:"regions"`
	NamePattern    string            `json:"name_pattern"`
	TagExact       map[string]string `json:"tag_exact"`
	TagPresent     []string          `json:"tag_present"`
	Action         string            `json:"action"`
	CreatedBy      *uint64           `json:"created_by"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// ListQuery filters the policy list; zero fields do not filter. SubjectID
// requires SubjectType.
type ListQuery struct {
	SubjectType string `form:"subject_type"`
	SubjectID   uint64 `form:"subject_id"`
	AccountID   uint64 `form:"account_id"`
	Kind        string `form:"kind"`
}

// AccountOption is a live cloud account offered by the policy form. It is
// unscoped: data-policy administrators pick from every live account.
type AccountOption struct {
	ID             uint64   `json:"id"`
	Name           string   `json:"name"`
	Provider       string   `json:"provider"`
	EnabledRegions []string `json:"enabled_regions"`
}

// SubjectOption is a live user, group or role offered by the policy form.
type SubjectOption struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
}

// PreviewCounts holds, per family of the candidate, the number of active
// assets it would match within the editor's own read scope. Families the
// candidate does not include are omitted.
type PreviewCounts struct {
	Instance *int64 `json:"instance,omitempty"`
	Network  *int64 `json:"network,omitempty"`
	Firewall *int64 `json:"firewall,omitempty"`
	Database *int64 `json:"database,omitempty"`
}

type PreviewResult struct {
	Counts PreviewCounts `json:"counts"`
}

// EffectiveGrant is one policy that applies to a user, with its source.
type EffectiveGrant struct {
	Policy PolicyView `json:"policy"`
	// Source is direct, group or role.
	Source     string `json:"source"`
	SourceName string `json:"source_name"`
}

// IDResponse is the trimmed write response.
type IDResponse struct {
	ID uint64 `json:"id"`
}
