package deploy

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/docker/composeapp"
)

const activeIndex = "docker_compose_deployments_active_unique"

// Store is the persistence the runner needs. Every mutation that carries an
// audit event records it in the same transaction.
type Store interface {
	// App returns the live application or a not-found business error.
	App(ctx context.Context, id uint64) (*models.DockerComposeApp, error)
	// LastSuccessfulUp returns the newest succeeded up deployment, or nil.
	LastSuccessfulUp(ctx context.Context, appID uint64) (*models.DockerComposeDeployment, error)
	// LastDelivered returns the newest up that completed Replace (its manifest
	// is non-empty), whatever its final status, or nil.
	LastDelivered(ctx context.Context, appID uint64) (*models.DockerComposeDeployment, error)
	// MarkDelivered records a completed Replace: ever_deployed on the app and
	// the delivered manifest on the deployment. A changed target fails with
	// docker.compose.target_changed.
	MarkDelivered(ctx context.Context, d Delivered) error
	// Insert adds a deployment for a live application. A second active
	// deployment fails with CodeDockerDeploymentBusy.
	Insert(ctx context.Context, d *models.DockerComposeDeployment, ev audit.Event) error
	// Claim moves a pending deployment to running; nil when it was not pending.
	Claim(ctx context.Context, id uint64) (*models.DockerComposeDeployment, error)
	// Finish finalizes a running deployment and applies the app effects.
	// Deployed applies only to the job's target; otherwise it fails with
	// docker.compose.target_changed and nothing is written.
	Finish(ctx context.Context, f Finish) error
	// FailInterrupted fails every pending or running deployment.
	FailInterrupted(ctx context.Context) (int64, error)
	List(ctx context.Context, appID uint64, page, size int) ([]models.DockerComposeDeployment, int64, error)
	Get(ctx context.Context, appID, id uint64) (*models.DockerComposeDeployment, error)
	// DeleteApp soft-deletes an application without an active deployment.
	// With neverDeployed it also refuses (busy) when the locked row shows
	// that an up has delivered files, so the caller can tear down instead.
	DeleteApp(ctx context.Context, appID uint64, ev audit.Event, neverDeployed bool) error
}

// Source is the repository, branch and directory a deployment fetched.
type Source = composeapp.Source

// Deployed is the app effect of a successful up. It applies only while the
// application still targets HostID and Project.
type Deployed struct {
	SHA         string
	EnvRevision int
	HostID      uint64
	Project     string
	Source      Source
}

// Delivered records that an up completed Replace: the manifest files now
// exist in the managed directory of HostID/Project.
type Delivered struct {
	ID, AppID uint64
	HostID    uint64
	Project   string
	// Root is the compose root the files were delivered under; the delivery
	// is recorded only while the host still has that root.
	Root              string
	Services, Volumes datatypes.JSON
	Manifest          datatypes.JSON
}

// Finish is the final state of one deployment. Nil JSON fields and empty
// strings leave the stored value unchanged.
type Finish struct {
	ID, AppID    uint64
	Status       string
	Output       string
	Error        string
	CommitSHA    string
	Services     datatypes.JSON
	Volumes      datatypes.JSON
	Manifest     datatypes.JSON
	Deployed     *Deployed
	RuntimeState string
	LastStatus   string
	// Delete soft-deletes the application and records this event.
	Delete *audit.Event
}

// Repo is the GORM Store.
type Repo struct {
	db    *gorm.DB
	apps  *composeapp.Repo
	audit *audit.Recorder
}

func NewRepo(db *gorm.DB, apps *composeapp.Repo, rec *audit.Recorder) *Repo {
	return &Repo{db: db, apps: apps, audit: rec}
}

func (r *Repo) App(ctx context.Context, id uint64) (*models.DockerComposeApp, error) {
	m, err := r.apps.GetLive(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, appNotFound()
	}
	return m, err
}

func (r *Repo) LastSuccessfulUp(ctx context.Context, appID uint64) (*models.DockerComposeDeployment, error) {
	return r.apps.LastSuccessfulUp(ctx, appID)
}

func (r *Repo) LastDelivered(ctx context.Context, appID uint64) (*models.DockerComposeDeployment, error) {
	var d models.DockerComposeDeployment
	err := r.db.WithContext(ctx).
		Where("app_id = ? AND action = ? AND manifest <> '[]'::jsonb", appID, ActionUp).
		Order("id DESC").First(&d).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (r *Repo) MarkDelivered(ctx context.Context, dl Delivered) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ok, err := r.apps.MarkDelivered(ctx, tx, dl.AppID, dl.HostID, dl.Project, dl.Root)
		if err != nil {
			return err
		}
		if !ok {
			return targetChanged()
		}
		return tx.Model(&models.DockerComposeDeployment{}).
			Where("id = ? AND status = ?", dl.ID, StatusRunning).
			Updates(map[string]any{"services": dl.Services, "volumes": dl.Volumes, "manifest": dl.Manifest}).Error
	})
}

// Insert holds a shared lock on the live application row so a concurrent
// delete (FOR UPDATE) cannot interleave, then relies on the partial unique
// index for the one-active-deployment rule.
func (r *Repo) Insert(ctx context.Context, d *models.DockerComposeDeployment, ev audit.Event) error {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var app models.DockerComposeApp
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").First(&app, d.AppID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return appNotFound()
			}
			return err
		}
		if err := tx.Create(d).Error; err != nil {
			return err
		}
		withDeploymentID(&ev, d.ID)
		return r.record(ctx, tx, ev)
	})
	return mapBusy(err)
}

func (r *Repo) Claim(ctx context.Context, id uint64) (*models.DockerComposeDeployment, error) {
	res := r.db.WithContext(ctx).Model(&models.DockerComposeDeployment{}).
		Where("id = ? AND status = ?", id, StatusPending).
		Updates(map[string]any{"status": StatusRunning, "started_at": gorm.Expr("now()")})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	var d models.DockerComposeDeployment
	if err := r.db.WithContext(ctx).First(&d, id).Error; err != nil {
		return nil, err
	}
	return &d, nil
}

// Finish only finalizes a running row; a row finalized elsewhere (for
// example by FailInterrupted) is left untouched together with its app.
func (r *Repo) Finish(ctx context.Context, f Finish) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		fields := map[string]any{
			"status": f.Status, "output": f.Output, "error": f.Error, "finished_at": gorm.Expr("now()"),
		}
		if f.CommitSHA != "" {
			fields["commit_sha"] = f.CommitSHA
		}
		if f.Services != nil {
			fields["services"] = f.Services
		}
		if f.Volumes != nil {
			fields["volumes"] = f.Volumes
		}
		if f.Manifest != nil {
			fields["manifest"] = f.Manifest
		}
		res := tx.Model(&models.DockerComposeDeployment{}).
			Where("id = ? AND status = ?", f.ID, StatusRunning).Updates(fields)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if f.Deployed != nil {
			ok, err := r.apps.MarkDeployedAt(ctx, tx, f.AppID, f.Deployed.HostID, f.Deployed.Project,
				f.Deployed.SHA, f.Deployed.EnvRevision, f.Deployed.Source)
			if err != nil {
				return err
			}
			if !ok {
				return targetChanged()
			}
		} else if err := r.apps.MarkRuntime(ctx, tx, f.AppID, f.RuntimeState, f.LastStatus); err != nil {
			return err
		}
		if f.Delete == nil {
			return nil
		}
		if err := r.apps.SoftDeleteTx(ctx, tx, f.AppID); err != nil {
			return err
		}
		return r.record(ctx, tx, *f.Delete)
	})
}

// FailInterrupted runs at startup, before any worker: a single Optimus
// instance means every active row belongs to a process that no longer exists.
func (r *Repo) FailInterrupted(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var appIDs []uint64
		if err := tx.Raw(`UPDATE docker_compose_deployments
			SET status = ?, error = ?, finished_at = now()
			WHERE status IN (?, ?)
			RETURNING app_id`, StatusFailed, errInterrupted, StatusPending, StatusRunning).
			Scan(&appIDs).Error; err != nil {
			return err
		}
		n = int64(len(appIDs))
		if n == 0 {
			return nil
		}
		return tx.Model(&models.DockerComposeApp{}).Where("id IN ?", appIDs).
			Update("last_deploy_status", StatusFailed).Error
	})
	return n, err
}

func (r *Repo) List(ctx context.Context, appID uint64, page, size int) ([]models.DockerComposeDeployment, int64, error) {
	tx := r.db.WithContext(ctx).Model(&models.DockerComposeDeployment{}).Where("app_id = ?", appID)
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []models.DockerComposeDeployment
	err := tx.Omit("output").Order("id DESC").Limit(size).Offset((page - 1) * size).Find(&rows).Error
	return rows, total, err
}

func (r *Repo) Get(ctx context.Context, appID, id uint64) (*models.DockerComposeDeployment, error) {
	var d models.DockerComposeDeployment
	err := r.db.WithContext(ctx).Where("app_id = ? AND id = ?", appID, id).First(&d).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, deploymentNotFound()
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// DeleteApp locks the application row, refuses while a deployment is active
// (or, with neverDeployed, once files were delivered) and soft-deletes it
// with its audit event.
func (r *Repo) DeleteApp(ctx context.Context, appID uint64, ev audit.Event, neverDeployed bool) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := r.apps.GetForUpdate(ctx, tx, appID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return appNotFound()
			}
			return err
		}
		if neverDeployed && locked.EverDeployed {
			return busy()
		}
		var active int64
		if err := tx.Model(&models.DockerComposeDeployment{}).
			Where("app_id = ? AND status IN ?", appID, []string{StatusPending, StatusRunning}).
			Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return busy()
		}
		if err := r.apps.SoftDeleteTx(ctx, tx, appID); err != nil {
			return err
		}
		return r.record(ctx, tx, ev)
	})
}

func (r *Repo) record(ctx context.Context, tx *gorm.DB, ev audit.Event) error {
	if r.audit == nil {
		return nil
	}
	return r.audit.WithTx(tx).Record(ctx, ev)
}

// withDeploymentID adds the new deployment ID to an audit payload.
func withDeploymentID(ev *audit.Event, id uint64) {
	if p, ok := ev.Payload.(map[string]any); ok {
		p["deployment_id"] = id
	}
}

func mapBusy(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == activeIndex {
		return apperr.Wrap(err, apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy",
			"another deployment is pending or running for this application")
	}
	return err
}

func busy() error {
	return apperr.New(apperr.CodeDockerDeploymentBusy, "docker.compose.deployment_busy",
		"another deployment is pending or running for this application")
}

func appNotFound() error {
	return apperr.New(apperr.CodeNotFound, "docker.compose_app.not_found", "compose application not found")
}

func targetChanged() error {
	return apperr.New(apperr.CodeConflict, "docker.compose.target_changed",
		"the application's host, project or the host's compose directory changed during the deployment")
}

func isTargetChanged(err error) bool {
	be, ok := apperr.AsBiz(err)
	return ok && be.MessageKey == "docker.compose.target_changed"
}

func deploymentNotFound() error {
	return apperr.New(apperr.CodeNotFound, "docker.compose.deployment_not_found", "deployment not found")
}

func appTarget(id uint64) string { return strconv.FormatUint(id, 10) }
