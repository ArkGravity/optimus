package models

import (
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type AliyunInstance struct {
	ID                uint64         `gorm:"primaryKey"`
	CloudAccountID    uint64         `gorm:"column:cloud_account_id;not null"`
	InstanceID        string         `gorm:"column:instance_id;type:text;not null"`
	Name              string         `gorm:"type:text;not null;default:''"`
	InstanceType      string         `gorm:"type:text;not null;default:''"`
	NativeStatus      string         `gorm:"type:text;not null;default:''"`
	Region            string         `gorm:"type:text;not null"`
	Zone              string         `gorm:"type:text;not null;default:''"`
	NetworkInterfaces datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'"`
	// FirewallRefs is nil (NULL) until collected; an empty array means "observed: none".
	FirewallRefs   StringArray    `gorm:"column:firewall_refs;type:text[]"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	NativeDetails  datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AliyunInstance) TableName() string { return "aliyun_instances" }

type AliyunVPC struct {
	ID             uint64         `gorm:"primaryKey"`
	CloudAccountID uint64         `gorm:"column:cloud_account_id;not null"`
	NetworkID      string         `gorm:"column:network_id;type:text;not null"`
	NativeRef      string         `gorm:"type:text;not null;default:''"`
	Name           string         `gorm:"type:text;not null;default:''"`
	Region         string         `gorm:"type:text;not null"`
	CIDRBlocks     datatypes.JSON `gorm:"column:cidr_blocks;type:jsonb;not null;default:'[]'"`
	NativeStatus   string         `gorm:"type:text;not null;default:''"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	NativeDetails  datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AliyunVPC) TableName() string { return "aliyun_vpcs" }

type AliyunVSwitch struct {
	ID             uint64         `gorm:"primaryKey"`
	CloudAccountID uint64         `gorm:"column:cloud_account_id;not null"`
	SubnetID       string         `gorm:"column:subnet_id;type:text;not null"`
	NetworkRef     string         `gorm:"type:text;not null;default:''"`
	Name           string         `gorm:"type:text;not null;default:''"`
	Region         string         `gorm:"type:text;not null"`
	Zone           string         `gorm:"type:text;not null;default:''"`
	CIDRBlocks     datatypes.JSON `gorm:"column:cidr_blocks;type:jsonb;not null;default:'[]'"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	NativeDetails  datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AliyunVSwitch) TableName() string { return "aliyun_vswitches" }

type AliyunDatabase struct {
	ID                 uint64         `gorm:"primaryKey"`
	CloudAccountID     uint64         `gorm:"column:cloud_account_id;not null"`
	DatabaseID         string         `gorm:"column:database_id;type:text;not null"`
	Name               string         `gorm:"type:text;not null;default:''"`
	Product            string         `gorm:"type:text;not null;default:''"`
	Engine             string         `gorm:"type:text;not null;default:''"`
	EngineVersion      string         `gorm:"type:text;not null;default:''"`
	InstanceClass      string         `gorm:"type:text;not null;default:''"`
	NativeStatus       string         `gorm:"type:text;not null;default:''"`
	Region             string         `gorm:"type:text;not null"`
	Zone               string         `gorm:"type:text;not null;default:''"`
	Endpoints          datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'"`
	StorageGB          *int64         `gorm:"column:storage_gb"`
	HAMode             *string        `gorm:"column:ha_mode;type:text"`
	PubliclyAccessible *bool
	// Relation refs are nil (NULL) until collected; empty means "observed: none".
	NetworkRef     *string        `gorm:"column:network_ref;type:text"`
	SubnetRefs     StringArray    `gorm:"column:subnet_refs;type:text[]"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	NativeDetails  datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AliyunDatabase) TableName() string { return "aliyun_databases" }

type AliyunSecurityGroup struct {
	ID             uint64         `gorm:"primaryKey"`
	CloudAccountID uint64         `gorm:"column:cloud_account_id;not null"`
	FirewallID     string         `gorm:"column:firewall_id;type:text;not null"`
	Name           string         `gorm:"type:text;not null;default:''"`
	NetworkRef     string         `gorm:"type:text;not null;default:''"`
	Region         string         `gorm:"type:text;not null"`
	Description    string         `gorm:"type:text;not null;default:''"`
	InboundRules   datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'"`
	OutboundRules  datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	NativeDetails  datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AliyunSecurityGroup) TableName() string { return "aliyun_security_groups" }
