package changes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// Change kinds, sources and evidence values stored in assets_changes.
const (
	KindFirstSeen      = "first_seen"
	KindUpdated        = "updated"
	KindMissingSweep   = "missing_sweep"
	KindReappeared     = "reappeared"
	KindScopeRemoved   = "scope_removed"
	KindAccountDeleted = "account_deleted"

	SourceSync = "sync"

	EvidenceSweep      = "sweep"
	EvidenceLocalScope = "local_scope"
)

// exitKinds is the SQL list of kinds that record a tombstone.
const exitKinds = "'" + KindMissingSweep + "','" + KindScopeRemoved + "','" + KindAccountDeleted + "'"

// ErrInconsistent means the captured change set does not match what the
// publisher reported; the publish must roll back.
var ErrInconsistent = errors.New("change capture does not match the publish")

// InconsistentError carries the reconciliation counts (never row data).
// errors.Is(err, ErrInconsistent) holds.
type InconsistentError struct{ PostLive, Seen, Missing, SoftDeleted int64 }

func (e *InconsistentError) Error() string {
	return fmt.Sprintf("%s: post_live=%d seen=%d missing=%d soft_deleted=%d", ErrInconsistent, e.PostLive, e.Seen, e.Missing, e.SoftDeleted)
}

func (e *InconsistentError) Is(target error) bool { return target == ErrInconsistent }

// Recorder captures change records around unit publishes. A disabled
// recorder (kill switch) only marks recording gaps.
type Recorder struct{ enabled bool }

func NewRecorder(enabled bool) *Recorder { return &Recorder{enabled: enabled} }

func (r *Recorder) Enabled() bool { return r != nil && r.enabled }

// PublishContext is the scalar context of one fenced unit publish.
type PublishContext struct {
	AccountID      uint64
	Unit           unitspec.Unit // Provider set
	ScopeRevision  int64
	RunID, RoundID uint64
	Trigger        string
	ActorID        *uint64
	SweepAt        time.Time
}

// Summary counts the change rows one publish recorded.
type Summary struct{ FirstSeen, Updated, MissingSweep, Reappeared int }

// liveRow is one pre-read live row.
type liveRow struct {
	nativeID, region string
	lastSeenAt       time.Time
	proj             Projection
}

// tableCapture is the per-table state; every map is keyed by row ID within
// this table only, so equal IDs in sibling tables never meet.
type tableCapture struct {
	spec  tableSpec
	where string
	args  []any
	pre   map[uint64]*liveRow
	tombs map[uint64]time.Time // stored deleted_at as read back
}

// Capture is the state of one unit publish between BeginTx and FinishTx.
type Capture struct {
	enabled bool
	pc      PublishContext
	tables  []*tableCapture

	baselineAt, gapStartedAt, gapEndedAt *time.Time
	// recovery is set when the unit has an open gap: this publish closes it
	// and pairs nothing.
	recovery bool
	// pairAfter is G: exits observed at or before it never bind a
	// reappearance; nil is -infinity.
	pairAfter *time.Time
}

// BeginTx runs after the fence row is locked and before the publisher: it
// reads the unit's change state and, when enabled, pre-reads live rows and
// scoped tombstones of every unit table.
func (r *Recorder) BeginTx(ctx context.Context, tx *gorm.DB, pc PublishContext) (*Capture, error) {
	if err := unitspec.Validate(pc.Unit); err != nil {
		return nil, fmt.Errorf("changes: %w", err)
	}
	specs, err := specsFor(pc.Unit.Provider, pc.Unit.ResourceType)
	if err != nil {
		return nil, err
	}
	tx = tx.WithContext(ctx)
	c := &Capture{enabled: r.Enabled(), pc: pc}
	var state []struct {
		ChangeBaselineAt   *time.Time
		ChangeGapStartedAt *time.Time
		ChangeGapEndedAt   *time.Time
	}
	if err := tx.Raw(`SELECT change_baseline_at, change_gap_started_at, change_gap_ended_at FROM assets_sync_units
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		pc.AccountID, pc.Unit.ResourceType, pc.Unit.LocationType, pc.Unit.Location).Scan(&state).Error; err != nil {
		return nil, err
	}
	if len(state) != 1 {
		return nil, errors.New("changes: unit row missing")
	}
	c.baselineAt, c.gapStartedAt, c.gapEndedAt = state[0].ChangeBaselineAt, state[0].ChangeGapStartedAt, state[0].ChangeGapEndedAt
	// G is fixed before any pairing: exits must follow the last gap end. A
	// recovery publish pairs nothing and moves the gap end past every
	// retained exit of the unit (settleUnitTx).
	c.recovery = c.gapStartedAt != nil
	c.pairAfter = c.gapEndedAt
	if !c.enabled {
		return c, nil
	}
	for _, s := range specs {
		where, args, err := unitScope(s.Descriptor, pc.AccountID, pc.Unit)
		if err != nil {
			return nil, fmt.Errorf("changes: %w", err)
		}
		tc := &tableCapture{spec: s, where: where, args: args, pre: map[uint64]*liveRow{}, tombs: map[uint64]time.Time{}}
		if err := tc.readLive(tx, s.liveQuery(where), args, func(id uint64, row *liveRow) error {
			tc.pre[id] = row
			return nil
		}); err != nil {
			return nil, err
		}
		if err := tc.readTombstones(tx); err != nil {
			return nil, err
		}
		c.tables = append(c.tables, tc)
	}
	return c, nil
}

// readLive streams one live-row query and closes its cursor before
// returning.
func (tc *tableCapture) readLive(tx *gorm.DB, query string, args []any, each func(uint64, *liveRow) error) (err error) {
	rows, err := tx.Raw(query, args...).Rows()
	if err != nil {
		return err
	}
	defer closeRows(rows, &err)
	for rows.Next() {
		id, row, err := tc.scanLive(rows)
		if err != nil {
			return err
		}
		if err := each(id, row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// scanLive decodes one liveQuery row: id, native ID, region, last_seen_at,
// deleted_at, then the family's raw columns (rawColumnsFor order).
func (tc *tableCapture) scanLive(rows *sql.Rows) (uint64, *liveRow, error) {
	var (
		id        int64
		row       liveRow
		deletedAt *time.Time
		raw       Raw
	)
	dest := []any{&id, &row.nativeID, &row.region, &row.lastSeenAt, &deletedAt}
	var (
		status, engineVersion *string
		nics                  []byte
		private, public       string
	)
	switch {
	case tc.spec.Family == "instance" && tc.spec.Provider == "aws":
		dest = append(dest, &status, &private, &public)
	case tc.spec.Family == "instance":
		dest = append(dest, &status, &nics)
	case tc.spec.Family == "database":
		dest = append(dest, &raw.PubliclyAccessible, &engineVersion)
	}
	if err := rows.Scan(dest...); err != nil {
		return 0, nil, err
	}
	raw.Status, raw.EngineVersion, raw.NICs = deref(status), deref(engineVersion), nics
	if tc.spec.Provider == "aws" && tc.spec.Family == "instance" {
		raw.HostAddrs = []string{private, public}
	}
	row.proj = Project(tc.spec.Family, raw)
	return uint64(id), &row, nil
}

func (tc *tableCapture) readTombstones(tx *gorm.DB) (err error) {
	rows, err := tx.Raw(tc.spec.tombstoneQuery(tc.where), tc.args...).Rows()
	if err != nil {
		return err
	}
	defer closeRows(rows, &err)
	for rows.Next() {
		var (
			id               int64
			nativeID, region string
			lastSeenAt       time.Time
			deletedAt        time.Time
		)
		if err := rows.Scan(&id, &nativeID, &region, &lastSeenAt, &deletedAt); err != nil {
			return err
		}
		tc.tombs[uint64(id)] = deletedAt
	}
	return rows.Err()
}

// closeRows closes a cursor and keeps the first error.
func closeRows(rows *sql.Rows, err *error) {
	if cerr := rows.Close(); *err == nil {
		*err = cerr
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// reappearance is one reactivated tombstone awaiting pairing.
type reappearance struct {
	index     int // into the buffered rows
	id        uint64
	deletedAt time.Time
}

// finish is the buffered result of one FinishTx.
type finish struct {
	sum               Summary
	out               []models.AssetsChange
	pending           [][]reappearance // reappearances per table
	postLive, missing int64
	consistent        bool
}

// FinishTx runs after the publisher and sweep verification: classify,
// verify exits, reconcile against stats, pair reappearances, insert, then
// update baseline/gap fields. Disabled: only the gap start.
func (c *Capture) FinishTx(ctx context.Context, tx *gorm.DB, seen, softDeleted int64) (Summary, error) {
	tx = tx.WithContext(ctx)
	if !c.enabled {
		return Summary{}, c.markGapTx(tx)
	}
	baseline := c.baselineAt == nil || c.recovery
	f := &finish{pending: make([][]reappearance, len(c.tables)), consistent: true}
	for ti, tc := range c.tables {
		if err := c.classifyTx(tx, ti, tc, baseline, f); err != nil {
			return Summary{}, err
		}
		if err := c.verifyExitsTx(tx, tc, f); err != nil {
			return Summary{}, err
		}
	}
	// Reconcile against the publisher's own counts, summed over the tables.
	if !f.consistent || f.postLive != seen || f.missing != softDeleted {
		return Summary{}, &InconsistentError{PostLive: f.postLive, Seen: seen, Missing: f.missing, SoftDeleted: softDeleted}
	}
	for ti, cands := range f.pending {
		// A recovery publish leaves every reappeared bound NULL.
		if len(cands) == 0 || c.recovery {
			continue
		}
		if err := c.pairTx(tx, c.tables[ti], cands, f.out); err != nil {
			return Summary{}, err
		}
	}
	// Every cursor is closed by now: insert, then update the unit row.
	if err := insertChanges(ctx, tx, f.out); err != nil {
		return Summary{}, err
	}
	if err := c.settleUnitTx(tx, baseline); err != nil {
		return Summary{}, err
	}
	return f.sum, nil
}

// classifyTx streams the table's post-live rows (live, last_seen_at =
// SweepAt): a pre-live key compares to updated, a tombstone key is
// reappeared, anything else is first_seen unless the unit is in baseline
// mode. Matched pre-live keys are removed from tc.pre.
func (c *Capture) classifyTx(tx *gorm.DB, ti int, tc *tableCapture, baseline bool, f *finish) error {
	args := append(append([]any{}, tc.args...), c.pc.SweepAt)
	return tc.readLive(tx, tc.spec.liveQuery(tc.where+" AND last_seen_at = ?::timestamptz"), args, func(id uint64, row *liveRow) error {
		f.postLive++
		if prev, ok := tc.pre[id]; ok {
			delete(tc.pre, id)
			changed := Diff(prev.proj, row.proj)
			if len(changed) == 0 {
				return nil
			}
			rec := c.row(tc, id, row, KindUpdated)
			rec.ChangedFields = models.StringArray(changed)
			rec.PreviousObservedAt = timePtr(prev.lastSeenAt)
			var err error
			if rec.Before, err = encode(pick(prev.proj, changed)); err != nil {
				return err
			}
			if rec.After, err = encode(pick(row.proj, changed)); err != nil {
				return err
			}
			f.out = append(f.out, rec)
			f.sum.Updated++
			return nil
		}
		deletedAt, reappeared := tc.tombs[id]
		kind := KindFirstSeen
		switch {
		case reappeared:
			kind = KindReappeared
		case baseline:
			return nil
		}
		rec := c.row(tc, id, row, kind)
		var err error
		if rec.After, err = encode(row.proj); err != nil {
			return err
		}
		if reappeared {
			f.pending[ti] = append(f.pending[ti], reappearance{index: len(f.out), id: id, deletedAt: deletedAt})
			f.sum.Reappeared++
		} else {
			f.sum.FirstSeen++
		}
		f.out = append(f.out, rec)
		return nil
	})
}

// verifyExitsTx proves every remaining pre-live key was tombstoned by this
// publish with one query per table, and records missing_sweep with the
// stored deleted_at. An absent or still-live key makes the capture
// inconsistent.
func (c *Capture) verifyExitsTx(tx *gorm.DB, tc *tableCapture, f *finish) error {
	if len(tc.pre) == 0 {
		return nil
	}
	ids := sortedKeys(tc.pre)
	var verified []struct {
		ID        uint64
		DeletedAt *time.Time
	}
	if err := tx.Raw("SELECT id, deleted_at FROM "+tc.spec.Table+" WHERE id = ANY(?::bigint[]) ORDER BY id", bigintArray(ids)).Scan(&verified).Error; err != nil {
		return err
	}
	if len(verified) != len(ids) {
		f.consistent = false
	}
	for _, v := range verified {
		prev, ok := tc.pre[v.ID]
		if !ok || v.DeletedAt == nil {
			f.consistent = false
			continue
		}
		rec := c.row(tc, v.ID, prev, KindMissingSweep)
		var err error
		if rec.Before, err = encode(prev.proj); err != nil {
			return err
		}
		rec.PreviousObservedAt = timePtr(prev.lastSeenAt)
		rec.AssetDeletedAt = timePtr(*v.DeletedAt)
		f.out = append(f.out, rec)
		f.missing++
		f.sum.MissingSweep++
	}
	return nil
}

// pair binds reappeared rows to exactly one exit record of the same asset
// whose asset_deleted_at equals the stored tombstone and whose observed_at
// is after G; zero or several candidates leave the bound NULL. The single
// candidate must also precede this sweep: the upper bound applies after
// counting, so an exit dated after the sweep (a clock step back) neither
// inverts the interval nor hides an ambiguous older cycle.
func (c *Capture) pairTx(tx *gorm.DB, tc *tableCapture, cands []reappearance, out []models.AssetsChange) error {
	ids := make([]uint64, len(cands))
	deleted := make([]time.Time, len(cands))
	byID := make(map[uint64]int, len(cands))
	for i, r := range cands {
		ids[i], deleted[i] = r.id, r.deletedAt
		byID[r.id] = r.index
	}
	var bound []struct {
		ID         uint64
		ObservedAt time.Time
		Evidence   string
	}
	err := tx.Raw(`SELECT k.id, min(c.observed_at) AS observed_at, min(c.evidence) AS evidence
FROM unnest(?::bigint[], ?::timestamptz[]) AS k(id, deleted_at)
JOIN assets_changes c ON c.provider = ? AND c.family = ? AND c.asset_row_id = k.id
 AND c.kind IN (`+exitKinds+`) AND c.asset_deleted_at = k.deleted_at
 AND c.observed_at > COALESCE(?::timestamptz, '-infinity'::timestamptz)
GROUP BY k.id
HAVING count(*) = 1 AND max(c.observed_at) < ?::timestamptz`, bigintArray(ids), timestamptzArray(deleted), tc.spec.Provider, tc.spec.Family, c.pairAfter, c.pc.SweepAt).Scan(&bound).Error
	if err != nil {
		return err
	}
	for _, b := range bound {
		i, ok := byID[b.ID]
		if !ok {
			return errors.New("changes: pairing returned an unknown row")
		}
		out[i].PreviousObservedAt = timePtr(b.ObservedAt)
		out[i].Evidence = b.Evidence
	}
	return nil
}

// settleUnitTx sets the baseline on the first enabled publish and closes an
// open gap on the recovery publish. Nothing is written otherwise.
func (c *Capture) settleUnitTx(tx *gorm.DB, baseline bool) error {
	if !baseline {
		return nil
	}
	gapEnd := c.pc.SweepAt
	if c.recovery {
		var err error
		if gapEnd, err = c.recoveryGapEndTx(tx); err != nil {
			return err
		}
	}
	result := tx.Exec(`UPDATE assets_sync_units
SET change_baseline_run_id = CASE WHEN change_baseline_at IS NULL THEN ? ELSE change_baseline_run_id END,
    change_baseline_at = COALESCE(change_baseline_at, ?::timestamptz),
    change_gap_ended_at = CASE WHEN change_gap_started_at IS NOT NULL THEN ?::timestamptz ELSE change_gap_ended_at END,
    change_gap_started_at = NULL
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		c.pc.RunID, c.pc.SweepAt, gapEnd,
		c.pc.AccountID, c.pc.Unit.ResourceType, c.pc.Unit.LocationType, c.pc.Unit.Location)
	return unitUpdated(result)
}

// recoveryGapEndTx is GREATEST(SweepAt, latest retained exit of any row in
// the unit's scope): an exit dated after the recovery sweep (a database
// clock stepped back) can never bind a later reappearance across the gap.
// Only exits later than SweepAt can raise the result, so the scan reads the
// account's observations after SweepAt (idx_assets_changes_account, normally
// none) and keeps those whose asset row is in the unit's scope, live or
// tombstoned.
func (c *Capture) recoveryGapEndTx(tx *gorm.DB) (time.Time, error) {
	end := c.pc.SweepAt
	for _, tc := range c.tables {
		var latest []struct{ At *time.Time }
		args := append([]any{c.pc.AccountID, c.pc.SweepAt, tc.spec.Provider, tc.spec.Family}, tc.args...)
		if err := tx.Raw(`SELECT max(c.observed_at) AS at FROM assets_changes c
WHERE c.cloud_account_id = ? AND c.observed_at > ?::timestamptz
 AND c.provider = ? AND c.family = ? AND c.kind IN (`+exitKinds+`)
 AND EXISTS (SELECT 1 FROM `+tc.spec.Table+` t WHERE t.id = c.asset_row_id AND (`+tc.where+`))`, args...).Scan(&latest).Error; err != nil {
			return time.Time{}, err
		}
		if len(latest) == 1 && latest[0].At != nil && latest[0].At.After(end) {
			end = *latest[0].At
		}
	}
	return end, nil
}

// markGapTx opens a recording gap at this publish unless one is open.
func (c *Capture) markGapTx(tx *gorm.DB) error {
	result := tx.Exec(`UPDATE assets_sync_units SET change_gap_started_at = COALESCE(change_gap_started_at, ?::timestamptz)
WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		c.pc.SweepAt, c.pc.AccountID, c.pc.Unit.ResourceType, c.pc.Unit.LocationType, c.pc.Unit.Location)
	return unitUpdated(result)
}

func unitUpdated(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("changes: unit row missing")
	}
	return nil
}

// row builds a sync change row from the context and the asset row, with
// evidence sweep (pairing may rebind a reappearance).
func (c *Capture) row(tc *tableCapture, id uint64, r *liveRow, kind string) models.AssetsChange {
	runID, roundID := c.pc.RunID, c.pc.RoundID
	rec := models.AssetsChange{
		CloudAccountID:    c.pc.AccountID,
		Provider:          tc.spec.Provider,
		Family:            tc.spec.Family,
		AssetRowID:        id,
		NativeID:          r.nativeID,
		Region:            r.region,
		Kind:              kind,
		Evidence:          EvidenceSweep,
		ChangedFields:     models.StringArray{},
		ProjectionVersion: ProjectionVersion,
		ObservedAt:        c.pc.SweepAt,
		Source:            SourceSync,
		ScopeRevision:     c.pc.ScopeRevision,
		RunID:             &runID,
		RoundID:           &roundID,
		TriggeredByUserID: c.pc.ActorID,
	}
	if c.pc.Trigger != "" {
		trigger := c.pc.Trigger
		rec.Trigger = &trigger
	}
	return rec
}

// pick returns the named fields of p.
func pick(p Projection, names []string) Projection {
	out := make(Projection, len(names))
	for _, n := range names {
		out[n] = p[n]
	}
	return out
}

// encode stores a projection as JSON; a family without fields (nil or
// empty projection) stores SQL NULL, never '{}'.
func encode(p Projection) (datatypes.JSON, error) {
	if len(p) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("changes: encode projection: %w", err)
	}
	return datatypes.JSON(b), nil
}

func timePtr(t time.Time) *time.Time { return &t }
