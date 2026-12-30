package history

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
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

// CallerCodes are the caller's function codes that gate sync-only facts,
// resolved once per request.
type CallerCodes struct{ SyncRead, ResourceRead bool }

// unitFactsReadable is the unit-facts test shared by change sync metadata
// and timeline coverage: both codes, and one single grant passing the test
// of the family's units on the account. In PR 1 every family has legacy
// units only, whose test is a whole-account read of the account; an unknown
// family fails closed.
func unitFactsReadable(g scope.Grants, codes CallerCodes, accountID uint64, family string) bool {
	if !codes.SyncRead || !codes.ResourceRead {
		return false
	}
	if _, ok := scope.FamilyOf(family); !ok {
		return false
	}
	return g.WholeAccountRead(accountID)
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

// TimelinePage is one page of an asset's timeline: the keyset page (with
// the change-list cursor rule), the asset it belongs to, its oldest
// retained entry and, for callers passing the unit-facts test, the coverage
// of its unit.
type TimelinePage struct {
	ChangePage
	Asset              TimelineAsset
	EarliestRetainedAt *time.Time
	Coverage           *UnitCoverage // nil unless unitFactsReadable
}

// timelineAsset is the current asset row a timeline is bound to. It never
// leaves this package's read methods.
type timelineAsset struct {
	family string
	query.Base
}

// resolveAsset resolves family/key exactly as the family detail with
// include_deleted=true, on tx (query's own transaction becomes a
// savepoint). Malformed and wrong-family keys keep query's typed 40002; a
// hidden or absent asset is gorm.ErrRecordNotFound.
func resolveAsset(ctx context.Context, tx *gorm.DB, g scope.Grants, family, key string) (timelineAsset, error) {
	repo := query.NewRepo(tx)
	var base query.Base
	var err error
	switch family {
	case "instance":
		var v *query.Instance
		if v, err = repo.FindInstance(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "vpc":
		var v *query.VPC
		if v, err = repo.FindVPC(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "subnet":
		var v *query.Subnet
		if v, err = repo.FindSubnet(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "firewall":
		var v *query.Firewall
		if v, err = repo.FindFirewall(ctx, g, key, true); err == nil {
			base = v.Base
		}
	case "database":
		var v *query.Database
		if v, err = repo.FindDatabase(ctx, g, key, true); err == nil {
			base = v.Base
		}
	default:
		return timelineAsset{}, validation("invalid asset family")
	}
	if err != nil {
		return timelineAsset{}, err
	}
	return timelineAsset{family: family, Base: base}, nil
}

// bound is the predicate every timeline statement carries: the resolved
// account, provider, family and row ID (idx_assets_changes_asset).
func (a timelineAsset) bound() (string, []any) {
	return "c.provider = ? AND c.family = ? AND c.asset_row_id = ? AND c.cloud_account_id = ?",
		[]any{a.Provider, a.family, a.ID, a.CloudAccountID}
}

// statement selects the asset's change rows for seekPage.
func (a timelineAsset) statement(cursor *Cursor, older bool, limit int) (string, []any) {
	order, seek := "DESC", "<"
	if !older {
		order, seek = "ASC", ">"
	}
	where, args := a.bound()
	sql := "SELECT " + storedColumns + " FROM assets_changes c WHERE " + where
	if cursor != nil {
		sql += " AND (c.observed_at, c.id) " + seek + " (?, ?)"
		args = append(args, cursor.ObservedAt, cursor.ID)
	}
	return sql + " ORDER BY c.observed_at " + order + ", c.id " + order + " LIMIT ?", append(args, limit)
}

// TimelineTx reads one timeline page of family/key on tx: it
// resolves the asset as the detail with include_deleted=true, then reads
// the page, its probe, the oldest entry and (when unitFactsReadable) the
// unit coverage, every statement bound to the resolved account, provider,
// family and row ID. Name, AssetDeleted, CloudAccountName and Zone of each
// row come from the current asset row. Malformed or wrong-family keys and
// an invalid size are a typed 40002; a hidden or absent asset is
// gorm.ErrRecordNotFound, and a denied caller runs no data statement. The
// as_of argument keeps the shared read-helper signature: a timeline has no
// window, so the snapshot alone bounds it.
func (r *Repo) TimelineTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, _ time.Time, family, key string, p TimelineParams) (TimelinePage, error) {
	if p.Size < 1 || p.Size > maxSize {
		return TimelinePage{}, validation("invalid size")
	}
	a, err := resolveAsset(ctx, tx, g, family, key)
	if err != nil {
		return TimelinePage{}, err
	}
	page, err := seekPage(ctx, tx, p.Cursor, p.Direction, p.Size, a.statement)
	if err != nil {
		return TimelinePage{}, err
	}
	for i := range page.Rows {
		row := &page.Rows[i]
		row.Name, row.AssetDeleted, row.CloudAccountName, row.Zone = a.Name, a.Deleted, a.CloudAccountName, a.Zone
	}
	earliest, coverage, err := assetFactsTx(ctx, tx, g, codes, a)
	if err != nil {
		return TimelinePage{}, err
	}
	return TimelinePage{
		ChangePage:         page,
		Asset:              TimelineAsset{AssetKey: a.AssetKey, Name: a.Name, Deleted: a.Deleted},
		EarliestRetainedAt: earliest,
		Coverage:           coverage,
	}, nil
}

// AssetFactsTx is the TimelineTx resolution followed by only the oldest
// entry and the coverage.
func (r *Repo) AssetFactsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, _ time.Time, family, key string) (*time.Time, *UnitCoverage, error) {
	a, err := resolveAsset(ctx, tx, g, family, key)
	if err != nil {
		return nil, nil, err
	}
	return assetFactsTx(ctx, tx, g, codes, a)
}

// assetFactsTx reads the oldest retained observed_at of the asset (one
// probe of idx_assets_changes_asset) and, only when unitFactsReadable
// holds, the coverage of its unit; otherwise no assets_sync_units
// statement runs.
func assetFactsTx(ctx context.Context, tx *gorm.DB, g scope.Grants, codes CallerCodes, a timelineAsset) (*time.Time, *UnitCoverage, error) {
	where, args := a.bound()
	var oldest []time.Time
	if err := tx.WithContext(ctx).Raw("SELECT c.observed_at FROM assets_changes c WHERE "+where+
		" ORDER BY c.observed_at ASC, c.id ASC LIMIT 1", args...).Scan(&oldest).Error; err != nil {
		return nil, nil, err
	}
	var earliest *time.Time
	if len(oldest) > 0 {
		earliest = &oldest[0]
	}
	if !unitFactsReadable(g, codes, a.CloudAccountID, a.family) {
		return earliest, nil, nil
	}
	coverage, err := coverageTx(ctx, tx, a)
	if err != nil {
		return nil, nil, err
	}
	return earliest, coverage, nil
}

// coverageTx reads the recording state of the asset's unit, derived from
// the current row's provider, table, region and zone. A unit without a row
// is unit_known false with null facts.
func coverageTx(ctx context.Context, tx *gorm.DB, a timelineAsset) (*UnitCoverage, error) {
	table, ok := unitspec.TableOf(a.Provider, a.family)
	if !ok {
		return nil, fmt.Errorf("history: no table for %s %s", a.Provider, a.family)
	}
	u, err := unitspec.UnitFor(a.Provider, table, a.Region, a.Zone)
	if err != nil {
		return nil, fmt.Errorf("history: unit of %s: %w", a.AssetKey, err)
	}
	cov := &UnitCoverage{Unit: UnitRef{ResourceType: u.ResourceType, LocationType: u.LocationType, Location: u.Location}}
	var rows []struct {
		ChangeBaselineAt    *time.Time
		ChangeBaselineRunID *uint64
		ChangeGapStartedAt  *time.Time
		ChangeGapEndedAt    *time.Time
	}
	if err := tx.WithContext(ctx).Raw(`SELECT change_baseline_at, change_baseline_run_id, change_gap_started_at, change_gap_ended_at
FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		a.CloudAccountID, u.ResourceType, u.LocationType, u.Location).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return cov, nil
	}
	row := rows[0]
	cov.UnitKnown = true
	cov.BaselineAt = instantPtr(row.ChangeBaselineAt)
	cov.BaselineRunID = row.ChangeBaselineRunID
	cov.GapOpenSince = instantPtr(row.ChangeGapStartedAt)
	cov.PreviousGapEndedAt = instantPtr(row.ChangeGapEndedAt)
	return cov, nil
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
