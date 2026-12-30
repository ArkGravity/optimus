package vpc

import (
	"context"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

type Repo struct {
	db    *gorm.DB
	query *query.Repo
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db, query: query.NewRepo(db)} }
func (r *Repo) List(ctx context.Context, g scope.Grants, f ListFilter) ([]Summary, int64, error) {
	rows, total, err := r.query.ListVPCs(ctx, g, f.queryFilter())
	if err != nil {
		return nil, 0, err
	}
	items := make([]Summary, len(rows))
	for i, row := range rows {
		items[i] = fromProjection(row)
	}
	return items, total, nil
}
func (r *Repo) FindByKey(ctx context.Context, g scope.Grants, key string, includeDeleted bool) (*Summary, error) {
	row, err := r.query.FindVPC(ctx, g, key, includeDeleted)
	if err != nil {
		return nil, err
	}
	item := fromProjection(*row)
	return &item, nil
}
func fromProjection(row query.VPC) Summary {
	item := Summary{
		NetworkRef:       row.NetworkRef,
		CIDRBlocks:       row.CIDRBlocks,
		NativeDetails:    row.NativeDetails,
		AssetKey:         row.AssetKey,
		Provider:         row.Provider,
		ProjectID:        row.ProjectID,
		LocationType:     row.LocationType,
		Location:         row.Location,
		Zone:             row.Zone,
		NativeID:         row.NativeID,
		NativeStatus:     row.NativeStatus,
		ID:               row.ID,
		CloudAccountID:   row.CloudAccountID,
		CloudAccountName: row.CloudAccountName,
		Region:           row.Region,
		VPCID:            row.VPCID,
		Name:             row.Name,
		CIDRBlock:        row.CIDRBlock,
		State:            row.State,
		Tags:             row.Tags,
		TagsObservedAt:   row.TagsObservedAt,
		TagStatus:        row.TagStatus,
		LastSeenAt:       row.LastSeenAt,
		Deleted:          row.Deleted,
	}
	item.isDefault = row.IsDefault
	if row.IsDefault != nil {
		item.IsDefault = *row.IsDefault
	}
	return item
}

// FindByID loads a live AWS VPC by row ID within the network read scope. A
// hidden parent, or one on a soft-deleted account, is gorm.ErrRecordNotFound
// like a missing one.
func (r *Repo) FindByID(ctx context.Context, g scope.Grants, id uint64) (*models.AWSVPC, error) {
	pred, args := g.PredicateCols(scope.FamilyNetwork, scope.Columns{
		Account: "aws_vpcs.cloud_account_id",
		Region:  "aws_vpcs.region",
		Name:    "aws_vpcs.name",
		Tags:    "aws_vpcs.tags",
	})
	if pred == "FALSE" {
		return nil, gorm.ErrRecordNotFound
	}
	var row models.AWSVPC
	err := r.db.WithContext(ctx).
		Joins("JOIN cloud_accounts ON cloud_accounts.id = aws_vpcs.cloud_account_id AND cloud_accounts.deleted_at IS NULL").
		Where(pred, args...).
		First(&row, "aws_vpcs.id = ?", id).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}
func (r *Repo) ListSubnets(ctx context.Context, g scope.Grants, f SubnetListFilter) ([]SubnetSummary, int64, error) {
	rows, total, err := r.query.ListSubnets(ctx, g, query.Filter{
		Provider:       "aws",
		AccountID:      f.CloudAccountID,
		Region:         f.Region,
		NetworkRef:     f.VPCID,
		Q:              f.Q,
		IncludeDeleted: f.IncludeDeleted,
		Page:           f.Page,
		Size:           f.Size,
	})
	return subnetResults(rows, total, err)
}
func (r *Repo) ListSubnetsByVPC(ctx context.Context, g scope.Grants, key string, f ListFilter) ([]SubnetSummary, int64, error) {
	rows, total, err := r.query.ListSubnetsByVPC(ctx, g, key, f.queryFilter())
	return subnetResults(rows, total, err)
}
func subnetResults(rows []query.Subnet, total int64, err error) ([]SubnetSummary, int64, error) {
	if err != nil {
		return nil, 0, err
	}
	items := make([]SubnetSummary, len(rows))
	for i, row := range rows {
		items[i] = SubnetFromProjection(row)
	}
	return items, total, nil
}

// SubnetFromProjection maps a subnet projection row to the API summary. It is
// the one subnet mapper (nested and standalone lists, subnet detail), so the
// identity redaction and tag evidence of the projection carry over unchanged.
func SubnetFromProjection(row query.Subnet) SubnetSummary {
	return SubnetSummary{
		CloudAccountName: row.CloudAccountName,
		AssetKey:         row.AssetKey,
		Provider:         row.Provider,
		ProjectID:        row.ProjectID,
		LocationType:     row.LocationType,
		Location:         row.Location,
		Zone:             row.Zone,
		NativeID:         row.NativeID,
		NativeStatus:     row.NativeStatus,
		NetworkRef:       row.NetworkRef,
		CIDRBlocks:       row.CIDRBlocks,
		NativeDetails:    row.NativeDetails,
		ID:               row.ID,
		CloudAccountID:   row.CloudAccountID,
		Region:           row.Region,
		SubnetID:         row.SubnetID,
		VPCID:            row.VPCID,
		Name:             row.Name,
		CIDRBlock:        row.CIDRBlock,
		AvailabilityZone: row.AvailabilityZone,
		Tags:             row.Tags,
		TagsObservedAt:   row.TagsObservedAt,
		TagStatus:        row.TagStatus,
		LastSeenAt:       row.LastSeenAt,
		Deleted:          row.Deleted,
	}
}
func (f ListFilter) queryFilter() query.Filter {
	return query.Filter{
		Provider:       f.Provider,
		AccountID:      f.AccountID,
		ProjectID:      f.ProjectID,
		Region:         f.Region,
		Zone:           f.Zone,
		Q:              f.Q,
		IncludeDeleted: f.IncludeDeleted,
		Page:           f.Page,
		Size:           f.Size,
		TagKey:         f.TagKey,
		TagOp:          f.TagOp,
		TagValue:       f.TagValue,
	}
}
