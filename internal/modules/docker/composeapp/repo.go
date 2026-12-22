package composeapp

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
)

type Repo struct {
	db *gorm.DB
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

func (r *Repo) DB() *gorm.DB { return r.db }

func (r *Repo) Transaction(ctx context.Context, fn func(*gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

func nameOnly(db *gorm.DB) *gorm.DB { return db.Select("id", "name") }

func (r *Repo) withParents(tx *gorm.DB) *gorm.DB {
	return tx.Preload("Repo", nameOnly).Preload("Host", nameOnly)
}

// Create inserts the row inside tx.
func (r *Repo) Create(ctx context.Context, tx *gorm.DB, m *models.DockerComposeApp) error {
	return mapWriteError(tx.WithContext(ctx).Omit("Repo", "Host").Create(m).Error)
}

// Get returns a live application with parent names preloaded.
func (r *Repo) Get(ctx context.Context, id uint64) (*models.DockerComposeApp, error) {
	var m models.DockerComposeApp
	if err := r.withParents(r.db.WithContext(ctx)).First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// GetLive returns the live row without joins (for the deploy service).
func (r *Repo) GetLive(ctx context.Context, id uint64) (*models.DockerComposeApp, error) {
	var m models.DockerComposeApp
	if err := r.db.WithContext(ctx).First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// GetForUpdate locks the live row until the transaction ends.
func (r *Repo) GetForUpdate(ctx context.Context, tx *gorm.DB, id uint64) (*models.DockerComposeApp, error) {
	var m models.DockerComposeApp
	if err := tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// LockRepoShare and LockHostShare take a shared lock on a live parent row so a
// concurrent delete (which locks FOR UPDATE and counts live apps) cannot
// complete while a child is being attached. A missing or deleted parent
// yields gorm.ErrRecordNotFound.
func (r *Repo) LockRepoShare(ctx context.Context, tx *gorm.DB, id uint64) error {
	var m models.CredentialGitRepo
	return tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id").First(&m, id).Error
}

// CountLiveByRepoID counts live applications that use the Git repository.
// It implements gitrepo.InUseCounter and runs in the repository delete tx.
func (r *Repo) CountLiveByRepoID(ctx context.Context, tx *gorm.DB, repoID uint64) (int64, error) {
	var n int64
	err := tx.WithContext(ctx).Model(&models.DockerComposeApp{}).Where("repo_id = ?", repoID).Count(&n).Error
	return n, err
}

// DetachDeletedByRepoID clears repo_id on soft-deleted applications so the
// repository can be hard-deleted.
func (r *Repo) DetachDeletedByRepoID(ctx context.Context, tx *gorm.DB, repoID uint64) error {
	return tx.WithContext(ctx).Unscoped().Model(&models.DockerComposeApp{}).
		Where("repo_id = ? AND deleted_at IS NOT NULL", repoID).
		Update("repo_id", nil).Error
}

func (r *Repo) LockHostShare(ctx context.Context, tx *gorm.DB, id uint64) error {
	var m models.DockerHost
	return tx.WithContext(ctx).Clauses(clause.Locking{Strength: "SHARE"}).Select("id").First(&m, id).Error
}

func (r *Repo) List(ctx context.Context, q ListQuery) ([]models.DockerComposeApp, int64, error) {
	tx := r.db.WithContext(ctx).Model(&models.DockerComposeApp{})
	if s := strings.TrimSpace(q.Search); s != "" {
		pat := "%" + s + "%"
		tx = tx.Where("name ILIKE ? OR description ILIKE ? OR project_name ILIKE ?", pat, pat, pat)
	}
	if q.RepoID != 0 {
		tx = tx.Where("repo_id = ?", q.RepoID)
	}
	if q.HostID != 0 {
		tx = tx.Where("host_id = ?", q.HostID)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []models.DockerComposeApp
	if err := r.withParents(tx).
		Order("id DESC").
		Limit(q.PageSize).
		Offset((q.Page - 1) * q.PageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// UpdateFields applies a column map inside tx.
func (r *Repo) UpdateFields(ctx context.Context, tx *gorm.DB, id uint64, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return mapWriteError(tx.WithContext(ctx).
		Model(&models.DockerComposeApp{}).
		Where("id = ?", id).
		Updates(fields).Error)
}

// SetEnv stores the sealed variables and bumps env_revision atomically.
func (r *Repo) SetEnv(ctx context.Context, tx *gorm.DB, id uint64, enc []byte, keys []string) error {
	return tx.WithContext(ctx).Model(&models.DockerComposeApp{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"env_enc":      enc,
			"env_keys":     models.StringArray(keys),
			"env_revision": gorm.Expr("env_revision + 1"),
		}).Error
}

// MarkDeployed records a successful up.
func (r *Repo) MarkDeployed(ctx context.Context, tx *gorm.DB, appID uint64, sha string, envRevision int) error {
	return tx.WithContext(ctx).Model(&models.DockerComposeApp{}).
		Where("id = ?", appID).
		Updates(map[string]any{
			"last_deployed_sha":          sha,
			"last_deployed_env_revision": envRevision,
			"runtime_state":              "deployed",
			"ever_deployed":              true,
			"last_deploy_status":         "succeeded",
		}).Error
}

// Source is the repository, branch and directory a deployment fetched.
type Source struct {
	RepoID uint64
	Branch string
	Path   string
}

func (s Source) fields(into map[string]any) map[string]any {
	into["deployed_repo_id"] = s.RepoID
	into["deployed_branch"] = s.Branch
	into["deployed_path"] = s.Path
	return into
}

// MarkDeployedAt records a successful up and its source only while the
// application still targets hostID and project; it reports whether the row
// was updated.
func (r *Repo) MarkDeployedAt(ctx context.Context, tx *gorm.DB, appID, hostID uint64, project, sha string, envRevision int, src Source) (bool, error) {
	res := tx.WithContext(ctx).Model(&models.DockerComposeApp{}).
		Where("id = ? AND host_id = ? AND project_name = ?", appID, hostID, project).
		Updates(src.fields(map[string]any{
			"last_deployed_sha":          sha,
			"last_deployed_env_revision": envRevision,
			"runtime_state":              "deployed",
			"ever_deployed":              true,
			"last_deploy_status":         "succeeded",
		}))
	return res.RowsAffected == 1, res.Error
}

// MarkDelivered sets ever_deployed once an up has placed files in the managed
// directory of hostID/project under root, even if later steps fail. The
// deployed source is left alone: it must stay paired with last_deployed_sha,
// which only a successful up sets (MarkDeployedAt). It reports whether the
// application still targets that host and project and the host still has
// that compose root.
func (r *Repo) MarkDelivered(ctx context.Context, tx *gorm.DB, appID, hostID uint64, project, root string) (bool, error) {
	res := tx.WithContext(ctx).Model(&models.DockerComposeApp{}).
		Where("id = ? AND host_id = ? AND project_name = ?", appID, hostID, project).
		Where("EXISTS (SELECT 1 FROM docker_hosts h WHERE h.id = ? AND h.compose_root = ?)", hostID, root).
		Update("ever_deployed", true)
	return res.RowsAffected == 1, res.Error
}

// CountActiveDeployments counts pending or running deployments of an app.
func (r *Repo) CountActiveDeployments(ctx context.Context, tx *gorm.DB, appID uint64) (int64, error) {
	var n int64
	err := tx.WithContext(ctx).Model(&models.DockerComposeDeployment{}).
		Where("app_id = ? AND status IN ?", appID, []string{"pending", "running"}).
		Count(&n).Error
	return n, err
}

// MarkRuntime sets the runtime state and last deploy status; an empty argument
// leaves its column unchanged.
func (r *Repo) MarkRuntime(ctx context.Context, tx *gorm.DB, appID uint64, state, lastStatus string) error {
	fields := map[string]any{}
	if state != "" {
		fields["runtime_state"] = state
	}
	if lastStatus != "" {
		fields["last_deploy_status"] = lastStatus
	}
	if len(fields) == 0 {
		return nil
	}
	return tx.WithContext(ctx).Model(&models.DockerComposeApp{}).
		Where("id = ?", appID).Updates(fields).Error
}

// SoftDeleteTx marks the row deleted and drops the sealed variables in the
// same statement, so historical rows never retain secret material.
func (r *Repo) SoftDeleteTx(ctx context.Context, tx *gorm.DB, id uint64) error {
	return tx.WithContext(ctx).Model(&models.DockerComposeApp{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"deleted_at": time.Now(),
			"env_enc":    nil,
			"env_keys":   models.StringArray{},
		}).Error
}

// LastDeployment returns the newest deployment of any action, or nil.
func (r *Repo) LastDeployment(ctx context.Context, appID uint64) (*models.DockerComposeDeployment, error) {
	var d models.DockerComposeDeployment
	err := r.db.WithContext(ctx).Where("app_id = ?", appID).Order("id DESC").First(&d).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// LastSuccessfulUp returns the newest succeeded up deployment, or nil.
func (r *Repo) LastSuccessfulUp(ctx context.Context, appID uint64) (*models.DockerComposeDeployment, error) {
	var d models.DockerComposeDeployment
	err := r.db.WithContext(ctx).
		Where("app_id = ? AND action = 'up' AND status = 'succeeded'", appID).
		Order("id DESC").First(&d).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// mapWriteError translates uniqueness races that slip past service checks.
func mapWriteError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	switch pgErr.ConstraintName {
	case "docker_compose_apps_name_unique":
		return apperr.Wrap(err, apperr.CodeConflict, "docker.compose_app.name_taken", "compose application name already exists")
	case "docker_compose_apps_host_project_unique":
		return apperr.Wrap(err, apperr.CodeDockerComposeProjectExists, "docker.compose_app.project_exists",
			"compose project name is already used on this host")
	}
	return err
}
