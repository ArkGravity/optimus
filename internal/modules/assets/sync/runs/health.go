package runs

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// healthBetweenReads is a test seam called inside the health transaction
// after the unit page is read and before planning is read.
var healthBetweenReads func()

type healthRepository interface {
	Health(context.Context, scope.Grants, HealthFilter, time.Duration) ([]HealthItem, int64, []PlanningItem, error)
}

// WithHealth enables the sync health read. runningBound is the age after
// which a still-running run is reported as interrupted.
func (s *Service) WithHealth(repo healthRepository, runningBound time.Duration) *Service {
	s.health = repo
	s.runningBound = runningBound
	return s
}

func (s *Service) Health(ctx context.Context, q HealthQuery) (*HealthResponse, error) {
	filter, err := validateHealthQuery(q)
	if err != nil {
		return nil, err
	}
	if s.health == nil {
		return nil, apperr.New(apperr.CodeInternal, "common.internal", "sync health is not available")
	}
	items, total, planning, err := s.health.Health(ctx, scope.FromContext(ctx), filter, s.runningBound)
	if err != nil {
		return nil, apperr.Wrap(err, apperr.CodeDBError, "common.database_error", "database operation failed")
	}
	if items == nil {
		items = []HealthItem{}
	}
	if planning == nil {
		planning = []PlanningItem{}
	}
	return &HealthResponse{Items: items, Total: total, Planning: planning}, nil
}

func validateHealthQuery(q HealthQuery) (HealthFilter, error) {
	if q.Page == 0 {
		q.Page = defaultPage
	}
	if q.Size == 0 {
		q.Size = defaultSize
	}
	if q.AccountID > math.MaxInt64 {
		return HealthFilter{}, validationError("account_id exceeds database range")
	}
	if !oneOf(q.Provider, "", "aws", "aliyun", "gcp") {
		return HealthFilter{}, validationError("invalid provider")
	}
	if !oneOf(q.ResourceType, "", "instance", "network", "database", "security_group", "subnet", "firewall") {
		return HealthFilter{}, validationError("invalid resource_type")
	}
	if !oneOf(q.State, "", "ok", "empty", "failed", "running", "interrupted") {
		return HealthFilter{}, validationError("invalid state")
	}
	if q.Page < 1 {
		return HealthFilter{}, validationError("page must be at least 1")
	}
	if q.Size < 1 || q.Size > maxSize {
		return HealthFilter{}, validationError("size must be between 1 and 200")
	}
	if q.Page-1 > math.MaxInt/q.Size {
		return HealthFilter{}, validationError("pagination offset exceeds supported range")
	}
	return HealthFilter(q), nil
}

// Health derives per-unit sync health from runs of live accounts that g reads
// whole. A unit is (account, resource_type, location_type, location) at the
// account's current scope_revision; skipped and planning runs never form one.
// Units, their count and the planning array are read in one read-only
// REPEATABLE READ transaction, with transaction_timestamp() as the time base.
func (r *Repo) Health(ctx context.Context, g scope.Grants, f HealthFilter, runningBound time.Duration) ([]HealthItem, int64, []PlanningItem, error) {
	readable, readableArgs := g.WholeAccountReadPredicate("a.id")
	if readable == "FALSE" {
		return []HealthItem{}, 0, []PlanningItem{}, nil
	}
	accountWhere := []string{"a.deleted_at IS NULL", readable}
	accountArgs := append([]any{}, readableArgs...)
	if f.AccountID != 0 {
		accountWhere = append(accountWhere, "a.id = ?")
		accountArgs = append(accountArgs, f.AccountID)
	}
	if f.Provider != "" {
		accountWhere = append(accountWhere, "a.provider = ?")
		accountArgs = append(accountArgs, f.Provider)
	}
	accountSQL := strings.Join(accountWhere, " AND ")
	boundSecs := runningBound.Seconds()

	var (
		items    []HealthItem
		total    int64
		planning []PlanningItem
	)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		items, total, err = healthUnits(tx, accountSQL, accountArgs, f, boundSecs)
		if err != nil {
			return err
		}
		if healthBetweenReads != nil {
			healthBetweenReads()
		}
		planning, err = healthPlanning(tx, accountSQL, accountArgs, boundSecs)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, nil, err
	}
	return items, total, planning, nil
}

// runningStateSQL maps a run's status to running or interrupted by age; callers
// handle success and failed first.
const runningStateSQL = "CASE WHEN %s.started_at > transaction_timestamp() - make_interval(secs => ?) THEN 'running' ELSE 'interrupted' END"

type healthUnitRow struct {
	CloudAccountID          uint64
	CloudAccountName        string
	Provider                string
	ScopeRevision           int64
	ResourceType            string
	LocationType            string
	Location                string
	Region                  string
	State                   string
	RunID                   uint64
	StartedAt               time.Time
	FinishedAt              *time.Time
	Status                  string
	ErrorCode               *int32
	SuccessID               *uint64
	SuccessFinishedAt       *time.Time
	SuccessItemsSeen        *int64
	SuccessItemsSoftDeleted *int64
}

func healthUnits(tx *gorm.DB, accountSQL string, accountArgs []any, f HealthFilter, boundSecs float64) ([]HealthItem, int64, error) {
	runWhere := "r.status <> 'skipped' AND r.resource_type <> 'planning'"
	args := append([]any{}, accountArgs...)
	if f.ResourceType != "" {
		runWhere += " AND r.resource_type = ?"
		args = append(args, f.ResourceType)
	}
	args = append(args, boundSecs)
	unitsCTE := `
WITH cur AS (
  SELECT r.*, a.name AS cloud_account_name, a.provider AS account_provider
  FROM assets_sync_runs r
  JOIN cloud_accounts a ON a.id = r.cloud_account_id AND r.scope_revision = a.scope_revision
  WHERE ` + accountSQL + ` AND ` + runWhere + `
), attempt AS (
  SELECT DISTINCT ON (cloud_account_id, resource_type, location_type, location) *
  FROM cur
  ORDER BY cloud_account_id, resource_type, location_type, location, started_at DESC, id DESC
), success AS (
  SELECT DISTINCT ON (cloud_account_id, resource_type, location_type, location)
    cloud_account_id, resource_type, location_type, location, id, finished_at, items_seen, items_softdeleted
  FROM cur
  WHERE status = 'success'
  ORDER BY cloud_account_id, resource_type, location_type, location, started_at DESC, id DESC
), units AS (
  SELECT t.cloud_account_id, t.cloud_account_name, t.account_provider AS provider, t.scope_revision,
    t.resource_type, t.location_type, t.location, t.region,
    t.id AS run_id, t.started_at, t.finished_at, t.status,
    CASE WHEN t.status = 'failed' THEN t.error_code END AS error_code,
    s.id AS success_id, s.finished_at AS success_finished_at,
    s.items_seen AS success_items_seen, s.items_softdeleted AS success_items_soft_deleted,
    CASE WHEN t.status = 'success' AND t.items_seen > 0 THEN 'ok'
         WHEN t.status = 'success' THEN 'empty'
         WHEN t.status = 'failed' THEN 'failed'
         ELSE ` + strings.Replace(runningStateSQL, "%s", "t", 1) + ` END AS state
  FROM attempt t
  LEFT JOIN success s USING (cloud_account_id, resource_type, location_type, location)
)`
	stateWhere := ""
	if f.State != "" {
		stateWhere = " WHERE state = ?"
		args = append(args, f.State)
	}

	var total int64
	if err := tx.Raw(unitsCTE+" SELECT count(*) FROM units"+stateWhere, args...).Scan(&total).Error; err != nil {
		return nil, 0, err
	}
	pageArgs := append(append([]any{}, args...), f.Size, (f.Page-1)*f.Size)
	var rows []healthUnitRow
	err := tx.Raw(unitsCTE+` SELECT cloud_account_id, cloud_account_name, provider, scope_revision, resource_type,
  location_type, location, region, state, run_id, started_at, finished_at, status, error_code,
  success_id, success_finished_at, success_items_seen, success_items_soft_deleted
FROM units`+stateWhere+`
ORDER BY cloud_account_name, cloud_account_id, resource_type, location_type, location
LIMIT ? OFFSET ?`, pageArgs...).Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	items := make([]HealthItem, len(rows))
	for i, row := range rows {
		items[i] = HealthItem{
			CloudAccountID: row.CloudAccountID, CloudAccountName: row.CloudAccountName, Provider: row.Provider,
			ScopeRevision: row.ScopeRevision, ResourceType: row.ResourceType, LocationType: row.LocationType,
			Location: row.Location, Region: row.Region, State: row.State,
			LastAttempt: HealthAttempt{RunID: row.RunID, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt, Status: row.Status, ErrorCode: row.ErrorCode},
		}
		if row.SuccessID != nil {
			success := &HealthSuccess{RunID: *row.SuccessID}
			if row.SuccessFinishedAt != nil {
				success.FinishedAt = *row.SuccessFinishedAt
			}
			if row.SuccessItemsSeen != nil {
				success.ItemsSeen = *row.SuccessItemsSeen
			}
			if row.SuccessItemsSoftDeleted != nil {
				success.ItemsSoftDeleted = *row.SuccessItemsSoftDeleted
			}
			items[i].LastSuccess = success
		}
	}
	return items, total, nil
}

func healthPlanning(tx *gorm.DB, accountSQL string, accountArgs []any, boundSecs float64) ([]PlanningItem, error) {
	args := append([]any{boundSecs}, accountArgs...)
	var rows []PlanningItem
	err := tx.Raw(`
SELECT * FROM (
  SELECT DISTINCT ON (r.cloud_account_id)
    r.cloud_account_id, a.name AS cloud_account_name, a.provider, r.scope_revision,
    r.id AS run_id, r.started_at, r.finished_at, r.status,
    CASE WHEN r.status = 'success' THEN 'planned'
         WHEN r.status = 'failed' THEN 'failed'
         ELSE `+strings.Replace(runningStateSQL, "%s", "r", 1)+` END AS state,
    CASE WHEN r.status = 'failed' THEN r.error_code END AS error_code
  FROM assets_sync_runs r
  JOIN cloud_accounts a ON a.id = r.cloud_account_id AND r.scope_revision = a.scope_revision
  WHERE `+accountSQL+` AND r.resource_type = 'planning' AND r.status <> 'skipped'
  ORDER BY r.cloud_account_id, r.started_at DESC, r.id DESC
) p
ORDER BY cloud_account_name, cloud_account_id`, args...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []PlanningItem{}
	}
	return rows, nil
}
