//go:build dbtest

package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

type awsTagPublication struct {
	name, table, nativeColumn string
	model                     func() any
	publish                   func(ctx context.Context, tx *gorm.DB, accountID uint64, region string, at time.Time, ids []string, observed bool) error
}

func awsTagPublications() []awsTagPublication {
	return []awsTagPublication{
		{"Instances", "aws_instances", "instance_id", func() any { return &models.AWSInstance{} }, func(ctx context.Context, tx *gorm.DB, accountID uint64, region string, at time.Time, ids []string, observed bool) error {
			items := make([]models.AWSInstance, len(ids))
			for i, id := range ids {
				items[i] = models.AWSInstance{InstanceID: id, TagsObserved: observed}
			}
			_, err := UpsertInstancesTx(ctx, tx, accountID, region, at, items)
			return err
		}},
		{"VPCs", "aws_vpcs", "vpc_id", func() any { return &models.AWSVPC{} }, func(ctx context.Context, tx *gorm.DB, accountID uint64, region string, at time.Time, ids []string, observed bool) error {
			items := make([]models.AWSVPC, len(ids))
			for i, id := range ids {
				items[i] = models.AWSVPC{VPCID: id, TagsObserved: observed}
			}
			_, _, err := UpsertVPCsAndSubnetsTx(ctx, tx, accountID, region, at, items, nil)
			return err
		}},
		{"Subnets", "aws_subnets", "subnet_id", func() any { return &models.AWSSubnet{} }, func(ctx context.Context, tx *gorm.DB, accountID uint64, region string, at time.Time, ids []string, observed bool) error {
			items := make([]models.AWSSubnet, len(ids))
			for i, id := range ids {
				items[i] = models.AWSSubnet{SubnetID: id, VPCID: "vpc-x", TagsObserved: observed}
			}
			_, _, err := UpsertVPCsAndSubnetsTx(ctx, tx, accountID, region, at, nil, items)
			return err
		}},
		{"SecurityGroups", "aws_security_groups", "group_id", func() any { return &models.AWSSecurityGroup{} }, func(ctx context.Context, tx *gorm.DB, accountID uint64, region string, at time.Time, ids []string, observed bool) error {
			items := make([]models.AWSSecurityGroup, len(ids))
			for i, id := range ids {
				items[i] = models.AWSSecurityGroup{GroupID: id, InboundRules: []byte("[]"), OutboundRules: []byte("[]"), TagsObserved: observed}
			}
			_, err := UpsertSecurityGroupsTx(ctx, tx, accountID, region, at, items)
			return err
		}},
		{"Databases", "aws_databases", "db_instance_id", func() any { return &models.AWSDatabase{} }, func(ctx context.Context, tx *gorm.DB, accountID uint64, region string, at time.Time, ids []string, observed bool) error {
			items := make([]models.AWSDatabase, len(ids))
			for i, id := range ids {
				items[i] = models.AWSDatabase{DBInstanceID: id, TagsObserved: observed}
			}
			_, err := UpsertDatabasesTx(ctx, tx, accountID, region, at, items)
			return err
		}},
	}
}

type tagEvidence struct {
	TagsObservedAt *time.Time
	DeletedAt      *time.Time
}

func readTagEvidence(t *testing.T, gdb *gorm.DB, table, column, region, id string) tagEvidence {
	t.Helper()
	var row tagEvidence
	require.NoError(t, gdb.Table(table).Select("tags_observed_at, deleted_at").Where(column+" = ? AND region = ?", id, region).Take(&row).Error)
	return row
}

func requireObservedAt(t *testing.T, want time.Time, got *time.Time) {
	t.Helper()
	require.NotNil(t, got)
	require.WithinDuration(t, want, *got, time.Microsecond)
}

func TestPublishTagsObservedInsertConflictReactivate(t *testing.T) {
	for _, unit := range awsTagPublications() {
		t.Run(unit.name, func(t *testing.T) {
			gdb, account := setupSweepDB(t)
			ctx := context.Background()
			region := "us-east-1"
			publish := func(at time.Time, observed bool, ids ...string) {
				t.Helper()
				require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
					return unit.publish(ctx, tx, account.ID, region, at, ids, observed)
				}))
			}
			at1 := time.Now().UTC().Truncate(time.Microsecond)
			publish(at1, true, "one", "two")
			requireObservedAt(t, at1, readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "one").TagsObservedAt)
			requireObservedAt(t, at1, readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "two").TagsObservedAt)

			// Conflict update without evidence clears the timestamp; the pruned row keeps its value.
			at2 := at1.Add(time.Second)
			publish(at2, false, "one")
			one := readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "one")
			require.Nil(t, one.TagsObservedAt)
			two := readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "two")
			require.NotNil(t, two.DeletedAt)
			requireObservedAt(t, at1, two.TagsObservedAt)

			// Reactivation with evidence sets the timestamp and revives the row.
			at3 := at2.Add(time.Second)
			publish(at3, true, "two")
			two = readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "two")
			require.Nil(t, two.DeletedAt)
			requireObservedAt(t, at3, two.TagsObservedAt)
			one = readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "one")
			require.NotNil(t, one.DeletedAt)
			require.Nil(t, one.TagsObservedAt)

			// The evidence flag is memory only: a loaded row never reports it.
			loaded := unit.model()
			require.NoError(t, gdb.Where(unit.nativeColumn+" = ?", "two").Take(loaded).Error)
			switch row := loaded.(type) {
			case *models.AWSInstance:
				require.False(t, row.TagsObserved)
			case *models.AWSVPC:
				require.False(t, row.TagsObserved)
			case *models.AWSSubnet:
				require.False(t, row.TagsObserved)
			case *models.AWSSecurityGroup:
				require.False(t, row.TagsObserved)
			case *models.AWSDatabase:
				require.False(t, row.TagsObserved)
			default:
				t.Fatalf("unexpected model %T", loaded)
			}
		})
	}
}

func TestFailedUnitKeepsTagsObservedAt(t *testing.T) {
	for _, unit := range awsTagPublications() {
		t.Run(unit.name, func(t *testing.T) {
			gdb, account := setupSweepDB(t)
			ctx := context.Background()
			region, other := "us-east-1", "us-west-2"
			require.NoError(t, gdb.Model(&models.CloudAccount{}).Where("id = ?", account.ID).Update("enabled_regions", models.StringArray{region, other}).Error)
			at1 := time.Now().UTC().Truncate(time.Microsecond)
			require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
				if err := unit.publish(ctx, tx, account.ID, region, at1, []string{"live", "gone"}, true); err != nil {
					return err
				}
				return unit.publish(ctx, tx, account.ID, other, at1, []string{"unvisited"}, true)
			}))
			at2 := at1.Add(time.Second)
			require.NoError(t, gdb.Transaction(func(tx *gorm.DB) error {
				return unit.publish(ctx, tx, account.ID, region, at2, []string{"live"}, true)
			}))

			// A failed unit publishes nothing: every previous value survives.
			failure := errors.New("unit failed")
			err := gdb.Transaction(func(tx *gorm.DB) error {
				if err := unit.publish(ctx, tx, account.ID, region, at2.Add(time.Second), []string{"live", "gone"}, false); err != nil {
					return err
				}
				return failure
			})
			require.ErrorIs(t, err, failure)
			requireObservedAt(t, at2, readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "live").TagsObservedAt)
			gone := readTagEvidence(t, gdb, unit.table, unit.nativeColumn, region, "gone")
			require.NotNil(t, gone.DeletedAt)
			requireObservedAt(t, at1, gone.TagsObservedAt)
			requireObservedAt(t, at1, readTagEvidence(t, gdb, unit.table, unit.nativeColumn, other, "unvisited").TagsObservedAt)
		})
	}
}
