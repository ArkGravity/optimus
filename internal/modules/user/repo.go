package user

import (
	"context"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ArkGravity/optimus/internal/infra/pagination"
	"github.com/ArkGravity/optimus/internal/models"
)

type Repo struct {
	db *gorm.DB
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }

func (r *Repo) DB() *gorm.DB { return r.db }

func (r *Repo) Create(ctx context.Context, u *models.User) error {
	return r.db.WithContext(ctx).Create(u).Error
}

func (r *Repo) Get(ctx context.Context, id uint64) (*models.User, error) {
	var u models.User
	if err := r.db.WithContext(ctx).First(&u, id).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repo) FindByUsername(ctx context.Context, username string) (*models.User, error) {
	var u models.User
	if err := r.db.WithContext(ctx).Where("username = ?", username).First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repo) FindByEmail(ctx context.Context, email string) (*models.User, error) {
	var u models.User
	if err := r.db.WithContext(ctx).Where("email = ?", email).First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repo) List(ctx context.Context, q ListQuery, p pagination.Params) ([]models.User, int64, error) {
	tx := r.db.WithContext(ctx).Model(&models.User{})
	if q.Search != "" {
		s := "%" + q.Search + "%"
		tx = tx.Where("username ILIKE ? OR email ILIKE ?", s, s)
	}
	if q.Status != "" {
		tx = tx.Where("status = ?", q.Status)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []models.User
	if err := tx.Order("id DESC").Offset(p.Offset()).Limit(p.Limit()).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (r *Repo) Update(ctx context.Context, id uint64, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&models.User{}).Where("id = ?", id).Updates(fields).Error
}

// SoftDelete soft-deletes the user and removes its associations in one
// transaction (see SoftDeleteTx).
func (r *Repo) SoftDelete(ctx context.Context, id uint64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := SoftDeleteTx(tx, id)
		return err
	})
}

// DeletedRefs lists the rows SoftDeleteTx removed that reference the user.
type DeletedRefs struct {
	PolicyIDs []uint64
	GroupIDs  []uint64
}

// SoftDeleteTx locks the live user row, hard-deletes its associations
// (user_roles, refresh_tokens, user group memberships and asset access
// policies naming the user) and soft-deletes the user. Cascading FKs do not
// fire on soft delete. The row lock is taken first so a concurrent policy or
// membership write that locks the user FOR SHARE serialises with the delete.
// The lock is NO KEY UPDATE, not UPDATE: the audit insert in the same kind of
// transaction takes a FOR KEY SHARE lock on the actor's users row through its
// foreign key, and FOR UPDATE would conflict with it and let two concurrent
// deletes deadlock. Returns gorm.ErrRecordNotFound when the user is missing
// or already deleted.
func SoftDeleteTx(tx *gorm.DB, id uint64) (DeletedRefs, error) {
	var refs DeletedRefs
	var u models.User
	if err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Select("id").First(&u, id).Error; err != nil {
		return refs, err
	}
	if err := tx.Where("user_id = ?", id).Delete(&models.UserRole{}).Error; err != nil {
		return refs, err
	}
	if err := tx.Where("user_id = ?", id).Delete(&models.RefreshToken{}).Error; err != nil {
		return refs, err
	}
	refs.GroupIDs = []uint64{}
	if err := tx.Raw(`DELETE FROM user_group_members WHERE user_id = ? RETURNING group_id`, id).
		Scan(&refs.GroupIDs).Error; err != nil {
		return refs, err
	}
	refs.PolicyIDs = []uint64{}
	if err := tx.Raw(`DELETE FROM asset_access_policies WHERE user_id = ? RETURNING id`, id).
		Scan(&refs.PolicyIDs).Error; err != nil {
		return refs, err
	}
	slices.Sort(refs.GroupIDs)
	slices.Sort(refs.PolicyIDs)
	return refs, tx.Delete(&models.User{}, id).Error
}

// SetRoles replaces the user's role bindings atomically.
func (r *Repo) SetRoles(ctx context.Context, userID uint64, roleIDs []uint64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&models.UserRole{}).Error; err != nil {
			return err
		}
		if len(roleIDs) == 0 {
			return nil
		}
		rows := make([]models.UserRole, 0, len(roleIDs))
		for _, rid := range roleIDs {
			rows = append(rows, models.UserRole{UserID: userID, RoleID: rid})
		}
		return tx.Create(&rows).Error
	})
}

func (r *Repo) ListRoleIDs(ctx context.Context, userID uint64) ([]uint64, error) {
	var ids []uint64
	err := r.db.WithContext(ctx).Model(&models.UserRole{}).
		Where("user_id = ?", userID).
		Order("role_id ASC").
		Pluck("role_id", &ids).Error
	return ids, err
}

func (r *Repo) ListRolesForUser(ctx context.Context, userID uint64) ([]models.Role, error) {
	var roles []models.Role
	err := r.db.WithContext(ctx).
		Joins("JOIN user_roles ur ON ur.role_id = roles.id").
		Where("ur.user_id = ? AND roles.deleted_at IS NULL", userID).
		Order("roles.id ASC").
		Find(&roles).Error
	return roles, err
}
