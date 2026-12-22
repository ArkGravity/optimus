package models

import (
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// DockerComposeApp binds a repository directory to a Docker host project.
type DockerComposeApp struct {
	ID          uint64 `gorm:"primaryKey"`
	Name        string `gorm:"size:128;not null"`
	Description string `gorm:"type:text;not null;default:''"`
	// RepoID is NULL in the database only for soft-deleted applications whose
	// repository was deleted later; such rows are never loaded.
	RepoID                  uint64      `gorm:"column:repo_id"`
	Branch                  string      `gorm:"size:255;not null"`
	Path                    string      `gorm:"size:512;not null;default:'.'"`
	HostID                  uint64      `gorm:"column:host_id;not null"`
	ProjectName             string      `gorm:"column:project_name;size:63;not null"`
	EnvEnc                  []byte      `gorm:"column:env_enc"`
	EnvKeys                 StringArray `gorm:"column:env_keys;type:text[];not null;default:'{}'"`
	EnvRevision             int         `gorm:"column:env_revision;not null;default:0"`
	LastDeployedSHA         string      `gorm:"column:last_deployed_sha;size:64;not null;default:''"`
	LastDeployedEnvRevision *int        `gorm:"column:last_deployed_env_revision"`
	LastDeployStatus        string      `gorm:"column:last_deploy_status;size:16;not null;default:''"`
	RuntimeState            string      `gorm:"column:runtime_state;size:16;not null;default:'not_deployed'"`
	EverDeployed            bool        `gorm:"column:ever_deployed;not null;default:false"`
	// DeployedRepoID, DeployedBranch and DeployedPath are the source of the
	// files last delivered to the host; nil until the first delivery.
	DeployedRepoID  *uint64 `gorm:"column:deployed_repo_id"`
	DeployedBranch  *string `gorm:"column:deployed_branch;size:255"`
	DeployedPath    *string `gorm:"column:deployed_path;size:512"`
	CreatedByUserID *uint64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       gorm.DeletedAt `gorm:"index"`

	Repo *CredentialGitRepo `gorm:"foreignKey:RepoID;references:ID"`
	Host *DockerHost        `gorm:"foreignKey:HostID;references:ID"`
}

func (DockerComposeApp) TableName() string { return "docker_compose_apps" }

// DockerComposeDeployment records one up/pull/down run of a compose application.
type DockerComposeDeployment struct {
	ID            uint64 `gorm:"primaryKey"`
	AppID         uint64 `gorm:"column:app_id;not null"`
	Action        string `gorm:"size:16;not null"`
	CommitSHA     string `gorm:"column:commit_sha;size:64;not null;default:''"`
	RemoveVolumes bool   `gorm:"column:remove_volumes;not null;default:false"`
	Status        string `gorm:"size:16;not null"`
	// Services is a JSON object {"<service>": "<image>"} recorded by up.
	Services datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	// Volumes is a JSON array of named, non-external volume names.
	Volumes datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'"`
	// Manifest is a JSON array of the relative file paths an up delivered to
	// the managed directory (from composefs.Pack); it never includes ".env".
	Manifest    datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'"`
	Output      string         `gorm:"type:text;not null;default:''"`
	Error       string         `gorm:"type:text;not null;default:''"`
	ActorUserID *uint64
	CreatedAt   time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

func (DockerComposeDeployment) TableName() string { return "docker_compose_deployments" }
