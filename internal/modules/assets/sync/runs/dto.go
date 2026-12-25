package runs

import "time"

type Summary struct {
	ID                uint64     `json:"id"`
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
	Page         int    `form:"page,default=1" binding:"min=1"`
	Size         int    `form:"size,default=20" binding:"min=1,max=200"`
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
	Page         int
	Size         int
}

type ListResponse struct {
	Items []Summary `json:"items"`
	Total int64     `json:"total"`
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

type HealthResponse struct {
	Items    []HealthItem   `json:"items"`
	Total    int64          `json:"total"`
	Planning []PlanningItem `json:"planning"`
}
