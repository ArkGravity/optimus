package models

import (
	"net"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type CloudAccount struct {
	ID                uint64 `gorm:"primaryKey"`
	Name              string `gorm:"size:128;not null"`
	Provider          string `gorm:"size:16;not null"`
	ProjectID         string `gorm:"type:text;not null;default:''"`
	ExternalAccountID string `gorm:"type:text;not null;default:''"`
	ScopeRevision     int64  `gorm:"not null;default:1"`
	// Only deleted rows may have a NULL reference, represented as zero here.
	CloudKeyID     uint64      `gorm:"column:cloudkey_id;index"`
	EnabledRegions StringArray `gorm:"type:text[];not null"`
	Enabled        bool        `gorm:"not null"`
	Description    string      `gorm:"type:text;not null;default:''"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      gorm.DeletedAt `gorm:"index"`
}

func (CloudAccount) TableName() string { return "cloud_accounts" }

type AWSInstance struct {
	ID               uint64  `gorm:"primaryKey"`
	CloudAccountID   uint64  `gorm:"column:cloud_account_id;not null"`
	Region           string  `gorm:"size:32;not null"`
	InstanceID       string  `gorm:"column:instance_id;size:32;not null"`
	Name             string  `gorm:"type:text;not null;default:''"`
	InstanceType     string  `gorm:"size:32;not null;default:''"`
	State            string  `gorm:"size:16;not null;default:''"`
	PrivateIP        *net.IP `gorm:"type:inet"`
	PublicIP         *net.IP `gorm:"type:inet"`
	VPCID            string  `gorm:"column:vpc_id;size:32;not null;default:''"`
	SubnetID         string  `gorm:"column:subnet_id;size:32;not null;default:''"`
	AvailabilityZone string  `gorm:"size:32;not null;default:''"`
	LaunchTime       *time.Time
	// FirewallRefs is nil (NULL) until collected; an empty array means "observed: none".
	FirewallRefs   StringArray    `gorm:"column:firewall_refs;type:text[]"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AWSInstance) TableName() string { return "aws_instances" }

type AWSVPC struct {
	ID             uint64         `gorm:"primaryKey"`
	CloudAccountID uint64         `gorm:"column:cloud_account_id;not null"`
	Region         string         `gorm:"size:32;not null"`
	VPCID          string         `gorm:"column:vpc_id;size:32;not null"`
	Name           string         `gorm:"type:text;not null;default:''"`
	CIDRBlock      *string        `gorm:"column:cidr_block;type:cidr"`
	IsDefault      bool           `gorm:"not null;default:false"`
	State          string         `gorm:"size:16;not null;default:''"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AWSVPC) TableName() string { return "aws_vpcs" }

type AWSSubnet struct {
	ID               uint64         `gorm:"primaryKey"`
	CloudAccountID   uint64         `gorm:"column:cloud_account_id;not null"`
	Region           string         `gorm:"size:32;not null"`
	SubnetID         string         `gorm:"column:subnet_id;size:32;not null"`
	VPCID            string         `gorm:"column:vpc_id;size:32;not null"`
	CIDRBlock        *string        `gorm:"column:cidr_block;type:cidr"`
	AvailabilityZone string         `gorm:"size:32;not null;default:''"`
	Name             string         `gorm:"type:text;not null;default:''"`
	Tags             datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt       time.Time      `gorm:"not null"`
	TagsObservedAt   *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AWSSubnet) TableName() string { return "aws_subnets" }

type AWSDatabase struct {
	ID                 uint64 `gorm:"primaryKey"`
	CloudAccountID     uint64 `gorm:"column:cloud_account_id;not null"`
	Region             string `gorm:"size:32;not null"`
	DBInstanceID       string `gorm:"column:db_instance_id;size:64;not null"`
	Engine             string `gorm:"size:32;not null;default:''"`
	EngineVersion      string `gorm:"size:32;not null;default:''"`
	InstanceClass      string `gorm:"size:32;not null;default:''"`
	Status             string `gorm:"size:32;not null;default:''"`
	Endpoint           string `gorm:"type:text;not null;default:''"`
	Port               *int32
	MultiAZ            bool   `gorm:"column:multi_az;not null;default:false"`
	PubliclyAccessible bool   `gorm:"not null;default:false"`
	StorageGB          *int32 `gorm:"column:storage_gb"`
	// Relation refs are nil (NULL) until collected; empty means "observed: none".
	NetworkRef     *string        `gorm:"column:network_ref;type:text"`
	SubnetRefs     StringArray    `gorm:"column:subnet_refs;type:text[]"`
	FirewallRefs   StringArray    `gorm:"column:firewall_refs;type:text[]"`
	Tags           datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt     time.Time      `gorm:"not null"`
	TagsObservedAt *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (AWSDatabase) TableName() string { return "aws_databases" }

type AssetsSyncRun struct {
	ID                uint64 `gorm:"primaryKey"`
	CloudAccountID    uint64 `gorm:"column:cloud_account_id;not null"`
	Provider          string `gorm:"size:16;not null"`
	LocationType      string `gorm:"size:16;not null"`
	Location          string `gorm:"type:text;not null"`
	ScopeRevision     int64  `gorm:"not null"`
	Region            string `gorm:"size:32;not null"`
	ResourceType      string `gorm:"size:16;not null"`
	StartedAt         time.Time
	FinishedAt        *time.Time
	Status            string `gorm:"size:16;not null"`
	ItemsSeen         int32  `gorm:"not null;default:0"`
	ItemsSoftDeleted  int32  `gorm:"column:items_softdeleted;not null;default:0"`
	Error             string `gorm:"type:text;not null;default:''"`
	ErrorCode         int32  `gorm:"not null;default:0"`
	Trigger           string `gorm:"size:16;not null"`
	TriggeredByUserID *uint64
	CreatedAt         time.Time
	// Round columns (00027). Pointers so gorm writes NULL, never '{}' or 0;
	// RoundVersion NULL marks legacy provenance.
	ParentRunID  *uint64      `gorm:"column:parent_run_id"`
	PlannedUnits *StringArray `gorm:"column:planned_units;type:text[]"`
	Attempt      *int64       `gorm:"column:attempt"`
	ExpiresAt    *time.Time   `gorm:"column:expires_at"`
	ClosedAt     *time.Time   `gorm:"column:closed_at"`
	CloseReason  *string      `gorm:"column:close_reason;size:24"`
	RoundVersion *int16       `gorm:"column:round_version"`
	// PlanID references the head's deduplicated plan (00030); it and
	// PlannedUnits are mutually exclusive, and the effective plan is the
	// referenced units, else PlannedUnits.
	PlanID *uint64 `gorm:"column:plan_id"`
	// Final round counts, set (all six) by the statement that closes a
	// planning head; NULL means reads derive the counts live.
	FinalPlanned     *int32 `gorm:"column:final_planned"`
	FinalSucceeded   *int32 `gorm:"column:final_succeeded"`
	FinalEmpty       *int32 `gorm:"column:final_empty"`
	FinalFailed      *int32 `gorm:"column:final_failed"`
	FinalInterrupted *int32 `gorm:"column:final_interrupted"`
	FinalOmitted     *int32 `gorm:"column:final_omitted"`
}

func (AssetsSyncRun) TableName() string { return "assets_sync_runs" }

// AssetsSyncPlan is one deduplicated, immutable round plan (00030). It is
// found by PlanHash (runs.PlanHash of the canonical units) and deleted only
// once no head references it.
type AssetsSyncPlan struct {
	ID       uint64      `gorm:"column:id;primaryKey"`
	PlanHash []byte      `gorm:"column:plan_hash"`
	Units    StringArray `gorm:"column:units;type:text[]"`
}

func (AssetsSyncPlan) TableName() string { return "assets_sync_plans" }

// AssetsSyncUnit is the per-(account, canonical unit) fence and recording
// state; it is never pruned with runs.
type AssetsSyncUnit struct {
	CloudAccountID  uint64 `gorm:"column:cloud_account_id;primaryKey;autoIncrement:false"`
	ResourceType    string `gorm:"size:16;primaryKey"`
	LocationType    string `gorm:"size:16;primaryKey"`
	Location        string `gorm:"type:text;primaryKey"`
	Region          string `gorm:"size:64;not null;default:''"`
	Zone            string `gorm:"size:64;not null;default:''"`
	AcceptedAttempt *int64
	// pgx returns nonfinite timestamps as strings, so -infinity sentinels need
	// pgtype rather than time.Time.
	AcceptedSweepAt       pgtype.Timestamptz `gorm:"column:accepted_sweep_at;not null"`
	AcceptedRunID         *uint64            `gorm:"column:accepted_run_id"`
	AcceptedScopeRevision *int64
	// 1B-2 recording state, NULL until used.
	ChangeBaselineAt    *time.Time
	ChangeBaselineRunID *uint64 `gorm:"column:change_baseline_run_id"`
	ChangeGapStartedAt  *time.Time
	ChangeGapEndedAt    *time.Time
}

func (AssetsSyncUnit) TableName() string { return "assets_sync_units" }

// AssetsChange is one change record (00028): an asset entry, a governed-field
// update or an exit. Nil Before/After store SQL NULL; RecordedAt is the column
// default and never written by Go.
type AssetsChange struct {
	ID                 uint64 `gorm:"primaryKey"`
	CloudAccountID     uint64
	Provider           string
	Family             string
	AssetRowID         uint64
	NativeID           string
	Region             string
	Kind               string
	Evidence           string
	ChangedFields      StringArray    `gorm:"type:text[];not null;default:'{}'"`
	Before             datatypes.JSON `gorm:"type:jsonb"`
	After              datatypes.JSON `gorm:"type:jsonb"`
	ProjectionVersion  int16
	PreviousObservedAt *time.Time
	ObservedAt         time.Time
	AssetDeletedAt     *time.Time
	RecordedAt         time.Time `gorm:"->"`
	Source             string
	ScopeRevision      int64
	RunID              *uint64
	RoundID            *uint64
	Trigger            *string `gorm:"column:trigger"`
	TriggeredByUserID  *uint64
}

func (AssetsChange) TableName() string { return "assets_changes" }
