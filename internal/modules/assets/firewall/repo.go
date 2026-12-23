package firewall

import (
	"context"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

type Repo struct{ query *query.Repo }

func NewRepo(db *gorm.DB) *Repo { return &Repo{query: query.NewRepo(db)} }
func (r *Repo) List(ctx context.Context, g scope.Grants, f query.Filter) ([]Summary, int64, error) {
	rows, total, err := r.query.ListFirewalls(ctx, g, f)
	if err != nil {
		return nil, 0, err
	}
	items := make([]Summary, len(rows))
	for i, row := range rows {
		items[i] = summarize(row)
	}
	return items, total, nil
}
func (r *Repo) FindByKey(ctx context.Context, g scope.Grants, key string, includeDeleted bool) (*Detail, error) {
	return r.query.FindFirewall(ctx, g, key, includeDeleted)
}
