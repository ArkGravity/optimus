package account

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy/policyrows"
)

type Repo struct {
	db *gorm.DB
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

func (r *Repo) DB() *gorm.DB { return r.db }

func (r *Repo) Create(ctx context.Context, row *models.CloudAccount) error {
	return mapWriteError(r.db.WithContext(ctx).Create(row).Error)
}

func (r *Repo) CreateTx(ctx context.Context, tx *gorm.DB, row *models.CloudAccount) error {
	return mapWriteError(tx.WithContext(ctx).Create(row).Error)
}

// ValidateCloudKeyTx reads only metadata and ciphertext presence. Callers hold
// the credential advisory lock so deletion and conversion cannot race binding.
func (r *Repo) ValidateCloudKeyTx(ctx context.Context, tx *gorm.DB, id uint64, provider string) error {
	var row struct {
		Provider, AuthType, ServiceAccountEmail, CredentialProjectID string
		HasAccessKey, HasSecretKey, HasJSON                          bool
	}
	err := tx.WithContext(ctx).Model(&models.CredentialCloudKey{}).
		Select("provider, auth_type, service_account_email, credential_project_id, octet_length(access_key_id_enc) > 0 AS has_access_key, octet_length(secret_access_key_enc) > 0 AS has_secret_key, octet_length(service_account_json_enc) > 0 AS has_json").
		Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.New(errs.CodeAssetsCloudKeyNotFound, errs.KeyCloudKeyNotFound, "cloud key not found")
	}
	if err != nil {
		return err
	}
	usable := row.Provider == provider
	switch provider {
	case "aws", "aliyun":
		usable = usable && row.AuthType == "access_key" && row.HasAccessKey && row.HasSecretKey && !row.HasJSON
	case "gcp":
		usable = usable && row.AuthType == "service_account_json" && row.HasJSON && !row.HasAccessKey && !row.HasSecretKey && row.ServiceAccountEmail != "" && row.CredentialProjectID != ""
	default:
		usable = false
	}
	if !usable {
		return configError("cloud key does not provide usable authentication for this provider")
	}
	return nil
}

func (r *Repo) FindByID(ctx context.Context, id uint64) (*models.CloudAccount, error) {
	return findByID(ctx, r.db, id)
}

// FindByIDForUpdate locks one live account for mutation. Task 8 sweep
// persistence must take this lock and recheck both account liveness and the
// enabled region before writing discovered resources.
func (r *Repo) FindByIDForUpdate(ctx context.Context, tx *gorm.DB, id uint64) (*models.CloudAccount, error) {
	return findByID(ctx, tx.Clauses(clause.Locking{Strength: "UPDATE"}), id)
}

func findByID(ctx context.Context, db *gorm.DB, id uint64) (*models.CloudAccount, error) {
	var row models.CloudAccount
	if err := db.WithContext(ctx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperr.New(errs.CodeAssetsCloudAccountNotFound, errs.KeyCloudAccountNotFound, "cloud account not found")
		}
		return nil, err
	}
	return &row, nil
}

func (r *Repo) Update(ctx context.Context, id uint64, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return mapWriteError(r.db.WithContext(ctx).
		Model(&models.CloudAccount{}).
		Where("id = ?", id).
		Updates(fields).Error)
}

func (r *Repo) UpdateTx(ctx context.Context, tx *gorm.DB, id uint64, fields map[string]any) (int64, error) {
	if len(fields) == 0 {
		return 0, nil
	}
	result := tx.WithContext(ctx).
		Model(&models.CloudAccount{}).
		Where("id = ?", id).
		Updates(fields)
	return result.RowsAffected, mapWriteError(result.Error)
}

func (r *Repo) SoftDelete(ctx context.Context, id uint64) error {
	return r.db.WithContext(ctx).Delete(&models.CloudAccount{}, id).Error
}

func (r *Repo) SoftDeleteTx(ctx context.Context, tx *gorm.DB, id uint64) (int64, error) {
	result := tx.WithContext(ctx).Delete(&models.CloudAccount{}, id)
	return result.RowsAffected, result.Error
}

func (r *Repo) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

// List returns the live accounts visible under g; soft-deleted accounts are
// never listed. The enabled filter matches only rows whose enabled flag g may
// read (full detail), so list and count never reveal it for limited rows.
// The count, the page and its sync activity are read in one read-only
// REPEATABLE READ transaction, so the total always matches the page.
func (r *Repo) List(ctx context.Context, q ListQuery, g scope.Grants) ([]Summary, int64, error) {
	_, size, offset, err := paginationOffset(q.Page, q.Size)
	if err != nil {
		return nil, 0, err
	}
	var items []Summary
	var total int64
	err = r.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		tx := db.Model(&models.CloudAccount{})
		visible, visibleArgs := g.AccountVisiblePredicate("id")
		tx = tx.Where(visible, visibleArgs...)
		if value := strings.TrimSpace(q.Q); value != "" {
			tx = tx.Where("name ILIKE ?", "%"+value+"%")
		}
		if provider := strings.TrimSpace(q.Provider); provider != "" {
			tx = tx.Where("provider = ?", provider)
		}
		if q.Enabled != nil {
			readable, readableArgs := detailReadablePredicate(g, "id")
			tx = tx.Where("enabled = ?", *q.Enabled).Where(readable, readableArgs...)
		}

		if err := tx.Count(&total).Error; err != nil {
			return err
		}
		var rows []models.CloudAccount
		if err := tx.Order("id DESC").Limit(size).Offset(offset).Find(&rows).Error; err != nil {
			return err
		}

		// Sync activity is detail-only: limited rows never query it.
		accountIDs := make([]uint64, 0, len(rows))
		for i := range rows {
			if CanReadDetail(g, rows[i].ID) {
				accountIDs = append(accountIDs, rows[i].ID)
			}
		}
		latest, err := latestSyncRuns(ctx, db, accountIDs)
		if err != nil {
			return err
		}
		items = make([]Summary, 0, len(rows))
		for i := range rows {
			sync := latest[rows[i].ID]
			items = append(items, toSummary(rows[i], "", sync.startedAt, sync.status))
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// detailReadablePredicate is the SQL form of CanReadDetail.
func detailReadablePredicate(g scope.Grants, col string) (string, []any) {
	whole, wholeArgs := g.WholeAccountReadPredicate(col)
	manage, manageArgs := g.ActionPredicate(col, scope.ActionManage)
	return "(" + whole + " OR " + manage + ")", append(wholeArgs, manageArgs...)
}

func paginationOffset(page, size int) (int, int, int, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if page-1 > math.MaxInt/size {
		return 0, 0, 0, apperr.New(apperr.CodeValidation, "common.validation", "pagination offset is too large")
	}
	return page, size, (page - 1) * size, nil
}

func (r *Repo) FindNameAlive(ctx context.Context, name string, excludeID uint64) (bool, error) {
	return findNameAlive(ctx, r.db, name, excludeID)
}

func (r *Repo) FindNameAliveTx(ctx context.Context, tx *gorm.DB, name string, excludeID uint64) (bool, error) {
	return findNameAlive(ctx, tx, name, excludeID)
}

func findNameAlive(ctx context.Context, db *gorm.DB, name string, excludeID uint64) (bool, error) {
	tx := db.WithContext(ctx).Model(&models.CloudAccount{}).Where("name = ?", name)
	if excludeID != 0 {
		tx = tx.Where("id <> ?", excludeID)
	}
	var count int64
	if err := tx.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// DeletePoliciesForAccountTx removes the access policies that name the
// account and returns their IDs in ascending order. All-accounts policies
// carry no account ID and are untouched.
// Rows are locked in ID order first (policyrows.DeleteTx), the order every
// subject deletion uses too.
func (r *Repo) DeletePoliciesForAccountTx(ctx context.Context, tx *gorm.DB, accountID uint64) ([]uint64, error) {
	return policyrows.DeleteTx(tx.WithContext(ctx), policyrows.ByAccount, accountID)
}

func (r *Repo) CountByCloudKeyID(ctx context.Context, cloudKeyID uint64) (int64, error) {
	return countByCloudKeyID(ctx, r.db, cloudKeyID)
}

func (r *Repo) CountByCloudKeyIDTx(ctx context.Context, tx *gorm.DB, cloudKeyID uint64) (int64, error) {
	return countByCloudKeyID(ctx, tx, cloudKeyID)
}

func countByCloudKeyID(ctx context.Context, db *gorm.DB, cloudKeyID uint64) (int64, error) {
	var count int64
	err := db.WithContext(ctx).
		Model(&models.CloudAccount{}).
		Where("cloudkey_id = ?", cloudKeyID).
		Count(&count).Error
	return count, err
}

type cascadeTarget struct {
	// newModel returns a fresh model of the target, used to bind the target
	// to its schema table.
	newModel func() any
	// table is the schema table of newModel's model; it names the target's
	// unitspec descriptor (native-ID column) and the cascade statement.
	table  string
	global bool
}

func model[T any]() any { return new(T) }

// cascadeTargets is the fixed cascade allowlist; a test asserts it equals
// unitspec.Tables(), each table equals its model's schema table, and global
// is set exactly for the GCP global families.
var cascadeTargets = []cascadeTarget{
	{model[models.AWSSecurityGroup], models.AWSSecurityGroup{}.TableName(), false},
	{model[models.AWSInstance], models.AWSInstance{}.TableName(), false},
	{model[models.AWSVPC], models.AWSVPC{}.TableName(), false},
	{model[models.AWSSubnet], models.AWSSubnet{}.TableName(), false},
	{model[models.AWSDatabase], models.AWSDatabase{}.TableName(), false},
	{model[models.AliyunInstance], models.AliyunInstance{}.TableName(), false},
	{model[models.AliyunVPC], models.AliyunVPC{}.TableName(), false},
	{model[models.AliyunVSwitch], models.AliyunVSwitch{}.TableName(), false},
	{model[models.AliyunDatabase], models.AliyunDatabase{}.TableName(), false},
	{model[models.AliyunSecurityGroup], models.AliyunSecurityGroup{}.TableName(), false},
	{model[models.GCPInstance], models.GCPInstance{}.TableName(), false},
	{model[models.GCPNetwork], models.GCPNetwork{}.TableName(), true},
	{model[models.GCPSubnet], models.GCPSubnet{}.TableName(), false},
	{model[models.GCPDatabase], models.GCPDatabase{}.TableName(), false},
	{model[models.GCPFirewall], models.GCPFirewall{}.TableName(), true},
}

// CascadeResult is what one cascade soft-deleted: the database time it
// wrote as deleted_at, every row it tombstoned and their count.
type CascadeResult struct {
	Now   time.Time
	Rows  []changes.ExitRow
	Total int64
}

// CascadeSoftDeleteResources soft-deletes the account's live resources and
// returns how many rows it tombstoned; see CascadeSoftDeleteResourcesReturning.
func (r *Repo) CascadeSoftDeleteResources(ctx context.Context, tx *gorm.DB, accountID uint64, regions []string) (int64, error) {
	res, err := r.CascadeSoftDeleteResourcesReturning(ctx, tx, accountID, regions)
	return res.Total, err
}

// CascadeSoftDeleteResourcesReturning uses a fixed table allowlist. Region
// removal skips global GCP families; deleting an account covers every
// provider family. One database time is read first and written as
// deleted_at by every table's UPDATE … RETURNING; rows already deleted are
// never touched again. Each table's cursor is drained and closed before the
// next statement, so the caller may write on tx afterwards.
func (r *Repo) CascadeSoftDeleteResourcesReturning(ctx context.Context, tx *gorm.DB, accountID uint64, regions []string) (CascadeResult, error) {
	if tx == nil {
		var res CascadeResult
		err := r.Transaction(ctx, func(tx *gorm.DB) error {
			var err error
			res, err = r.CascadeSoftDeleteResourcesReturning(ctx, tx, accountID, regions)
			return err
		})
		return res, err
	}
	tx = tx.Session(&gorm.Session{NewDB: true, Context: ctx})
	var res CascadeResult
	if err := tx.Raw("SELECT clock_timestamp()").Scan(&res.Now).Error; err != nil {
		return CascadeResult{}, err
	}
	for _, target := range cascadeTargets {
		if len(regions) > 0 && target.global {
			continue
		}
		_, d, ok := unitspec.DescriptorByTable(target.table)
		if !ok {
			return CascadeResult{}, errors.New("account: cascade table outside unitspec")
		}
		query := "UPDATE " + target.table + " SET deleted_at = ?::timestamptz WHERE cloud_account_id = ? AND deleted_at IS NULL"
		args := []any{res.Now, accountID}
		if len(regions) > 0 {
			query += " AND region = ANY(?::text[])"
			args = append(args, models.StringArray(regions))
		}
		query += " RETURNING id, " + d.NativeIDColumn + ", region, last_seen_at"
		if err := cascadeTableTx(tx, target.table, query, args, &res.Rows); err != nil {
			return CascadeResult{}, err
		}
	}
	res.Total = int64(len(res.Rows))
	return res, nil
}

// cascadeTableTx runs one cascade statement and appends its returned rows,
// closing the cursor before it returns.
func cascadeTableTx(tx *gorm.DB, table, query string, args []any, out *[]changes.ExitRow) (err error) {
	rows, err := tx.Raw(query, args...).Rows()
	if err != nil {
		return err
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()
	for rows.Next() {
		row := changes.ExitRow{Table: table}
		var id int64
		if err := rows.Scan(&id, &row.NativeID, &row.Region, &row.LastSeenAt); err != nil {
			return err
		}
		row.AssetRowID = uint64(id)
		*out = append(*out, row)
	}
	return rows.Err()
}

func (r *Repo) CloudKeyNames(ctx context.Context, ids []uint64) (map[uint64]string, error) {
	return cloudKeyNames(ctx, r.db, ids)
}

func cloudKeyNames(ctx context.Context, db *gorm.DB, ids []uint64) (map[uint64]string, error) {
	names := make(map[uint64]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	var rows []struct {
		ID   uint64
		Name string
	}
	if err := db.WithContext(ctx).
		Model(&models.CredentialCloudKey{}).
		Select("id", "name").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	return names, nil
}

type latestSync struct {
	startedAt *time.Time
	status    string
}

func latestSyncRuns(ctx context.Context, db *gorm.DB, accountIDs []uint64) (map[uint64]latestSync, error) {
	result := make(map[uint64]latestSync, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}
	var rows []struct {
		CloudAccountID uint64
		StartedAt      time.Time
		Status         string
	}
	if err := db.WithContext(ctx).
		Model(&models.AssetsSyncRun{}).
		Select("DISTINCT ON (cloud_account_id) cloud_account_id, started_at, status").
		Where("cloud_account_id IN ?", accountIDs).
		Order("cloud_account_id, started_at DESC, id DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		startedAt := row.StartedAt
		result[row.CloudAccountID] = latestSync{startedAt: &startedAt, status: row.Status}
	}
	return result, nil
}

func toSummary(row models.CloudAccount, cloudKeyName string, lastSyncAt *time.Time, lastSyncStatus string) Summary {
	return Summary{
		ID:                row.ID,
		Name:              row.Name,
		Provider:          row.Provider,
		ProjectID:         row.ProjectID,
		ExternalAccountID: row.ExternalAccountID,
		ScopeRevision:     row.ScopeRevision,
		CloudKeyID:        row.CloudKeyID,
		CloudKeyName:      cloudKeyName,
		RegionsCount:      len(row.EnabledRegions),
		Enabled:           row.Enabled,
		LastSyncAt:        lastSyncAt,
		LastSyncStatus:    lastSyncStatus,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

func toDetail(row models.CloudAccount, cloudKeyName string, lastSyncAt *time.Time, lastSyncStatus string) Detail {
	return Detail{
		Summary:        toSummary(row, cloudKeyName, lastSyncAt, lastSyncStatus),
		EnabledRegions: append([]string(nil), row.EnabledRegions...),
		Description:    row.Description,
	}
}

func mapWriteError(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_cloud_accounts_name_alive" {
		return apperr.Wrap(err, errs.CodeAssetsCloudAccountNameConflict, errs.KeyCloudAccountNameConflict, nameUnavailableMessage)
	}
	return err
}
