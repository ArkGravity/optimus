package models

import (
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// UserGroup is a named set of users that asset access policies can target.
type UserGroup struct {
	ID          uint64 `gorm:"primaryKey"`
	Code        string `gorm:"size:64;not null"`
	Name        string `gorm:"size:128;not null"`
	Description string `gorm:"size:512;not null;default:''"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   gorm.DeletedAt `gorm:"index"`
}

func (UserGroup) TableName() string { return "user_groups" }

type UserGroupMember struct {
	GroupID   uint64 `gorm:"primaryKey"`
	UserID    uint64 `gorm:"primaryKey"`
	CreatedAt time.Time
}

func (UserGroupMember) TableName() string { return "user_group_members" }

// AssetAccessPolicy grants one subject (user, group or role) access to assets.
// Exactly one of UserID, GroupID and RoleID is set.
type AssetAccessPolicy struct {
	ID             uint64         `gorm:"primaryKey"`
	Name           string         `gorm:"size:128;not null"`
	Description    string         `gorm:"size:512;not null;default:''"`
	UserID         *uint64        `gorm:"column:user_id"`
	GroupID        *uint64        `gorm:"column:group_id"`
	RoleID         *uint64        `gorm:"column:role_id"`
	Kind           string         `gorm:"size:16;not null"`
	AccountMode    string         `gorm:"size:8;not null"`
	CloudAccountID *uint64        `gorm:"column:cloud_account_id"`
	Families       StringArray    `gorm:"type:text[];not null;default:'{}'"`
	Regions        StringArray    `gorm:"type:text[];not null;default:'{}'"`
	TagPresent     StringArray    `gorm:"type:text[];not null;default:'{}'"`
	NamePattern    *string        `gorm:"size:128"`
	TagExact       datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	Action         *string        `gorm:"size:16"`
	CreatedBy      *uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (AssetAccessPolicy) TableName() string { return "asset_access_policies" }
