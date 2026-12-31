package overview

import (
	"context"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Repo reads the overview's own tile; every read runs on the caller's
// snapshot transaction.
type Repo struct{ db *gorm.DB }

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

// ReadAccountsTx counts the live accounts, of provider when it is set,
// covered by at least one read grant of g. Action grants never count. A
// scope without read grants gives 0 without any statement.
func (r *Repo) ReadAccountsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, provider string) (int64, error) {
	pred, args := g.ReadAccountPredicate("a.id")
	if pred == "FALSE" {
		return 0, nil
	}
	statement := "SELECT count(*) FROM cloud_accounts a WHERE a.deleted_at IS NULL AND " + pred
	if provider != "" {
		statement += " AND a.provider = ?"
		args = append(args, provider)
	}
	var n int64
	if err := tx.WithContext(ctx).Raw(statement, args...).Scan(&n).Error; err != nil {
		return 0, err
	}
	return n, nil
}
