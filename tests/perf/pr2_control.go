//go:build dbtest

package perf

import (
	"context"
	"net"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The PR 2 publish control of the Phase 2 PR 3 overhead measurement
// (Task 9, resolution 14). Everything below is pinned to revision 8e0957d,
// the last PR 2 commit: the row structs mirror models.AWSInstance and
// models.AWSDatabase without the PR 3 reference fields, and the publishers
// copy the bodies and ON CONFLICT column lists of sync.UpsertInstancesTx and
// sync.UpsertDatabasesTx at that revision. They exist only so a head-28
// database can be published exactly as PR 2 did; do not update them with
// later model or publisher changes.

// pr2Instance mirrors models.AWSInstance at 8e0957d.
type pr2Instance struct {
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
	Tags             datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt       time.Time      `gorm:"not null"`
	TagsObservedAt   *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (pr2Instance) TableName() string { return "aws_instances" }

// pr2Database mirrors models.AWSDatabase at 8e0957d.
type pr2Database struct {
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
	MultiAZ            bool           `gorm:"column:multi_az;not null;default:false"`
	PubliclyAccessible bool           `gorm:"not null;default:false"`
	StorageGB          *int32         `gorm:"column:storage_gb"`
	Tags               datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'"`
	LastSeenAt         time.Time      `gorm:"not null"`
	TagsObservedAt     *time.Time     `gorm:"column:tags_observed_at"`
	// TagsObserved is collector evidence for this publish only; never persisted.
	TagsObserved bool `gorm:"-" json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
}

func (pr2Database) TableName() string { return "aws_databases" }

// pr2UpsertInstancesTx is sync.UpsertInstancesTx at 8e0957d.
func pr2UpsertInstancesTx(ctx context.Context, tx *gorm.DB, accountID uint64, region string, sweepStart time.Time, items []pr2Instance) (int64, error) {
	tx = tx.WithContext(ctx)
	var softDeleted int64
	err := func() error {
		for i := range items {
			items[i].ID = 0
			items[i].CloudAccountID = accountID
			items[i].Region = region
			items[i].LastSeenAt = sweepStart
			items[i].TagsObservedAt = pr2TagsObservedAt(items[i].TagsObserved, sweepStart)
			items[i].DeletedAt = gorm.DeletedAt{}
		}
		if len(items) > 0 {
			if err := tx.Clauses(pr2InstanceConflict()).CreateInBatches(&items, pr2SweepBatchSize).Error; err != nil {
				return err
			}
		}
		result := tx.Where("cloud_account_id = ? AND region = ? AND last_seen_at < ?", accountID, region, sweepStart).
			Delete(&pr2Instance{})
		softDeleted = result.RowsAffected
		return result.Error
	}()
	return softDeleted, err
}

// pr2UpsertDatabasesTx is sync.UpsertDatabasesTx at 8e0957d.
func pr2UpsertDatabasesTx(ctx context.Context, tx *gorm.DB, accountID uint64, region string, sweepStart time.Time, items []pr2Database) (int64, error) {
	tx = tx.WithContext(ctx)
	var softDeleted int64
	err := func() error {
		for i := range items {
			items[i].ID = 0
			items[i].CloudAccountID = accountID
			items[i].Region = region
			items[i].LastSeenAt = sweepStart
			items[i].TagsObservedAt = pr2TagsObservedAt(items[i].TagsObserved, sweepStart)
			items[i].DeletedAt = gorm.DeletedAt{}
		}
		if len(items) > 0 {
			if err := tx.Clauses(pr2DatabaseConflict()).CreateInBatches(&items, pr2SweepBatchSize).Error; err != nil {
				return err
			}
		}
		result := tx.Where("cloud_account_id = ? AND region = ? AND last_seen_at < ?", accountID, region, sweepStart).
			Delete(&pr2Database{})
		softDeleted = result.RowsAffected
		return result.Error
	}()
	return softDeleted, err
}

// pr2SweepBatchSize is sync.sweepBatchSize at 8e0957d.
const pr2SweepBatchSize = 500

// pr2InstanceConflict is sync.instanceConflict at 8e0957d.
func pr2InstanceConflict() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "cloud_account_id"}, {Name: "region"}, {Name: "instance_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "instance_type", "state", "private_ip", "public_ip", "vpc_id", "subnet_id", "availability_zone", "launch_time", "tags", "tags_observed_at", "last_seen_at", "updated_at", "deleted_at"}),
	}
}

// pr2DatabaseConflict is sync.databaseConflict at 8e0957d.
func pr2DatabaseConflict() clause.OnConflict {
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "cloud_account_id"}, {Name: "region"}, {Name: "db_instance_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"engine", "engine_version", "instance_class", "status", "endpoint", "port", "multi_az", "publicly_accessible", "storage_gb", "tags", "tags_observed_at", "last_seen_at", "updated_at", "deleted_at"}),
	}
}

// pr2TagsObservedAt is sync.tagsObservedAt at 8e0957d.
func pr2TagsObservedAt(observed bool, at time.Time) *time.Time {
	if !observed {
		return nil
	}
	return &at
}
