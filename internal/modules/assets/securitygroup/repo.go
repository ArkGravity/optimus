package securitygroup

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"gorm.io/gorm"
)

type Repo struct{ db *gorm.DB }

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

const projection = `aws_security_groups.id, aws_security_groups.cloud_account_id, cloud_accounts.name AS cloud_account_name,
aws_security_groups.region, group_id, group_name, aws_security_groups.name, aws_security_groups.description,
vpc_id, owner_id, jsonb_array_length(inbound_rules) AS inbound_rule_count,
jsonb_array_length(outbound_rules) AS outbound_rule_count, last_seen_at, aws_security_groups.deleted_at IS NOT NULL AS deleted,
aws_security_groups.tags_observed_at`

// columns names the legacy table's columns for the firewall predicate; the
// name column matches the unified firewall projection (ruling R1: AWS only, so
// no provider column).
var columns = scope.Columns{
	Account: "aws_security_groups.cloud_account_id",
	Region:  "aws_security_groups.region",
	Name:    "aws_security_groups.name",
	Tags:    "aws_security_groups.tags",
}

// scoped applies the firewall read scope, hides rows of soft-deleted accounts
// and, when deleted snapshots are requested, reveals them only on accounts the
// caller reads whole. ok is false when the scope matches nothing.
func scoped(db *gorm.DB, g scope.Grants, includeDeleted bool) (*gorm.DB, bool) {
	pred, args := g.PredicateCols(scope.FamilyFirewall, columns)
	if pred == "FALSE" {
		return nil, false
	}
	query := db.Model(&models.AWSSecurityGroup{}).
		Joins("JOIN cloud_accounts ON cloud_accounts.id = aws_security_groups.cloud_account_id AND cloud_accounts.deleted_at IS NULL").
		Where(pred, args...)
	if includeDeleted {
		// Unscoped only lifts GORM's implicit deleted_at filter; the explicit
		// clause below re-applies it for every account not read whole.
		query = query.Unscoped()
		whole, wholeArgs := g.WholeAccountReadPredicate("aws_security_groups.cloud_account_id")
		switch whole {
		case "TRUE":
		case "FALSE":
			query = query.Where("aws_security_groups.deleted_at IS NULL")
		default:
			query = query.Where("(aws_security_groups.deleted_at IS NULL OR "+whole+")", wholeArgs...)
		}
	} else {
		query = query.Where("aws_security_groups.deleted_at IS NULL")
	}
	return query, true
}

func (r *Repo) List(ctx context.Context, g scope.Grants, q ListQuery) ([]Summary, int64, error) {
	items := make([]Summary, 0)
	if pred, _ := g.PredicateCols(scope.FamilyFirewall, columns); pred == "FALSE" {
		return items, 0, nil
	}
	var total int64
	// Count and page read one snapshot so the total matches the items.
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query, _ := scoped(tx, g, q.IncludeDeleted)
		query = listFilters(query, q)
		if err := query.Count(&total).Error; err != nil {
			return err
		}
		return query.Select(projection).
			Order("aws_security_groups.deleted_at IS NULL DESC, last_seen_at DESC, aws_security_groups.id DESC").
			Offset((q.Page - 1) * q.Size).Limit(q.Size).Scan(&items).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	for i := range items {
		hideOwner(g, &items[i])
		withTagStatus(&items[i])
	}
	return items, total, nil
}

// hideOwner blanks the owner (the AWS account ID itself) unless the caller
// reads the account in detail, matching the limited account rows.
func hideOwner(g scope.Grants, item *Summary) {
	if !g.ReadsAccountDetail(item.CloudAccountID) {
		item.OwnerID = ""
	}
}

// withTagStatus derives the row tag status from the AWS firewall capability.
func withTagStatus(item *Summary) {
	item.TagStatus = string(resource.RowTagStatus("aws", "firewall", item.TagsObservedAt))
}

func listFilters(query *gorm.DB, q ListQuery) *gorm.DB {
	if q.AccountID != 0 {
		query = query.Where("aws_security_groups.cloud_account_id = ?", q.AccountID)
	}
	if q.Region != "" {
		query = query.Where("aws_security_groups.region = ?", q.Region)
	}
	if q.VPCID != "" {
		query = query.Where("vpc_id = ?", q.VPCID)
	}
	if q.Q != "" {
		term := "%" + q.Q + "%"
		query = query.Where("aws_security_groups.name ILIKE ? OR group_name ILIKE ? OR group_id ILIKE ? OR aws_security_groups.description ILIKE ?", term, term, term, term)
	}
	return query
}

// Get returns one snapshot, including a deleted one only when the caller reads
// the whole account; a hidden row is indistinguishable from a missing one.
func (r *Repo) Get(ctx context.Context, g scope.Grants, id uint64) (*Detail, error) {
	var row struct {
		Summary
		RawTags     []byte `gorm:"column:tags"`
		RawInbound  []byte `gorm:"column:inbound_rules"`
		RawOutbound []byte `gorm:"column:outbound_rules"`
	}
	query, ok := scoped(r.db.WithContext(ctx), g, true)
	if !ok {
		return nil, gorm.ErrRecordNotFound
	}
	result := query.Select(projection+", aws_security_groups.tags, inbound_rules, outbound_rules").
		Where("aws_security_groups.id = ?", id).Scan(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	hideOwner(g, &row.Summary)
	withTagStatus(&row.Summary)
	detail := &Detail{Summary: row.Summary, Tags: map[string]string{}, InboundRules: []Rule{}, OutboundRules: []Rule{}}
	for _, field := range []struct {
		raw []byte
		dst any
	}{
		{row.RawTags, &detail.Tags}, {row.RawInbound, &detail.InboundRules}, {row.RawOutbound, &detail.OutboundRules},
	} {
		if err := json.Unmarshal(field.raw, field.dst); err != nil {
			return nil, err
		}
	}
	// A peer group's owner account may be outside the caller's data scope;
	// keep only the peer group ID (target).
	for _, rules := range [][]Rule{detail.InboundRules, detail.OutboundRules} {
		for i := range rules {
			rules[i].OwnerID = ""
		}
	}
	return detail, nil
}
