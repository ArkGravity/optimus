package gitrepo

import "time"

// Summary is the public repository shape. Token material is never included.
type Summary struct {
	ID          uint64  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	URL         string  `json:"url"`
	AuthType    string  `json:"auth_type"`
	SSHKeyID    *uint64 `json:"ssh_key_id,omitempty"`
	SSHKeyName  string  `json:"ssh_key_name,omitempty"`
	Username    string  `json:"username"`
	HasToken    bool    `json:"has_token"`
	// HostKeyFingerprint is the pinned SSH host key (public data).
	HostKeyFingerprint string     `json:"host_key_fingerprint"`
	LastCheckedAt      *time.Time `json:"last_checked_at,omitempty"`
	LastCheckOK        *bool      `json:"last_check_ok,omitempty"`
	LastCheckError     string     `json:"last_check_error,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type Detail = Summary

// CreateRequest registers a repository. The service probes the remote before
// saving and stores the host key fingerprint it observed.
type CreateRequest struct {
	Name        string  `json:"name"        binding:"required,max=128"`
	Description string  `json:"description" binding:"max=4096"`
	URL         string  `json:"url"         binding:"required,max=512"`
	AuthType    string  `json:"auth_type"   binding:"required,oneof=none ssh_key token"`
	SSHKeyID    *uint64 `json:"ssh_key_id"`
	Username    string  `json:"username"    binding:"max=128"`
	Token       string  `json:"token"       binding:"max=4096"`
}

// UpdateRequest patches a repository. An omitted or empty Token keeps the
// stored token; switching to token auth requires a new Token.
type UpdateRequest struct {
	Name        *string `json:"name,omitempty"        binding:"omitempty,max=128"`
	Description *string `json:"description,omitempty" binding:"omitempty,max=4096"`
	URL         *string `json:"url,omitempty"         binding:"omitempty,max=512"`
	AuthType    *string `json:"auth_type,omitempty"   binding:"omitempty,oneof=none ssh_key token"`
	SSHKeyID    *uint64 `json:"ssh_key_id,omitempty"`
	Username    *string `json:"username,omitempty"    binding:"omitempty,max=128"`
	Token       *string `json:"token,omitempty"       binding:"omitempty,max=4096"`
}

type ListQuery struct {
	Page     int    `form:"page,default=1"`
	PageSize int    `form:"page_size,default=20"`
	Search   string `form:"search"`
}

type ListResponse struct {
	Items    []Summary `json:"items"`
	Total    int64     `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
}

// ProbeRequest checks submitted parameters without saving. RepoID is optional:
// when editing a token repository and Token is empty, the stored token is
// reused, but only for the saved URL.
type ProbeRequest struct {
	RepoID   *uint64 `json:"repo_id"`
	URL      string  `json:"url"       binding:"required,max=512"`
	AuthType string  `json:"auth_type" binding:"required,oneof=none ssh_key token"`
	SSHKeyID *uint64 `json:"ssh_key_id"`
	Username string  `json:"username"  binding:"max=128"`
	Token    string  `json:"token"     binding:"max=4096"`
}

// TestResult reports one remote check. Message is a fixed safe text.
type TestResult struct {
	OK            bool      `json:"ok"`
	Message       string    `json:"message,omitempty"`
	Branches      []string  `json:"branches,omitempty"`
	DefaultBranch string    `json:"default_branch,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
	// HostKeyFingerprint is what an SSH server presented.
	HostKeyFingerprint string `json:"host_key_fingerprint,omitempty"`
}

// BranchesResult lists advertised branches.
type BranchesResult struct {
	Branches      []string `json:"branches"`
	DefaultBranch string   `json:"default_branch"`
}

// ComposeDirsResult lists directories holding a Compose file at branch HEAD.
type ComposeDirsResult struct {
	Branch string   `json:"branch"`
	Dirs   []string `json:"dirs"`
}
