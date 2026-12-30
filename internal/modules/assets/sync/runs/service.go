package runs

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

const (
	defaultPage = 1
	defaultSize = 20
	maxSize     = 200
)

type listRepository interface {
	List(context.Context, scope.Grants, ListFilter) (*ListPage, error)
}

type Service struct {
	repo   listRepository
	health healthRepository
	rounds roundsRepository
	now    func(context.Context) (time.Time, error)
}

func NewService(repo listRepository) *Service { return &Service{repo: repo} }

func (s *Service) List(ctx context.Context, query ListQuery) (*ListResponse, error) {
	filter, err := validateListQuery(query)
	if err != nil {
		return nil, err
	}
	page, err := s.repo.List(ctx, scope.FromContext(ctx), filter)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	resp := &ListResponse{Items: page.Items, Total: page.Total, AsOf: page.AsOf, Page: page.Page, Focused: page.Focused}
	if resp.Items == nil {
		resp.Items = []Summary{}
	}
	return resp, nil
}

// WithRounds enables the sync rounds read. When repo also reads the database
// clock (runs.Repo.Now), that clock is the as_of of responses without data.
func (s *Service) WithRounds(repo roundsRepository) *Service {
	s.rounds = repo
	if clock, ok := repo.(interface {
		Now(context.Context) (time.Time, error)
	}); ok {
		s.now = clock.Now
	}
	return s
}

// Rounds lists sync rounds. Callers who read no account whole get an empty
// page without any data query; its as_of is one database clock read.
func (s *Service) Rounds(ctx context.Context, q RoundsQuery) (*RoundsPage, error) {
	filter, err := validateRoundsQuery(q)
	if err != nil {
		return nil, err
	}
	if s.rounds == nil {
		return nil, apperr.New(apperr.CodeInternal, "common.internal", "sync rounds are not available")
	}
	g := scope.FromContext(ctx)
	if readable, _ := g.WholeAccountReadPredicate("a.id"); readable == "FALSE" {
		if s.now == nil {
			return nil, apperr.New(apperr.CodeInternal, "common.internal", "sync rounds are not available")
		}
		asOf, err := s.now(ctx)
		if err != nil {
			return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
		}
		return &RoundsPage{AsOf: asOf, Items: []RoundItem{}}, nil
	}
	page, err := s.rounds.Rounds(ctx, g, filter)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	if page.Items == nil {
		page.Items = []RoundItem{}
	}
	return page, nil
}

// RoundSummary summarises the latest non-skipped round of every live account
// the caller reads whole. Callers who read no account whole get zero counts
// without any data query; as_of is one database clock read.
func (s *Service) RoundSummary(ctx context.Context, q RoundSummaryQuery) (*RoundSummary, error) {
	if !oneOf(q.Provider, "", "aws", "aliyun", "gcp") {
		return nil, validationError("invalid provider")
	}
	if s.rounds == nil {
		return nil, apperr.New(apperr.CodeInternal, "common.internal", "sync rounds are not available")
	}
	g := scope.FromContext(ctx)
	if readable, _ := g.WholeAccountReadPredicate("a.id"); readable == "FALSE" {
		if s.now == nil {
			return nil, apperr.New(apperr.CodeInternal, "common.internal", "sync rounds are not available")
		}
		asOf, err := s.now(ctx)
		if err != nil {
			return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
		}
		return &RoundSummary{AsOf: asOf}, nil
	}
	summary, err := s.rounds.RoundSummary(ctx, g, q.Provider)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	return summary, nil
}

// Round returns one sync round. Anything but a visible planning head is
// not found alike.
func (s *Service) Round(ctx context.Context, id uint64) (*RoundDetail, error) {
	if s.rounds == nil {
		return nil, apperr.New(apperr.CodeInternal, "common.internal", "sync rounds are not available")
	}
	g := scope.FromContext(ctx)
	readable, _ := g.WholeAccountReadPredicate("a.id")
	if id == 0 || id > math.MaxInt64 || readable == "FALSE" {
		return nil, roundNotFound()
	}
	detail, err := s.rounds.Round(ctx, g, id)
	if errors.Is(err, ErrRoundNotFound) {
		return nil, roundNotFound()
	}
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	return detail, nil
}

func roundNotFound() error {
	return apperr.New(apperr.CodeNotFound, "common.not_found", "sync round not found")
}

func validateRoundsQuery(q RoundsQuery) (RoundsFilter, error) {
	if q.Page == 0 {
		q.Page = defaultPage
	}
	if q.Size == 0 {
		q.Size = defaultSize
	}
	if q.AccountID > math.MaxInt64 {
		return RoundsFilter{}, validationError("account_id exceeds database range")
	}
	if !oneOf(q.Provider, "", "aws", "aliyun", "gcp") {
		return RoundsFilter{}, validationError("invalid provider")
	}
	if !oneOf(q.State, "", RoundStateLegacy, RoundStateSkipped, RoundStatePlanning, RoundStatePlanningInterrupted,
		RoundStatePlanningFailed, RoundStateRunning, RoundStateComplete, RoundStatePartial) {
		return RoundsFilter{}, validationError("invalid state")
	}
	if q.Page < 1 {
		return RoundsFilter{}, validationError("page must be at least 1")
	}
	if q.Size < 1 || q.Size > maxSize {
		return RoundsFilter{}, validationError("size must be between 1 and 200")
	}
	if q.Page-1 > math.MaxInt/q.Size {
		return RoundsFilter{}, validationError("pagination offset exceeds supported range")
	}
	skipped := true
	if q.Skipped != nil {
		skipped = *q.Skipped
	}
	return RoundsFilter{AccountID: q.AccountID, Provider: q.Provider, State: q.State, Latest: q.Latest, Skipped: skipped, Page: q.Page, Size: q.Size}, nil
}

func validateListQuery(query ListQuery) (ListFilter, error) {
	if query.Page == 0 {
		query.Page = defaultPage
	}
	if query.Size == 0 {
		query.Size = defaultSize
	}
	if query.AccountID > math.MaxInt64 {
		return ListFilter{}, validationError("account_id exceeds database range")
	}
	if query.RoundID != nil && *query.RoundID > math.MaxInt64 {
		return ListFilter{}, validationError("round_id exceeds database range")
	}
	if !oneOf(query.Provider, "", "aws", "aliyun", "gcp") {
		return ListFilter{}, validationError("invalid provider")
	}
	if !oneOf(query.LocationType, "", "global", "region", "zone") {
		return ListFilter{}, validationError("invalid location_type")
	}
	if !oneOf(query.ResourceType, "", "instance", "network", "database", "security_group", "subnet", "firewall", "planning") {
		return ListFilter{}, validationError("invalid resource_type")
	}
	if !oneOf(query.Status, "", "running", "success", "failed", "skipped") {
		return ListFilter{}, validationError("invalid status")
	}
	if query.Page < 1 {
		return ListFilter{}, validationError("page must be at least 1")
	}
	if query.Size < 1 || query.Size > maxSize {
		return ListFilter{}, validationError("size must be between 1 and 200")
	}
	if query.Page-1 > math.MaxInt/query.Size {
		return ListFilter{}, validationError("pagination offset exceeds supported range")
	}

	filter := ListFilter{
		Provider: query.Provider, LocationType: query.LocationType, Location: query.Location,
		AccountID: query.AccountID, ResourceType: query.ResourceType, Status: query.Status,
		Page: query.Page, Size: query.Size,
	}
	if query.RoundID != nil {
		filter.RoundID, filter.HasRoundID = *query.RoundID, true
	}
	if query.FocusRun != nil {
		id, err := strconv.ParseUint(*query.FocusRun, 10, 64)
		if err != nil || id == 0 || id > math.MaxInt64 {
			return ListFilter{}, validationError("focus_run must be a run id between 1 and 9223372036854775807")
		}
		filter.FocusRun, filter.HasFocus = id, true
	}
	if query.StartedAfter != "" {
		startedAfter, err := time.Parse(time.RFC3339, query.StartedAfter)
		if err != nil {
			return ListFilter{}, validationError("started_after must be RFC3339")
		}
		filter.StartedAfter = &startedAfter
	}
	return filter, nil
}

func validationError(message string) error {
	return apperr.New(apperr.CodeValidation, "common.validation", message)
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}
