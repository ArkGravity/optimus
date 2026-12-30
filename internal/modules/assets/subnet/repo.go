package subnet

import (
	"context"
	"database/sql"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/vpc"
)

type Repo struct{ db *gorm.DB }

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

// detailTxOptions: the subnet and its parent probe observe one snapshot.
var detailTxOptions = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}

// List reads one page of subnets under g, orphans included.
func (r *Repo) List(ctx context.Context, g scope.Grants, f query.Filter) ([]vpc.SubnetSummary, int64, error) {
	rows, total, err := query.NewRepo(r.db).ListSubnets(ctx, g, f)
	if err != nil {
		return nil, 0, err
	}
	items := make([]vpc.SubnetSummary, len(rows))
	for i, row := range rows {
		items[i] = vpc.SubnetFromProjection(row)
	}
	return items, total, nil
}

// FindDetail resolves the subnet exactly as the family detail and probes its
// parent in the same read-only REPEATABLE READ transaction (query's own
// transactions become savepoints). A hidden or absent subnet is
// gorm.ErrRecordNotFound.
func (r *Repo) FindDetail(ctx context.Context, g scope.Grants, key string, includeDeleted bool) (*Detail, error) {
	var out *Detail
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := query.NewRepo(tx)
		row, err := repo.FindSubnet(ctx, g, key, includeDeleted)
		if err != nil {
			return err
		}
		parentKey, ok, err := repo.FindSubnetParent(ctx, g, *row)
		if err != nil {
			return err
		}
		parent := unavailable
		if ok {
			parent = Parent{AssetKey: parentKey}
		}
		out = &Detail{SubnetSummary: vpc.SubnetFromProjection(*row), Parent: parent}
		return nil
	}, detailTxOptions)
	return out, err
}
