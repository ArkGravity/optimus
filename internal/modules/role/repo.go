package role

import (
	"context"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ArkGravity/optimus/internal/models"
)

type Repo struct {
	db *gorm.DB
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }
func (r *Repo) DB() *gorm.DB    { return r.db }

func (r *Repo) Create(ctx context.Context, m *models.Role) error {
	return r.db.WithContext(ctx).Create(m).Error
}

func (r *Repo) Get(ctx context.Context, id uint64) (*models.Role, error) {
	var m models.Role
	if err := r.db.WithContext(ctx).First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

func (r *Repo) FindByCode(ctx context.Context, code string) (*models.Role, error) {
	var m models.Role
	if err := r.db.WithContext(ctx).Where("code = ?", code).First(&m).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// List returns all non-deleted roles with builtins first in their governance
// order, followed by custom roles ordered by code.
func (r *Repo) List(ctx context.Context) ([]models.Role, error) {
	var rows []models.Role
	if err := r.db.WithContext(ctx).
		Order("CASE code WHEN 'admin' THEN 0 WHEN 'editor' THEN 1 WHEN 'viewer' THEN 2 ELSE 3 END").
		Order("code ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *Repo) Update(ctx context.Context, id uint64, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&models.Role{}).Where("id = ?", id).Updates(fields).Error
}

// SoftDelete soft-deletes the role and removes its bindings in one
// transaction (see SoftDeleteTx). Returns the user IDs that were affected so
// the caller can invalidate their permission caches.
func (r *Repo) SoftDelete(ctx context.Context, id uint64) ([]uint64, error) {
	var affected []uint64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		affected, _, err = SoftDeleteTx(tx, id)
		return err
	})
	return affected, err
}

// SoftDeleteTx locks the live role row, hard-deletes its user_roles and
// role_permissions bindings and the asset access policies naming the role,
// and soft-deletes the role. The row lock is taken first so a concurrent
// policy write that locks the role FOR SHARE serialises with the delete. It
// is NO KEY UPDATE so it does not conflict with foreign-key KEY SHARE locks. Returns the
// affected user IDs and the removed policy IDs; gorm.ErrRecordNotFound when
// the role is missing or already deleted.
func SoftDeleteTx(tx *gorm.DB, id uint64) (affected, policyIDs []uint64, err error) {
	var m models.Role
	if err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Select("id").First(&m, id).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Model(&models.UserRole{}).Where("role_id = ?", id).Pluck("user_id", &affected).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("role_id = ?", id).Delete(&models.UserRole{}).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("role_id = ?", id).Delete(&models.RolePermission{}).Error; err != nil {
		return nil, nil, err
	}
	policyIDs = []uint64{}
	if err := tx.Raw(`DELETE FROM asset_access_policies WHERE role_id = ? RETURNING id`, id).
		Scan(&policyIDs).Error; err != nil {
		return nil, nil, err
	}
	slices.Sort(policyIDs)
	if err := tx.Delete(&models.Role{}, id).Error; err != nil {
		return nil, nil, err
	}
	return affected, policyIDs, nil
}

func (r *Repo) ListPermissionCodes(ctx context.Context, roleID uint64) ([]string, error) {
	var codes []string
	err := r.db.WithContext(ctx).
		Table("permissions p").
		Joins("JOIN role_permissions rp ON rp.permission_id = p.id").
		Where("rp.role_id = ?", roleID).
		Order("p.code ASC").
		Pluck("p.code", &codes).Error
	return codes, err
}

// SetPermissionsByCode replaces the role's permission bindings, looking up IDs by code.
// Unknown codes are ignored (caller can check by comparing input vs ListPermissionCodes).
func (r *Repo) SetPermissionsByCode(ctx context.Context, roleID uint64, codes []string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("role_id = ?", roleID).Delete(&models.RolePermission{}).Error; err != nil {
			return err
		}
		if len(codes) == 0 {
			return nil
		}
		var ids []uint64
		if err := tx.Model(&models.Permission{}).Where("code IN ?", codes).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		rows := make([]models.RolePermission, 0, len(ids))
		for _, pid := range ids {
			rows = append(rows, models.RolePermission{RoleID: roleID, PermissionID: pid})
		}
		return tx.Create(&rows).Error
	})
}

// UserIDsForRole returns user IDs currently bound to this role.
func (r *Repo) UserIDsForRole(ctx context.Context, roleID uint64) ([]uint64, error) {
	var ids []uint64
	err := r.db.WithContext(ctx).Model(&models.UserRole{}).
		Where("role_id = ?", roleID).
		Pluck("user_id", &ids).Error
	return ids, err
}
