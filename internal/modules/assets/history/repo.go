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

// storedColumns are the ChangeRow columns stored on the change row c.
const storedColumns = `c.id, c.cloud_account_id, c.provider, c.family, c.asset_row_id, c.native_id, c.region, c.kind, c.evidence,
 c.changed_fields, c.before, c.after, c.projection_version, c.previous_observed_at, c.observed_at, c.asset_deleted_at,
 c.source, c.run_id, c.round_id, c.trigger`

// changeColumns are the ChangeRow columns of one branch: c is the change
// row, r the scoped family relation row.
const changeColumns = storedColumns + `, r.name, (r.deleted_at IS NOT NULL) AS asset_deleted, r.cloud_account_name, r.zone`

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
		// The family is a static literal from query.PublicFamilies. Each
		// change row probes its current asset row through a LATERAL LIMIT 1
		// (provider and id identify at most one row of the relation), so
		// the branch walks idx_assets_changes_account in keyset order and
		// stops after limit readable rows; a plain join lets the planner
		// read and sort every asset row of the account instead.
		b.WriteString("(SELECT " + changeColumns + " FROM assets_changes c CROSS JOIN LATERAL (SELECT s.name, s.deleted_at," +
			" s.cloud_account_name, s.zone FROM (" + br.sql + ") s WHERE s.cloud_account_id = c.cloud_account_id" +
			" AND s.provider = c.provider AND s.id = c.asset_row_id LIMIT 1) r" +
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

// kindCountStatement counts the whole relation per kind: the branches of
// statement without any keyset, per-branch or merge limit.
func (rel changeRelation) kindCountStatement() (string, []any) {
	var b strings.Builder
	var args []any
	b.WriteString("SELECT u.kind, count(*) AS n FROM cloud_accounts a CROSS JOIN LATERAL (")
	for i, br := range rel.branches {
		if i > 0 {
			b.WriteString(" UNION ALL ")
		}
		// The same per-row probe of the current asset row as statement.
		b.WriteString("SELECT c.kind FROM assets_changes c CROSS JOIN LATERAL (SELECT 1 FROM (" + br.sql + ") s" +
			" WHERE s.cloud_account_id = c.cloud_account_id AND s.provider = c.provider AND s.id = c.asset_row_id LIMIT 1) r" +
			" WHERE c.cloud_account_id = a.id AND c.family = '" + br.family + "' AND " + rel.filters)
		args = append(args, br.args...)
		args = append(args, rel.filterArgs...)
	}
	b.WriteString(") u WHERE a.deleted_at IS NULL")
	if rel.accounts != "TRUE" {
		b.WriteString(" AND " + rel.accounts)
		args = append(args, rel.accountArgs...)
	}
	if rel.accountID != 0 {
		b.WriteString(" AND a.id = ?")
		args = append(args, rel.accountID)
	}
	b.WriteString(" GROUP BY u.kind")
	return b.String(), args
}

// ListChangesTx reads one page of the change list on tx (see seekPage). The
// window is normalized at asOf. A cursor outside the window, or a scope that
// leaves no branch or no readable account, gives an empty page without any
// statement.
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
	return seekPage(ctx, tx, f.Cursor, f.Direction, f.Size, rel.statement)
}

// statementFunc builds the statement selecting up to limit rows of one
// relation seeking from cursor (nil: from the newest row), older
// (descending) or newer (ascending).
type statementFunc func(cursor *Cursor, older bool, limit int) (string, []any)

// seekPage reads one keyset page of the relation stmt builds; the change
// list and the timeline share it. The first page (no cursor) seeks older
// from the newest row and has no newer row; a cursor page also runs one
// LIMIT 1 probe on the same relation in the direction it did not seek,
// from the page's displayed boundary (from the cursor when the page is
// empty).
func seekPage(ctx context.Context, tx *gorm.DB, cursor *Cursor, direction Direction, size int, stmt statementFunc) (ChangePage, error) {
	page := ChangePage{Rows: []ChangeRow{}, Seek: cursor}
	older := cursor == nil || direction != DirectionNewer
	sql, args := stmt(cursor, older, size+1)
	if err := tx.WithContext(ctx).Raw(sql, args...).Scan(&page.Rows).Error; err != nil {
		return ChangePage{}, err
	}
	if page.Rows == nil {
		page.Rows = []ChangeRow{}
	}
	more := len(page.Rows) > size
	if more {
		page.Rows = page.Rows[:size]
	}
	if !older {
		slices.Reverse(page.Rows)
	}
	beyond := false
	if cursor != nil {
		// The probe seeks past the displayed boundary (the first row of an
		// older page, the last row of a newer page), so the request cursor
		// row itself, when it still exists, counts as a row beyond the
		// page. An empty page probes from the request cursor.
		from := cursor
		if first, last := pageBounds(page.Rows); first != nil {
			from = first
			if !older {
				from = last
			}
		}
		probe, probeArgs := stmt(from, !older, 1)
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

// FactsConfig is the change-record configuration HistoryFacts reports.
type FactsConfig struct {
	RecordingEnabled bool
	RetentionDays    int
}

// changeSchemaVersion is the Goose version that created assets_changes.
const changeSchemaVersion = 28

// FactsTx reads the HistoryFacts on tx at asOf. They are configuration and
// installation facts and take no asset grant: the only statement reads the
// Goose row of the change-record schema, whose timezone-free timestamp is
// reported as its date without conversion.
func (r *Repo) FactsTx(ctx context.Context, tx *gorm.DB, cfg FactsConfig, asOf time.Time) (HistoryFacts, error) {
	facts := HistoryFacts{RecordingEnabled: cfg.RecordingEnabled, RetentionDays: cfg.RetentionDays}
	var dates []string
	if err := tx.WithContext(ctx).Raw(`SELECT to_char(tstamp, 'YYYY-MM-DD') FROM goose_db_version
WHERE version_id = ? AND is_applied ORDER BY id DESC LIMIT 1`, changeSchemaVersion).Scan(&dates).Error; err != nil {
		return HistoryFacts{}, err
	}
	if len(dates) > 0 {
		facts.SchemaInstalledOn = &dates[0]
	}
	if cfg.RetentionDays > 0 {
		facts.RetentionHorizon = instantOf(asOf.Add(-time.Duration(cfg.RetentionDays) * 24 * time.Hour))
	}
	return facts, nil
}

func instantOf(t time.Time) *Instant {
	i := Instant(t)
	return &i
}

func instantPtr(t *time.Time) *Instant {
	if t == nil {
		return nil
	}
	return instantOf(*t)
}
