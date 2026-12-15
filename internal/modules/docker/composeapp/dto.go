package composeapp

import "time"

// Summary is the public application shape. Environment values are never
// included; only the variable names are.
type Summary struct {
	ID                      uint64    `json:"id"`
	Name                    string    `json:"name"`
	Description             string    `json:"description"`
	RepoID                  uint64    `json:"repo_id"`
	RepoName                string    `json:"repo_name"`
	Branch                  string    `json:"branch"`
	Path                    string    `json:"path"`
	HostID                  uint64    `json:"host_id"`
	HostName                string    `json:"host_name"`
	ProjectName             string    `json:"project_name"`
	EnvKeys                 []string  `json:"env_keys"`
	EnvRevision             int       `json:"env_revision"`
	LastDeployedSHA         string    `json:"last_deployed_sha"`
	LastDeployedEnvRevision *int      `json:"last_deployed_env_revision,omitempty"`
	LastDeployStatus        string    `json:"last_deploy_status"`
	RuntimeState            string    `json:"runtime_state"`
	EverDeployed            bool      `json:"ever_deployed"`
	CreatedAt               time.Time `json:"created_at"`
	UpdatedAt               time.Time `json:"updated_at"`
}

type Detail = Summary

// CreateRequest registers an application. Environment variables are written
// separately through PutEnv.
type CreateRequest struct {
	Name        string `json:"name"         binding:"required,max=128"`
	Description string `json:"description"  binding:"max=4096"`
	RepoID      uint64 `json:"repo_id"      binding:"required"`
	Branch      string `json:"branch"       binding:"required,max=255"`
	Path        string `json:"path"         binding:"max=512"`
	HostID      uint64 `json:"host_id"      binding:"required"`
	ProjectName string `json:"project_name" binding:"required,max=63"`
}

// UpdateRequest patches an application. HostID and ProjectName are rejected
// once the application has ever been deployed.
type UpdateRequest struct {
	Name        *string `json:"name,omitempty"         binding:"omitempty,max=128"`
	Description *string `json:"description,omitempty"  binding:"omitempty,max=4096"`
	RepoID      *uint64 `json:"repo_id,omitempty"`
	Branch      *string `json:"branch,omitempty"       binding:"omitempty,max=255"`
	Path        *string `json:"path,omitempty"         binding:"omitempty,max=512"`
	HostID      *uint64 `json:"host_id,omitempty"`
	ProjectName *string `json:"project_name,omitempty" binding:"omitempty,max=63"`
}

type ListQuery struct {
	Page     int    `form:"page,default=1"`
	PageSize int    `form:"page_size,default=20"`
	Search   string `form:"search"`
	RepoID   uint64 `form:"repo_id"`
	HostID   uint64 `form:"host_id"`
}

type ListResponse struct {
	Items    []Summary `json:"items"`
	Total    int64     `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
}

// PutEnvRequest merges a change into the variable set: Unset keys are removed
// first, then Set keys are written. Values are write-only.
type PutEnvRequest struct {
	Set   map[string]string `json:"set"`
	Unset []string          `json:"unset"`
}

// EnvKeys is the only environment shape ever returned.
type EnvKeys struct {
	Keys     []string `json:"keys"`
	Revision int      `json:"revision"`
}

// FileEntry is one Compose file read from Git.
type FileEntry struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// FilesResponse lists the Compose files of the application directory at a
// resolved commit.
type FilesResponse struct {
	Ref   string      `json:"ref"`
	SHA   string      `json:"sha"`
	Path  string      `json:"path"`
	Files []FileEntry `json:"files"`
}

// ServiceStatus compares one compose service with the last deployment.
type ServiceStatus struct {
	Name          string   `json:"name"`
	ExpectedImage string   `json:"expected_image,omitempty"`
	Images        []string `json:"images"`
	Running       int      `json:"running"`
	Total         int      `json:"total"`
	Drift         bool     `json:"drift"`
}

// LastDeployment is the newest deployment row of the application.
type LastDeployment struct {
	ID         uint64     `json:"id"`
	Action     string     `json:"action"`
	Status     string     `json:"status"`
	CommitSHA  string     `json:"commit_sha"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// StatusResponse is the on-demand live status.
type StatusResponse struct {
	Status         string          `json:"status"`
	Reasons        []string        `json:"reasons"`
	HeadSHA        string          `json:"head_sha"`
	DeployedSHA    string          `json:"deployed_sha"`
	Services       []ServiceStatus `json:"services"`
	LastDeployment *LastDeployment `json:"last_deployment,omitempty"`
}
