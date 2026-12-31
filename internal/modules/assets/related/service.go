package related

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// SnapshotFunc is db.SnapshotTx's signature; tests decorate it.
type SnapshotFunc func(ctx context.Context, gdb *gorm.DB, jitOff bool, fn func(tx *gorm.DB, asOf time.Time) error) (time.Time, error)

// Deps are the service's dependencies. A nil Snapshot uses db.SnapshotTx.
type Deps struct {
	DB       *gorm.DB
	Snapshot SnapshotFunc
}

// Service serves the related read. Reads write no audit rows.
type Service struct {
	db       *gorm.DB
	snapshot SnapshotFunc
}

func NewService(d Deps) *Service {
	snapshot := d.Snapshot
	if snapshot == nil {
		snapshot = db.SnapshotTx
	}
	return &Service{db: d.DB, snapshot: snapshot}
}

// Related resolves family/key live like its family detail (without
// include_deleted) and returns its groups, all read in one read-only
// REPEATABLE READ snapshot with jit off. Malformed or wrong-family keys are
// 40002; hidden, absent and soft-deleted sources are one 40401.
func (s *Service) Related(ctx context.Context, g scope.Grants, family, key string) (*Response, error) {
	return s.read(ctx, g, family, key)
}

// RelatedAt runs the identical production path (Snapshot, jit off,
// RelatedTx) and only replaces the response as_of with asOf; no group
// computation reads the clock.
func (s *Service) RelatedAt(ctx context.Context, g scope.Grants, family, key string, asOf time.Time) (*Response, error) {
	resp, err := s.read(ctx, g, family, key)
	if err != nil {
		return nil, err
	}
	resp.AsOf = history.Instant(asOf)
	return resp, nil
}

func (s *Service) read(ctx context.Context, g scope.Grants, family, key string) (*Response, error) {
	var resp *Response
	_, err := s.snapshot(ctx, s.db, true, func(tx *gorm.DB, asOf time.Time) error {
		assetKey, groups, err := query.NewRepo(tx).RelatedTx(ctx, tx, g, family, key)
		if err != nil {
			return err
		}
		resp = newResponse(asOf, assetKey, groups)
		return nil
	})
	if err != nil {
		return nil, mapError(err)
	}
	return resp, nil
}

// mapError keeps typed validation (40002), maps a missing source to 40401
// and wraps everything else without its raw text.
func mapError(err error) error {
	if be, ok := apperr.AsBiz(err); ok && be.Code == apperr.CodeValidation {
		return be
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.New(apperr.CodeNotFound, "common.not_found", "asset not found")
	}
	return apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
}
