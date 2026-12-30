package history

import (
	"context"
	"slices"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Repo reads change records under the Phase 2 read rule. Every read takes
// the caller's grants and works on the transaction and as_of passed in.
type Repo struct{ db *gorm.DB }

func NewRepo(gdb *gorm.DB) *Repo { return &Repo{db: gdb} }

// ReadTx runs fn in one read-only REPEATABLE READ transaction: the first
// statement captures as_of = clock_timestamp(), then SET LOCAL jit = off.
func (r *Repo) ReadTx(ctx context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error {
	_, err := db.SnapshotTx(ctx, r.db, true, fn)
	return err
}

// ChangeRow is one readable change row: the assets_changes columns the API
// uses plus Name, AssetDeleted, CloudAccountName and Zone from the current
// asset projection row the read rule evaluated.
type ChangeRow struct {
	ID                 uint64
	CloudAccountID     uint64
	Provider           string
	Family             string
	AssetRowID         uint64
	NativeID           string
	Region             string
	Kind               string
	Evidence           string
	ChangedFields      models.StringArray `gorm:"type:text[]"`
	Before             datatypes.JSON
	After              datatypes.JSON
	ProjectionVersion  int16
	PreviousObservedAt *time.Time
	ObservedAt         time.Time
	AssetDeletedAt     *time.Time
	Source             string
	RunID              *uint64
	RoundID            *uint64
	Trigger            *string

	Name             string
	AssetDeleted     bool
	CloudAccountName string
	Zone             string
}

// ChangePage is one page in display order (observed_at DESC, id DESC).
// HasOlder and HasNewer report a readable row beyond the page inside the
// window. Seek is the request cursor (nil on the first page); an empty page
// hands it out as the cursor of a set flag.
type ChangePage struct {
	Rows               []ChangeRow
	HasOlder, HasNewer bool
	Seek               *Cursor
}

// changeColumns are the ChangeRow columns of one branch: c is the change
// row, r the scoped family relation row.
const changeColumns = `c.id, c.cloud_account_id, c.provider, c.family, c.asset_row_id, c.native_id, c.region, c.kind, c.evidence,
 c.changed_fields, c.before, c.after, c.projection_version, c.previous_observed_at, c.observed_at, c.asset_deleted_at,
 c.source, c.run_id, c.round_id, c.trigger, r.name, (r.deleted_at IS NOT NULL) AS asset_deleted, r.cloud_account_name, r.zone`

// familyBranch is the scoped relation of one public family.
type familyBranch struct {
	family string
	sql    string
	args   []any
}

// changeRelation is the filtered relation the page and its probe share:
// candidate accounts, the surviving family branches and the client filters
// on the change rows.
type changeRelation struct {
	accounts    string
	accountArgs []any
	branches    []familyBranch
	filters     string
	filterArgs  []any
	accountID   uint64
}

// newChangeRelation builds the relation of f under g. ok is false when no
// branch survives the scope and the family and provider filters, or no
// account is readable: the page is then empty without any statement.
func newChangeRelation(g scope.Grants, f ListFilter) (changeRelation, bool) {
	var rel changeRelation
	for _, family := range query.PublicFamilies {
		if f.Family != "" && f.Family != family {
			continue
		}
		sql, args, ok := query.ScopedFamilyRelation(g, family, f.Provider)
		if !ok {
			continue
		}
		rel.branches = append(rel.branches, familyBranch{family: family, sql: sql, args: args})
	}
	if len(rel.branches) == 0 {
		return changeRelation{}, false
	}
	rel.accounts, rel.accountArgs = g.ReadAccountPredicate("a.id")
	if rel.accounts == "FALSE" {
		return changeRelation{}, false
	}
	clauses := []string{"c.observed_at >= ?", "c.observed_at <= ?"}
	args := []any{f.Since, f.Until}
	add := func(clause string, arg any) { clauses, args = append(clauses, clause), append(args, arg) }
	if f.Provider != "" {
		add("c.provider = ?", f.Provider)
	}
	if len(f.Kinds) > 0 {
		add("c.kind = ANY(?::text[])", models.StringArray(f.Kinds))
	}
	if f.Source != "" {
		add("c.source = ?", f.Source)
	}
	if f.Region != nil {
		add("c.region = ?", *f.Region)
	}
	if f.Field != "" {
		add("c.kind = 'updated' AND c.changed_fields @> ?::text[]", models.StringArray{f.Field})
	}
	rel.filters, rel.filterArgs = strings.Join(clauses, " AND "), args
	rel.accountID = f.AccountID
	return rel, true
}

// statement selects up to limit rows of the relation seeking from cursor
// (nil: from the newest row) older (descending) or newer (ascending). Per
// account a LATERAL keyset over idx_assets_changes_account joins each
// branch, every branch limited after its scope and filters; the branches
// are merged and cut per account, then merged across accounts and cut
// again.
func (rel changeRelation) statement(cursor *Cursor, older bool, limit int) (string, []any) {
	order, seek := "DESC", "<"
	if !older {
		order, seek = "ASC", ">"
	}
	keyOrder := func(alias string) string {
		return alias + ".observed_at " + order + ", " + alias + ".id " + order
	}
	var b strings.Builder
	var args []any
	b.WriteString("SELECT x.* FROM cloud_accounts a CROSS JOIN LATERAL (SELECT * FROM (")
	for i, br := range rel.branches {
		if i > 0 {
			b.WriteString(" UNION ALL ")
		}
		// The family is a static literal from query.PublicFamilies.
		b.WriteString("(SELECT " + changeColumns + " FROM assets_changes c JOIN (" + br.sql + ") r" +
			" ON r.cloud_account_id = c.cloud_account_id AND r.provider = c.provider AND r.id = c.asset_row_id" +
			" WHERE c.cloud_account_id = a.id AND c.family = '" + br.family + "' AND " + rel.filters)
		args = append(args, br.args...)
		args = append(args, rel.filterArgs...)
		if cursor != nil {
			b.WriteString(" AND (c.observed_at, c.id) " + seek + " (?, ?)")
			args = append(args, cursor.ObservedAt, cursor.ID)
		}
		b.WriteString(" ORDER BY " + keyOrder("c") + " LIMIT ?)")
		args = append(args, limit)
	}
	b.WriteString(") u ORDER BY " + keyOrder("u") + " LIMIT ?) x WHERE a.deleted_at IS NULL")
	args = append(args, limit)
	if rel.accounts != "TRUE" {
		b.WriteString(" AND " + rel.accounts)
		args = append(args, rel.accountArgs...)
	}
	if rel.accountID != 0 {
		b.WriteString(" AND a.id = ?")
		args = append(args, rel.accountID)
	}
	b.WriteString(" ORDER BY " + keyOrder("x") + " LIMIT ?")
	args = append(args, limit)
	return b.String(), args
}

// ListChangesTx reads one page of the change list on tx. The window is
// normalized at asOf. A cursor outside the window, or a scope that leaves
// no branch or no readable account, gives an empty page without any
// statement. The first page (no cursor) seeks older from the newest row and
// has no newer row; a cursor page also runs one LIMIT 1 probe on the same
// relation in the direction it did not seek, from the page's displayed
// boundary (from the cursor when the page is empty).
func (r *Repo) ListChangesTx(ctx context.Context, tx *gorm.DB, g scope.Grants, asOf time.Time, f ListFilter) (ChangePage, error) {
	if err := NormalizeWindow(&f, asOf); err != nil {
		return ChangePage{}, err
	}
	if f.Size < 1 || f.Size > maxSize {
		return ChangePage{}, validation("invalid size")
	}
	page := ChangePage{Rows: []ChangeRow{}, Seek: f.Cursor}
	if f.CursorOutsideWindow() {
		return page, nil
	}
	rel, ok := newChangeRelation(g, f)
	if !ok {
		return page, nil
	}
	older := f.Cursor == nil || f.Direction != DirectionNewer
	sql, args := rel.statement(f.Cursor, older, f.Size+1)
	if err := tx.WithContext(ctx).Raw(sql, args...).Scan(&page.Rows).Error; err != nil {
		return ChangePage{}, err
	}
	if page.Rows == nil {
		page.Rows = []ChangeRow{}
	}
	more := len(page.Rows) > f.Size
	if more {
		page.Rows = page.Rows[:f.Size]
	}
	if !older {
		slices.Reverse(page.Rows)
	}
	beyond := false
	if f.Cursor != nil {
		// The probe seeks past the displayed boundary (the first row of an
		// older page, the last row of a newer page), so the request cursor
		// row itself, when it still exists, counts as a row beyond the
		// page. An empty page probes from the request cursor.
		from := f.Cursor
		if first, last := pageBounds(page.Rows); first != nil {
			from = first
			if !older {
				from = last
			}
		}
		probe, probeArgs := rel.statement(from, !older, 1)
		if err := tx.WithContext(ctx).Raw("SELECT EXISTS ("+probe+")", probeArgs...).Scan(&beyond).Error; err != nil {
			return ChangePage{}, err
		}
	}
	if older {
		page.HasOlder, page.HasNewer = more, beyond
	} else {
		page.HasOlder, page.HasNewer = beyond, more
	}
	return page, nil
}
