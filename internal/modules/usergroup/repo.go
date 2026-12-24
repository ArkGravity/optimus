package usergroup

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/datapolicy/policyrows"
)

// errCodeTaken reports a unique violation on the live-code index.
var errCodeTaken = errors.New("usergroup: code taken")

type Repo struct {
	db *gorm.DB
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }
func (r *Repo) DB() *gorm.DB    { return r.db }

// SummaryRow is a live group with its live member count.
type SummaryRow struct {
	models.UserGroup
	MemberCount int64
}

// List returns live groups ordered by code, each with its live member count.
func (r *Repo) List(ctx context.Context) ([]SummaryRow, error) {
	var rows []SummaryRow
	err := r.db.WithContext(ctx).Model(&models.UserGroup{}).
		Select(`user_groups.*, (
			SELECT count(*) FROM user_group_members m
			JOIN users u ON u.id = m.user_id AND u.deleted_at IS NULL
			WHERE m.group_id = user_groups.id) AS member_count`).
		Order("user_groups.code ASC, user_groups.id ASC").
		Scan(&rows).Error
	return rows, err
}

// Get returns a live group.
func (r *Repo) Get(ctx context.Context, id uint64) (*models.UserGroup, error) {
	return GetTx(r.db.WithContext(ctx), id)
}

// GetTx returns a live group read through db (a transaction or the pool).
func GetTx(db *gorm.DB, id uint64) (*models.UserGroup, error) {
	var m models.UserGroup
	if err := db.First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// Members returns the group's live members ordered by username.
func (r *Repo) Members(ctx context.Context, groupID uint64) ([]Member, error) {
	return MembersTx(r.db.WithContext(ctx), groupID)
}

// MembersTx returns the group's live members read through db.
func MembersTx(db *gorm.DB, groupID uint64) ([]Member, error) {
	out := []Member{}
	err := db.Table("user_group_members m").
		Select("u.id, u.username, u.display_name").
		Joins("JOIN users u ON u.id = m.user_id AND u.deleted_at IS NULL").
		Where("m.group_id = ?", groupID).
		Order("u.username ASC, u.id ASC").
		Scan(&out).Error
	return out, err
}

// CodeInUse reports whether a live group already uses code.
func (r *Repo) CodeInUse(ctx context.Context, code string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&models.UserGroup{}).Where("code = ?", code).Count(&n).Error
	return n > 0, err
}

// CreateTx inserts the group, mapping a live-code unique violation to
// errCodeTaken.
func CreateTx(tx *gorm.DB, m *models.UserGroup) error {
	if err := tx.Create(m).Error; err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "user_groups_code_uniq" {
			return errCodeTaken
		}
		return err
	}
	return nil
}

// LockTx locks a live group row (FOR NO KEY UPDATE) for the rest of the
// transaction, so member changes and deletion serialise on it. NO KEY UPDATE
// does not conflict with foreign-key KEY SHARE locks; a policy writer must
// lock the group FOR SHARE, which does conflict with it.
func LockTx(tx *gorm.DB, id uint64) (*models.UserGroup, error) {
	var m models.UserGroup
	if err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).First(&m, id).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// LiveUserIDsTx returns which of ids belong to live users, locking those rows
// against a concurrent delete (FOR SHARE) until the transaction ends.
func LiveUserIDsTx(tx *gorm.DB, ids []uint64) ([]uint64, error) {
	found := []uint64{}
	if len(ids) == 0 {
		return found, nil
	}
	err := tx.Model(&models.User{}).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("id IN ?", ids).Order("id ASC").Pluck("id", &found).Error
	return found, err
}

// ReplaceMembersTx replaces the group's member set with userIDs and returns
// the user IDs whose membership rows it deleted (DELETE ... RETURNING, so a
// row removed concurrently by a user delete is not reported again).
func ReplaceMembersTx(tx *gorm.DB, groupID uint64, userIDs []uint64) ([]uint64, error) {
	deleted := []uint64{}
	if err := tx.Raw(`DELETE FROM user_group_members WHERE group_id = ? RETURNING user_id`, groupID).
		Scan(&deleted).Error; err != nil {
		return nil, err
	}
	slices.Sort(deleted)
	if len(userIDs) == 0 {
		return deleted, nil
	}
	rows := make([]models.UserGroupMember, 0, len(userIDs))
	for _, uid := range userIDs {
		rows = append(rows, models.UserGroupMember{GroupID: groupID, UserID: uid})
	}
	return deleted, tx.Create(&rows).Error
}

// SoftDeleteTx deletes the group's memberships and data policies and
// soft-deletes the group. The caller must hold the group lock (LockTx).
// It returns the removed policy IDs and the number of removed memberships.
func SoftDeleteTx(tx *gorm.DB, id uint64) ([]uint64, int64, error) {
	res := tx.Where("group_id = ?", id).Delete(&models.UserGroupMember{})
	if res.Error != nil {
		return nil, 0, res.Error
	}
	policyIDs, err := policyrows.DeleteTx(tx, policyrows.ByGroup, id)
	if err != nil {
		return nil, 0, err
	}
	if err := tx.Delete(&models.UserGroup{}, id).Error; err != nil {
		return nil, 0, err
	}
	return policyIDs, res.RowsAffected, nil
}
