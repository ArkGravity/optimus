package models

import "time"

// CredentialGitRepo stores a Git repository connection shared by features.
// TokenEnc is vault-encrypted; SSH repositories reference an SSH key.
type CredentialGitRepo struct {
	ID                 uint64 `gorm:"primaryKey"`
	Name               string `gorm:"size:128;not null"`
	Description        string `gorm:"type:text;not null;default:''"`
	URL                string `gorm:"column:url;size:512;not null"`
	AuthType           string `gorm:"column:auth_type;size:16;not null"`
	SSHKeyID           *uint64
	Username           string  `gorm:"size:128;not null;default:''"`
	TokenEnc           []byte  `gorm:"column:token_enc"`
	HostKeyFingerprint *string `gorm:"column:host_key_fingerprint;size:128"`
	LastCheckedAt      *time.Time
	LastCheckOK        *bool  `gorm:"column:last_check_ok"`
	LastCheckError     string `gorm:"column:last_check_error;type:text;not null;default:''"`
	CreatedByUserID    *uint64
	CreatedAt          time.Time
	UpdatedAt          time.Time

	SSHKey *CredentialSSHKey `gorm:"foreignKey:SSHKeyID;references:ID"`
}

func (CredentialGitRepo) TableName() string { return "credentials_git_repos" }
