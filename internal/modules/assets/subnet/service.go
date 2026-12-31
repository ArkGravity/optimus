package subnet

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/vpc"
)

const (
	defaultPage = 1
	defaultSize = 20
)

type Service struct{ repo *Repo }

func NewService(r *Repo) *Service { return &Service{repo: r} }

// List reads one page without a drill-down; it delegates to
// ListWithRelation.
func (s *Service) List(ctx context.Context, q vpc.ListQuery) (*ListResponse, error) {
	return s.ListWithRelation(ctx, q, RelationQuery{})
}

// ListWithRelation validates the shared list query and the drill-down
// pair, then reads one page under the caller's scope. Grants without a
// network branch return an empty page without SQL.
func (s *Service) ListWithRelation(ctx context.Context, q vpc.ListQuery, r RelationQuery) (*ListResponse, error) {
	related, err := query.ParseRelationParams(r.RelatedTo, r.Relation, "subnet")
	if err != nil {
		return nil, err
	}
	f := filterOf(q)
	f.Related = related
	if err := f.Validate(); err != nil {
		return nil, err
	}
	g := scope.FromContext(ctx)
	if !readsNetwork(g) {
		return &ListResponse{Items: []vpc.SubnetSummary{}, Total: 0}, nil
	}
	items, total, err := s.repo.List(ctx, g, f)
	if err != nil {
		return nil, mapError(err)
	}
	if items == nil {
		items = []vpc.SubnetSummary{}
	}
	return &ListResponse{Items: items, Total: total}, nil
}

// FindByKey accepts canonical keys and positive numeric AWS keys. A
// malformed or wrong-family key is 40002; a hidden or missing subnet is one
// 40401 envelope.
func (s *Service) FindByKey(ctx context.Context, key string, includeDeleted bool) (*Detail, error) {
	if _, err := resource.ParseAssetKey(key, "subnet"); err != nil {
		return nil, validation("invalid asset key")
	}
	g := scope.FromContext(ctx)
	if !readsNetwork(g) {
		return nil, notFound()
	}
	d, err := s.repo.FindDetail(ctx, g, key, includeDeleted)
	if err != nil {
		return nil, mapError(err)
	}
	return d, nil
}

// filterOf trims and defaults the shared list query; validation stays in
// query.Filter.Validate.
func filterOf(q vpc.ListQuery) query.Filter {
	if q.Page == 0 {
		q.Page = defaultPage
	}
	if q.Size == 0 {
		q.Size = defaultSize
	}
	return query.Filter{
		Provider:       strings.TrimSpace(q.Provider),
		AccountID:      q.AccountID,
		ProjectID:      strings.TrimSpace(q.ProjectID),
		Region:         strings.TrimSpace(q.Region),
		Zone:           strings.TrimSpace(q.Zone),
		Q:              strings.TrimSpace(q.Q),
		IncludeDeleted: q.IncludeDeleted,
		Page:           q.Page,
		Size:           q.Size,
		TagKey:         strings.TrimSpace(q.TagKey),
		TagOp:          strings.TrimSpace(q.TagOp),
		TagValue:       strings.TrimSpace(q.TagValue),
	}
}

func readsNetwork(g scope.Grants) bool {
	pred, _ := g.Predicate(scope.FamilyNetwork)
	return pred != "FALSE"
}

func validation(message string) error {
	return apperr.New(apperr.CodeValidation, "common.validation", message)
}

// notFound is the one envelope of hidden and missing subnets, equal to the
// history timelines' not found.
func notFound() error {
	return apperr.New(apperr.CodeNotFound, "common.not_found", "asset not found")
}

func mapError(err error) error {
	if be, ok := apperr.AsBiz(err); ok && be.Code == apperr.CodeValidation {
		return be
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return notFound()
	}
	return apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
}
