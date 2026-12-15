package deploy

import "time"

// Deployment actions and statuses (docker_compose_deployments CHECK values).
const (
	ActionUp   = "up"
	ActionPull = "pull"
	ActionDown = "down"

	StatusPending   = "pending"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"

	// ModeTeardown stops the project and removes its delivered files;
	// ModeDetach only removes the application from Optimus.
	ModeTeardown = "teardown"
	ModeDetach   = "detach"
)

// CreateRequest starts a deployment. CommitSHA applies to up only (branch
// HEAD when empty). RemoveVolumes applies to down only and requires
// ConfirmProject to equal the project name.
type CreateRequest struct {
	Action         string `json:"action"          binding:"required,oneof=up pull down"`
	CommitSHA      string `json:"commit_sha"      binding:"omitempty,len=40,hexadecimal"`
	RemoveVolumes  bool   `json:"remove_volumes"`
	ConfirmProject string `json:"confirm_project" binding:"max=63"`
}

// DeleteRequest deletes an application. Mode defaults to teardown.
type DeleteRequest struct {
	Mode           string `form:"mode"            binding:"omitempty,oneof=teardown detach"`
	RemoveVolumes  bool   `form:"remove_volumes"`
	ConfirmProject string `form:"confirm_project" binding:"max=63"`
}

// DeleteResult reports what deletion left behind. LeftoverNote is true for a
// teardown: the managed directory itself is never removed, so runtime data
// such as relative bind mounts stays on the host.
type DeleteResult struct {
	LeftoverNote bool `json:"leftover_note"`
}

// Summary is one deployment without its output.
type Summary struct {
	ID            uint64     `json:"id"`
	AppID         uint64     `json:"app_id"`
	Action        string     `json:"action"`
	CommitSHA     string     `json:"commit_sha"`
	RemoveVolumes bool       `json:"remove_volumes"`
	Status        string     `json:"status"`
	Error         string     `json:"error"`
	ActorUserID   *uint64    `json:"actor_user_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

// Detail adds the redacted output and the recorded project shape.
type Detail struct {
	Summary
	Output   string            `json:"output"`
	Services map[string]string `json:"services"`
	Volumes  []string          `json:"volumes"`
	Manifest []string          `json:"manifest"`
}

type ListQuery struct {
	Page     int `form:"page,default=1"`
	PageSize int `form:"page_size,default=20"`
}

type ListResponse struct {
	Items    []Summary `json:"items"`
	Total    int64     `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
}
