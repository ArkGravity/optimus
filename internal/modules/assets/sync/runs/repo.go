package runs

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

type Repo struct{ db *gorm.DB }

var ErrRunNotRunning = errors.New("sync run is missing or no longer running")

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

// List returns runs of live accounts that g reads in whole. Runs reveal an
// account's sync activity across all families, so partial-grant holders and
// action-only holders see none. The count and the page are read in one
// read-only REPEATABLE READ transaction, so the total matches the page.
func (r *Repo) List(ctx context.Context, g scope.Grants, filter ListFilter) ([]Summary, int64, error) {
	readable, readableArgs := g.WholeAccountReadPredicate("r.cloud_account_id")
	if readable == "FALSE" {
		return []Summary{}, 0, nil
	}
	var items []Summary
	var total int64
	err := r.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		var err error
		items, total, err = list(db, readable, readableArgs, filter)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func list(db *gorm.DB, readable string, readableArgs []any, filter ListFilter) ([]Summary, int64, error) {
	query := db.Table("assets_sync_runs AS r").
		Joins("JOIN cloud_accounts ON cloud_accounts.id = r.cloud_account_id AND cloud_accounts.deleted_at IS NULL").
		Where(readable, readableArgs...)
	if filter.Provider != "" {
		query = query.Where("r.provider = ?", filter.Provider)
	}
	if filter.LocationType != "" {
		query = query.Where("r.location_type = ?", filter.LocationType)
	}
	if filter.Location != "" {
		query = query.Where("r.location = ?", filter.Location)
	}
	if filter.AccountID != 0 {
		query = query.Where("r.cloud_account_id = ?", filter.AccountID)
	}
	if filter.ResourceType != "" {
		query = query.Where("r.resource_type = ?", filter.ResourceType)
	}
	if filter.Status != "" {
		query = query.Where("r.status = ?", filter.Status)
	}
	if filter.StartedAfter != nil {
		query = query.Where("r.started_at >= ?", *filter.StartedAfter)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []struct {
		models.AssetsSyncRun
		CloudAccountName string `gorm:"column:cloud_account_name"`
	}
	err := query.
		Select("r.*, cloud_accounts.name AS cloud_account_name").
		Order("r.started_at DESC, r.id DESC").
		Offset((filter.Page - 1) * filter.Size).
		Limit(filter.Size).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}

	items := make([]Summary, len(rows))
	for i := range rows {
		row := rows[i]
		items[i] = Summary{
			ID: row.ID, CloudAccountID: row.CloudAccountID, CloudAccountName: row.CloudAccountName,
			Provider: row.Provider, LocationType: row.LocationType, Location: row.Location, ScopeRevision: row.ScopeRevision,
			Region: row.Region, ResourceType: row.ResourceType, StartedAt: row.StartedAt,
			FinishedAt: row.FinishedAt, Status: row.Status, ItemsSeen: row.ItemsSeen,
			ItemsSoftDeleted: row.ItemsSoftDeleted, Error: row.Error, ErrorCode: row.ErrorCode,
			Trigger: row.Trigger, TriggeredByUserID: row.TriggeredByUserID,
		}
	}
	return items, total, nil
}

type InsertRequest struct {
	CloudAccountID    uint64
	Provider          string
	LocationType      string
	Location          string
	ScopeRevision     int64
	Region            string
	ResourceType      string
	Trigger           string
	TriggeredByUserID *uint64
}

func (r *Repo) Insert(ctx context.Context, req InsertRequest) (uint64, error) {
	// Older callers specify only account and region. Read authoritative account
	// metadata, including deleted history, rather than assuming the AWS provider.
	if req.Provider == "" || req.ScopeRevision == 0 {
		var account models.CloudAccount
		if err := r.db.WithContext(ctx).Unscoped().Select("id", "provider", "scope_revision").First(&account, req.CloudAccountID).Error; err != nil {
			return 0, err
		}
		if req.Provider == "" {
			req.Provider = account.Provider
		}
		if req.ScopeRevision == 0 {
			req.ScopeRevision = account.ScopeRevision
		}
	}
	if req.LocationType == "" {
		req.LocationType = "region"
	}
	if req.Location == "" && req.LocationType == "region" {
		req.Location = req.Region
	}
	row := &models.AssetsSyncRun{
		CloudAccountID: req.CloudAccountID,
		Provider:       req.Provider, LocationType: req.LocationType, Location: req.Location, ScopeRevision: req.ScopeRevision,
		Region:            req.Region,
		ResourceType:      req.ResourceType,
		StartedAt:         time.Now(),
		Status:            "running",
		Trigger:           req.Trigger,
		TriggeredByUserID: req.TriggeredByUserID,
	}
	if err := r.db.WithContext(ctx).Create(row).Error; err != nil {
		return 0, err
	}
	return row.ID, nil
}

type FinishRequest struct {
	Status           string
	ItemsSeen        int32
	ItemsSoftDeleted int32
	Error            string
	ErrorCode        int32
}

func (r *Repo) Finish(ctx context.Context, id uint64, req FinishRequest) error {
	now := time.Now()
	result := r.db.WithContext(ctx).Model(&models.AssetsSyncRun{}).
		Where("id = ? AND status = ?", id, "running").
		Updates(map[string]any{
			"finished_at":       &now,
			"status":            req.Status,
			"items_seen":        req.ItemsSeen,
			"items_softdeleted": req.ItemsSoftDeleted,
			"error":             req.Error,
			"error_code":        req.ErrorCode,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRunNotRunning
	}
	return nil
}

func (r *Repo) Prune(ctx context.Context, olderThanDays int) (int64, error) {
	if olderThanDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().AddDate(0, 0, -olderThanDays)
	result := r.db.WithContext(ctx).Where("started_at < ?", cutoff).Delete(&models.AssetsSyncRun{})
	return result.RowsAffected, result.Error
}
