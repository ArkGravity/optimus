package runs

import "time"

// Summary is one run. Status is the stored value; State is derived at the
// response's as_of: running | interrupted | success | failed | skipped, where
// interrupted is a running run past its expiry or a failure with 43211.
type Summary struct {
	ID                uint64     `json:"id"`
	ParentRunID       *uint64    `json:"parent_run_id"`
	CloudAccountID    uint64     `json:"cloud_account_id"`
	CloudAccountName  string     `json:"cloud_account_name,omitempty"`
	Provider          string     `json:"provider"`
	LocationType      string     `json:"location_type"`
	Location          string     `json:"location"`
	ScopeRevision     int64      `json:"scope_revision"`
	Region            string     `json:"region"`
	ResourceType      string     `json:"resource_type"`
	StartedAt         time.Time  `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	Status            string     `json:"status"`
	State             string     `json:"state"`
	ItemsSeen         int32      `json:"items_seen"`
	ItemsSoftDeleted  int32      `json:"items_softdeleted"`
	Error             string     `json:"error,omitempty"`
	ErrorCode         int32      `json:"error_code,omitempty"`
	Trigger           string     `json:"trigger"`
	TriggeredByUserID *uint64    `json:"triggered_by_user_id,omitempty"`
}

type ListQuery struct {
	Provider     string `form:"provider"`
	LocationType string `form:"location_type"`
	Location     string `form:"location"`
	AccountID    uint64 `form:"account_id"`
	ResourceType string `form:"resource_type"`
	Status       string `form:"status"`
	StartedAfter string `form:"started_after"`
	// RoundID is a pointer so an explicit round_id=0 (no head) is told from
	// an omitted one.
	RoundID *uint64 `form:"round_id"`
	// FocusRun is presence-aware: an explicit empty, zero or malformed value
	// is a validation error, never treated as absent.
	FocusRun *string `form:"focus_run"`
	Page     int     `form:"page,default=1" binding:"min=1"`
	Size     int     `form:"size,default=20" binding:"min=1,max=200"`
}

// ListFilter is the validated repository input. StartedAfter is parsed once by
// the service so persistence cannot silently ignore an invalid timestamp.
type ListFilter struct {
	Provider     string
	LocationType string
	Location     string
	AccountID    uint64
	ResourceType string
	Status       string
	StartedAfter *time.Time
	// RoundID, when HasRoundID, keeps a visible planning head and its
	// children; any other id, zero included, yields an empty page.
	RoundID    uint64
	HasRoundID bool
	// FocusRun, when HasFocus, asks for the page holding that run under the
	// same scope and filters; the requested Page is then ignored.
	FocusRun uint64
	HasFocus bool
	Page     int
	Size     int
}

// ListPage is a page of runs derived at AsOf. Page is the page returned:
// the requested one, or with a focus the focused run's page (page 1 when the
// run is unavailable). Focused is set only when a focus was requested.
type ListPage struct {
	Items   []Summary
	Total   int64
	AsOf    time.Time
	Page    int
	Focused *bool
}

// ListResponse is the sync-runs page. page is always present; focused only
// when focus_run was requested: true when the run is on the returned page,
// false when it is purged, out of scope, filtered out or in another round.
type ListResponse struct {
	Items   []Summary `json:"items"`
	Total   int64     `json:"total"`
	AsOf    time.Time `json:"as_of"`
	Page    int       `json:"page"`
	Focused *bool     `json:"focused,omitempty" extensions:"x-nullable"`
}

// HealthQuery is the sync health request. resource_type excludes planning,
// which the response reports in its own array.
type HealthQuery struct {
	AccountID    uint64 `form:"account_id"`
	Provider     string `form:"provider"`
	ResourceType string `form:"resource_type"`
	State        string `form:"state"`
	Page         int    `form:"page,default=1"`
	Size         int    `form:"size,default=20"`
}

// HealthFilter is the validated repository input for sync health.
type HealthFilter struct {
	AccountID    uint64
	Provider     string
	ResourceType string
	State        string
	Page         int
	Size         int
}

// HealthAttempt is the newest non-skipped run of a unit. ErrorCode is set
// only when the run failed; error text is never exposed.
type HealthAttempt struct {
	RunID      uint64     `json:"run_id"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Status     string     `json:"status"`
	ErrorCode  *int32     `json:"error_code"`
}

// HealthSuccess is the newest successful run of a unit within retention.
type HealthSuccess struct {
	RunID            uint64    `json:"run_id"`
	FinishedAt       time.Time `json:"finished_at"`
	ItemsSeen        int64     `json:"items_seen"`
	ItemsSoftDeleted int64     `json:"items_softdeleted"`
}

// HealthItem is one collection unit (account, current scope revision,
// resource type, location) with its derived state:
// ok | empty | failed | running | interrupted.
type HealthItem struct {
	CloudAccountID   uint64         `json:"cloud_account_id"`
	CloudAccountName string         `json:"cloud_account_name"`
	Provider         string         `json:"provider"`
	ScopeRevision    int64          `json:"scope_revision"`
	ResourceType     string         `json:"resource_type"`
	LocationType     string         `json:"location_type"`
	Location         string         `json:"location"`
	Region           string         `json:"region"`
	State            string         `json:"state"`
	LastAttempt      HealthAttempt  `json:"last_attempt"`
	LastSuccess      *HealthSuccess `json:"last_success"`
}

// PlanningItem is an account's newest planning run at its current scope
// revision. State is planned | failed | running | interrupted.
type PlanningItem struct {
	CloudAccountID   uint64     `json:"cloud_account_id"`
	CloudAccountName string     `json:"cloud_account_name"`
	Provider         string     `json:"provider"`
	ScopeRevision    int64      `json:"scope_revision"`
	RunID            uint64     `json:"run_id"`
	StartedAt        time.Time  `json:"started_at"`
	FinishedAt       *time.Time `json:"finished_at"`
	Status           string     `json:"status"`
	State            string     `json:"state"`
	ErrorCode        *int32     `json:"error_code"`
}

// HealthPage is a sync health page derived at AsOf.
type HealthPage struct {
	Items    []HealthItem
	Total    int64
	Planning []PlanningItem
	AsOf     time.Time
}

type HealthResponse struct {
	Items    []HealthItem   `json:"items"`
	Total    int64          `json:"total"`
	Planning []PlanningItem `json:"planning"`
	AsOf     time.Time      `json:"as_of"`
}

// Round states, derived at the response's as_of (spec §Round state). The
// RoundState prefix keeps them apart from the RoundPlanning DTO.
const (
	RoundStateLegacy              = "legacy"
	RoundStateSkipped             = "skipped"
	RoundStatePlanning            = "planning"
	RoundStatePlanningInterrupted = "planning_interrupted"
	RoundStatePlanningFailed      = "planning_failed"
	RoundStateRunning             = "running"
	RoundStateComplete            = "complete"
	RoundStatePartial             = "partial"
)

// RoundsQuery is the sync rounds list request. Skipped defaults to true.
type RoundsQuery struct {
	AccountID uint64 `form:"account_id"`
	Provider  string `form:"provider"`
	State     string `form:"state"`
	Latest    bool   `form:"latest"`
	Skipped   *bool  `form:"skipped"`
	Page      int    `form:"page,default=1"`
	Size      int    `form:"size,default=20"`
}

// RoundsFilter is the validated repository input for the rounds list.
type RoundsFilter struct {
	AccountID       uint64
	Provider, State string
	Latest, Skipped bool
	Page, Size      int
}

// RoundPlanning is the planning head's factual outcome. ErrorCode is set only
// when planning failed.
type RoundPlanning struct {
	Status     string     `json:"status"`
	FinishedAt *time.Time `json:"finished_at"`
	ErrorCode  *int32     `json:"error_code"`
}

// RoundItem is one round (a planning head) with its derived state and unit
// counts. Succeeded includes Empty. Coverage is succeeded/planned for
// running (progress), complete and partial rounds, otherwise null.
type RoundItem struct {
	RoundID          uint64        `json:"round_id"`
	CloudAccountID   uint64        `json:"cloud_account_id"`
	CloudAccountName string        `json:"cloud_account_name"`
	Provider         string        `json:"provider"`
	ScopeRevision    int64         `json:"scope_revision"`
	CurrentRevision  int64         `json:"current_revision"`
	Trigger          string        `json:"trigger"`
	StartedAt        time.Time     `json:"started_at"`
	FinishedAt       *time.Time    `json:"finished_at"`
	Planning         RoundPlanning `json:"planning"`
	State            string        `json:"state"`
	CloseReason      *string       `json:"close_reason"`
	Planned          int64         `json:"planned"`
	Succeeded        int64         `json:"succeeded"`
	Empty            int64         `json:"empty"`
	Failed           int64         `json:"failed"`
	Running          int64         `json:"running"`
	Interrupted      int64         `json:"interrupted"`
	Pending          int64         `json:"pending"`
	Omitted          int64         `json:"omitted"`
	Coverage         *float64      `json:"coverage"`
}

// RoundUnit is one planned identity of a round with its outcome:
// ok | empty | failed | running | interrupted | pending | omitted.
type RoundUnit struct {
	Identity   string     `json:"identity"`
	Region     string     `json:"region"`
	Zone       string     `json:"zone"`
	State      string     `json:"state"`
	RunID      *uint64    `json:"run_id"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	ItemsSeen  *int32     `json:"items_seen"`
	ErrorCode  *int32     `json:"error_code"`
}

// RoundDetail is a round with its units in plan order and any child runs
// outside the plan (expected empty).
type RoundDetail struct {
	RoundItem
	AsOf          time.Time   `json:"as_of"`
	Units         []RoundUnit `json:"units"`
	UnplannedRuns []Summary   `json:"unplanned_runs"`
}

// RoundsPage is a page of rounds derived at AsOf.
type RoundsPage struct {
	AsOf  time.Time   `json:"as_of"`
	Items []RoundItem `json:"items"`
	Total int64       `json:"total"`
}
