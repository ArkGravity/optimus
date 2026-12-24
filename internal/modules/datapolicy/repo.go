package datapolicy

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
)

// maxSubjectOptions caps the subject picker result.
const maxSubjectOptions = 50

type Repo struct {
	db *gorm.DB
}

func NewRepo(db *gorm.DB) *Repo { return &Repo{db: db} }
func (r *Repo) DB() *gorm.DB    { return r.db }

// ViewRow is one policy with its subject and account names. Array columns
// need the text[] type tag for Raw().Scan to decode them.
type ViewRow struct {
	ID             uint64
	Name           string
	Description    string
	UserID         *uint64
	GroupID        *uint64
	RoleID         *uint64
	Kind           string
	AccountMode    string
	CloudAccountID *uint64
	Families       models.StringArray `gorm:"type:text[]"`
	Regions        models.StringArray `gorm:"type:text[]"`
	NamePattern    *string
	TagExact       string
	TagPresent     models.StringArray `gorm:"type:text[]"`
	Action         *string
	CreatedBy      *uint64
	CreatedAt      time.Time
	UpdatedAt      time.Time
	SubjectName    string
	AccountName    string
	// Effective only: the target account's liveness and enabled regions,
	// read in the same statement (snapshot) as the policy.
	Source         string
	AccountLive    bool
	AccountRegions models.StringArray `gorm:"type:text[]"`
}

// viewSelect projects a policy with the names of its subject and account.
// Names come from rows that may be soft-deleted only transiently: policies of
// deleted subjects and accounts are removed in the deleting transaction.
const viewSelect = `
SELECT p.id, p.name, p.description, p.user_id, p.group_id, p.role_id, p.kind,
       p.account_mode, p.cloud_account_id, p.families, p.regions, p.name_pattern,
       p.tag_exact::text AS tag_exact, p.tag_present, p.action, p.created_by,
       p.created_at, p.updated_at,
       COALESCE(u.username, g.name, r.name, '') AS subject_name,
       COALESCE(a.name, '') AS account_name`

const viewFrom = `
FROM asset_access_policies p
LEFT JOIN users u ON u.id = p.user_id
LEFT JOIN user_groups g ON g.id = p.group_id
LEFT JOIN roles r ON r.id = p.role_id
LEFT JOIN cloud_accounts a ON a.id = p.cloud_account_id`

// subjectColumn maps a subject type to its policy column.
func subjectColumn(subjectType string) (string, bool) {
	switch subjectType {
	case SubjectUser:
		return "user_id", true
	case SubjectGroup:
		return "group_id", true
	case SubjectRole:
		return "role_id", true
	}
	return "", false
}

// List returns the policies matching q, ordered by ID. The caller validates q.
func (r *Repo) List(ctx context.Context, q ListQuery) ([]ViewRow, error) {
	var where []string
	var args []any
	if col, ok := subjectColumn(q.SubjectType); ok {
		if q.SubjectID != 0 {
			where = append(where, "p."+col+" = ?")
			args = append(args, q.SubjectID)
		} else {
			where = append(where, "p."+col+" IS NOT NULL")
		}
	}
	if q.AccountID != 0 {
		where = append(where, "p.cloud_account_id = ?")
		args = append(args, q.AccountID)
	}
	if q.Kind != "" {
		where = append(where, "p.kind = ?")
		args = append(args, q.Kind)
	}
	sql := viewSelect + viewFrom
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	rows := []ViewRow{}
	err := r.db.WithContext(ctx).Raw(sql+" ORDER BY p.id ASC", args...).Scan(&rows).Error
	return rows, err
}

// Get returns one policy, or gorm.ErrRecordNotFound.
func (r *Repo) Get(ctx context.Context, id uint64) (*ViewRow, error) {
	return getView(r.db.WithContext(ctx), id)
}

func getView(db *gorm.DB, id uint64) (*ViewRow, error) {
	var rows []ViewRow
	if err := db.Raw(viewSelect+viewFrom+" WHERE p.id = ?", id).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &rows[0], nil
}

// effectiveSQL mirrors scope.Resolver's selection: policies whose subject is
// the user, a live group the user belongs to, or a live role the user holds;
// nothing for a deleted or disabled user. The service then applies
// scope.PolicyGrants to drop what Resolve drops.
const effectiveSQL = viewSelect + `,
       CASE WHEN p.user_id IS NOT NULL THEN 'direct'
            WHEN p.group_id IS NOT NULL THEN 'group'
            ELSE 'role' END AS source,
       (a.id IS NOT NULL AND a.deleted_at IS NULL) AS account_live,
       COALESCE(a.enabled_regions, '{}') AS account_regions` + viewFrom + `
WHERE EXISTS (SELECT 1 FROM users me WHERE me.id = @uid AND me.deleted_at IS NULL AND me.status = 'enabled')
  AND (
    p.user_id = @uid
    OR p.group_id IN (
      SELECT m.group_id FROM user_group_members m
      JOIN user_groups lg ON lg.id = m.group_id AND lg.deleted_at IS NULL
      WHERE m.user_id = @uid)
    OR p.role_id IN (
      SELECT ur.role_id FROM user_roles ur
      JOIN roles lr ON lr.id = ur.role_id AND lr.deleted_at IS NULL
      WHERE ur.user_id = @uid)
  )
ORDER BY p.id ASC`

// Effective returns the policies that apply to the user, each with its source.
func (r *Repo) Effective(ctx context.Context, userID uint64) ([]ViewRow, error) {
	rows := []ViewRow{}
	err := r.db.WithContext(ctx).Raw(effectiveSQL, map[string]any{"uid": userID}).Scan(&rows).Error
	return rows, err
}

// UserLive reports whether a live (not soft-deleted) user exists.
func (r *Repo) UserLive(ctx context.Context, id uint64) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&models.User{}).Where("id = ?", id).Count(&n).Error
	return n > 0, err
}

// AccountOptions returns every live cloud account, unscoped.
func (r *Repo) AccountOptions(ctx context.Context) ([]models.CloudAccount, error) {
	rows := []models.CloudAccount{}
	err := r.db.WithContext(ctx).Select("id", "name", "provider", "enabled_regions").
		Order("name ASC, id ASC").Find(&rows).Error
	return rows, err
}

// escapeLike escapes ILIKE metacharacters so q matches literally.
func escapeLike(q string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
}

// SubjectOptions returns live subjects of one type whose name (or username,
// display name, code) contains q, case-insensitively.
func (r *Repo) SubjectOptions(ctx context.Context, subjectType, q string) ([]SubjectOption, error) {
	var model any
	var nameCol string
	var match []string
	switch subjectType {
	case SubjectUser:
		model, nameCol, match = &models.User{}, "username", []string{"username", "display_name"}
	case SubjectGroup:
		model, nameCol, match = &models.UserGroup{}, "name", []string{"name", "code"}
	case SubjectRole:
		model, nameCol, match = &models.Role{}, "name", []string{"name", "code"}
	default:
		return nil, invalid("subject_type_invalid", "subject type must be user, group or role")
	}
	db := r.db.WithContext(ctx).Model(model).Select("id, " + nameCol + " AS name")
	if q != "" {
		like := "%" + escapeLike(q) + "%"
		conds := make([]string, len(match))
		args := make([]any, len(match))
		for i, col := range match {
			conds[i] = col + ` ILIKE ? ESCAPE '\'`
			args[i] = like
		}
		db = db.Where(strings.Join(conds, " OR "), args...)
	}
	out := []SubjectOption{}
	err := db.Order(nameCol + " ASC, id ASC").Limit(maxSubjectOptions).Scan(&out).Error
	return out, err
}

// LockSubjectTx locks a live subject row FOR SHARE until the transaction
// ends and returns its name. Subject deletion takes FOR NO KEY UPDATE, which
// conflicts with SHARE, so a policy cannot be written for a subject that is
// being deleted. A missing or soft-deleted subject is gorm.ErrRecordNotFound.
func LockSubjectTx(tx *gorm.DB, subjectType string, id uint64) (string, error) {
	var table, nameCol string
	switch subjectType {
	case SubjectUser:
		table, nameCol = "users", "username"
	case SubjectGroup:
		table, nameCol = "user_groups", "name"
	case SubjectRole:
		table, nameCol = "roles", "name"
	default:
		return "", gorm.ErrRecordNotFound
	}
	var names []string
	err := tx.Raw("SELECT "+nameCol+" FROM "+table+" WHERE id = ? AND deleted_at IS NULL FOR SHARE", id).
		Scan(&names).Error
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", gorm.ErrRecordNotFound
	}
	return names[0], nil
}

// LockAccountRowTx locks a cloud account row FOR UPDATE whether or not it is
// soft-deleted (used for the old target of a retargeted policy).
func LockAccountRowTx(tx *gorm.DB, id uint64) error {
	var ids []uint64
	return tx.Raw("SELECT id FROM cloud_accounts WHERE id = ? FOR UPDATE", id).Scan(&ids).Error
}

// PolicyTarget is the identity of a policy row used for locking and audit.
type PolicyTarget struct {
	ID             uint64
	Kind           string
	UserID         *uint64
	GroupID        *uint64
	RoleID         *uint64
	AccountMode    string
	CloudAccountID *uint64
	Action         *string
	Families       models.StringArray `gorm:"type:text[]"`
	UpdatedAt      time.Time
}

const targetColumns = "id, kind, user_id, group_id, role_id, account_mode, cloud_account_id, action, families, updated_at"

// ReadTargetTx reads a policy's identity without locking it.
func ReadTargetTx(tx *gorm.DB, id uint64) (*PolicyTarget, error) {
	return scanTarget(tx, "SELECT "+targetColumns+" FROM asset_access_policies WHERE id = ?", id)
}

// LockTargetTx locks a policy row FOR UPDATE and returns its identity.
func LockTargetTx(tx *gorm.DB, id uint64) (*PolicyTarget, error) {
	return scanTarget(tx, "SELECT "+targetColumns+" FROM asset_access_policies WHERE id = ? FOR UPDATE", id)
}

// DeleteTx deletes a policy and returns its identity.
func DeleteTx(tx *gorm.DB, id uint64) (*PolicyTarget, error) {
	return scanTarget(tx, "DELETE FROM asset_access_policies WHERE id = ? RETURNING "+targetColumns, id)
}

func scanTarget(tx *gorm.DB, sql string, id uint64) (*PolicyTarget, error) {
	var rows []PolicyTarget
	if err := tx.Raw(sql, id).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &rows[0], nil
}

// CreateTx inserts the policy.
func CreateTx(tx *gorm.DB, p *models.AssetAccessPolicy) error {
	return tx.Create(p).Error
}

// UpdateTx replaces every editable column of the policy.
func UpdateTx(tx *gorm.DB, id uint64, p *models.AssetAccessPolicy) error {
	return tx.Model(&models.AssetAccessPolicy{}).Where("id = ?", id).Updates(map[string]any{
		"name":             p.Name,
		"description":      p.Description,
		"user_id":          p.UserID,
		"group_id":         p.GroupID,
		"role_id":          p.RoleID,
		"kind":             p.Kind,
		"account_mode":     p.AccountMode,
		"cloud_account_id": p.CloudAccountID,
		"families":         p.Families,
		"regions":          p.Regions,
		"name_pattern":     p.NamePattern,
		"tag_exact":        p.TagExact,
		"tag_present":      p.TagPresent,
		"action":           p.Action,
		"updated_at":       time.Now().Truncate(time.Microsecond),
	}).Error
}
