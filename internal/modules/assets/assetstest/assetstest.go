//go:build dbtest

// Package assetstest holds the shared dbtest fixture builders for asset
// sync and change-record tests: a migrated database with one cloud account,
// explicit-ID asset rows, unit rows, admitted runs, full-state snapshots,
// injected change-insert failures, log capture and the scripted round core
// used by the per-provider fixture fetchers.
package assetstest

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/db"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// Fixture identities returned by the provider fixture fetchers.
const (
	AWSAccountID    = "111111111111"
	AliyunAccountID = "1234567890123456"
	GCPProjectID    = "target-project"
)

// Env is one migrated database with one enabled cloud account.
type Env struct {
	DB      *gorm.DB
	Account *models.CloudAccount
	Runs    *runs.Repo
}

// NewEnv starts a migrated database and seeds a cloud key and an enabled
// account of provider with the given regions (GCP accounts get project
// GCPProjectID).
func NewEnv(t *testing.T, provider string, regions ...string) *Env {
	t.Helper()
	gdb, teardown := db.StartTestPostgres(t, migrationsDir())
	t.Cleanup(teardown)
	e := &Env{DB: gdb, Runs: runs.NewRepo(gdb)}
	e.Account = e.createAccount(t, "assetstest-key", "assetstest-account", provider, regions)
	return e
}

// AddAccount seeds another enabled account of provider, with its own cloud
// key, in the Env's database. GCP accounts get project GCPProjectID.
func (e *Env) AddAccount(t *testing.T, provider string, regions ...string) *models.CloudAccount {
	t.Helper()
	var n int64
	// Unscoped: soft-deleted accounts keep their names and keys.
	require.NoError(t, e.DB.Unscoped().Model(&models.CloudAccount{}).Count(&n).Error)
	return e.createAccount(t, fmt.Sprintf("assetstest-key-%d", n+1), fmt.Sprintf("assetstest-account-%d", n+1), provider, regions)
}

func (e *Env) createAccount(t *testing.T, keyName, accountName, provider string, regions []string) *models.CloudAccount {
	t.Helper()
	key := &models.CredentialCloudKey{Name: keyName, Provider: provider}
	switch provider {
	case "aws", "aliyun":
		key.AccessKeyIDEnc, key.SecretAccessKeyEnc = []byte("sealed-ak"), []byte("sealed-sk")
	case "gcp":
		key.AuthType = "service_account_json"
		key.ServiceAccountJSONEnc = []byte("sealed-json")
		key.ServiceAccountEmail = "reader@example.test"
		key.CredentialProjectID = "home-project"
	default:
		t.Fatalf("assetstest: unknown provider %q", provider)
	}
	require.NoError(t, e.DB.Create(key).Error)
	acc := &models.CloudAccount{Name: accountName, Provider: provider, CloudKeyID: key.ID, Enabled: true, EnabledRegions: models.StringArray(regions)}
	if provider == "gcp" {
		acc.ProjectID = GCPProjectID
	}
	require.NoError(t, e.DB.Create(acc).Error)
	return acc
}

func migrationsDir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("assetstest: cannot locate source file")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "migrations")
}

// Row seeds one asset row with an explicit id (0 = sequence) in a unitspec
// table. An explicit id moves the table's sequence past the table's max id.
// Raw holds extra columns passed to the driver as-is (JSON columns take
// strings or bytes). A zero LastSeenAt stores the database's now(); other
// NOT NULL columns without a default get a zero value (” / 0 / false / '{}'
// / now()).
type Row struct {
	Table                  string
	ID                     uint64
	NativeID, Region, Zone string
	LastSeenAt             time.Time
	DeletedAt              *time.Time
	Raw                    map[string]any
}

// descriptorFor finds the unitspec descriptor of an asset table.
func descriptorFor(table string) (unitspec.Descriptor, bool) {
	for _, provider := range []string{"aws", "aliyun", "gcp"} {
		for _, rt := range []string{"instance", "network", "database", "security_group", "firewall", "subnet"} {
			for _, d := range unitspec.Descriptors(provider, rt) {
				if d.Table == table {
					return d, true
				}
			}
		}
	}
	return unitspec.Descriptor{}, false
}

type column struct {
	required bool // NOT NULL without a default
	dataType string
}

func (e *Env) columns(t *testing.T, table string) map[string]column {
	t.Helper()
	var rows []struct {
		ColumnName, DataType string
		Required             bool
	}
	require.NoError(t, e.DB.Raw(`SELECT column_name, data_type, (is_nullable = 'NO' AND column_default IS NULL) AS required
FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`, table).Scan(&rows).Error)
	out := make(map[string]column, len(rows))
	for _, r := range rows {
		out[r.ColumnName] = column{required: r.Required, dataType: r.DataType}
	}
	return out
}

// zeroLiteral is the SQL value Seed writes into a required column the row
// does not set.
func zeroLiteral(dataType string) (string, bool) {
	switch dataType {
	case "text", "character varying":
		return "''", true
	case "smallint", "integer", "bigint", "numeric":
		return "0", true
	case "boolean":
		return "false", true
	case "jsonb", "json", "ARRAY":
		return "'{}'", true
	case "timestamp with time zone", "timestamp without time zone":
		return "now()", true
	}
	return "", false
}

// Seed inserts the rows for e.Account and returns them with their IDs.
func (e *Env) Seed(t *testing.T, rows ...Row) []Row {
	t.Helper()
	return e.SeedFor(t, e.Account.ID, rows...)
}

// SeedFor is Seed for another account of the Env's database.
func (e *Env) SeedFor(t *testing.T, accountID uint64, rows ...Row) []Row {
	t.Helper()
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		d, ok := descriptorFor(r.Table)
		require.True(t, ok, "assetstest: %q is not a unitspec table", r.Table)
		cols := e.columns(t, r.Table)
		names := []string{"cloud_account_id", d.NativeIDColumn, "region"}
		values := []string{"?", "?", "?"}
		args := []any{accountID, r.NativeID, r.Region}
		add := func(name, value string, arg ...any) {
			names, values, args = append(names, name), append(values, value), append(args, arg...)
		}
		if r.ID != 0 {
			add("id", "?", r.ID)
		}
		if r.Zone != "" {
			_, ok := cols["zone"]
			require.True(t, ok, "assetstest: %s has no zone column", r.Table)
			add("zone", "?", r.Zone)
		}
		if r.LastSeenAt.IsZero() {
			add("last_seen_at", "now()")
		} else {
			add("last_seen_at", "?", r.LastSeenAt)
		}
		if r.DeletedAt != nil {
			add("deleted_at", "?", *r.DeletedAt)
		}
		for _, k := range slices.Sorted(maps.Keys(r.Raw)) {
			_, ok := cols[k]
			require.True(t, ok, "assetstest: %s has no column %q", r.Table, k)
			require.False(t, slices.Contains(names, k), "assetstest: set %q through the Row field, not Raw", k)
			add(k, "?", r.Raw[k])
		}
		for _, c := range slices.Sorted(maps.Keys(cols)) {
			if !cols[c].required || slices.Contains(names, c) || c == "id" {
				continue
			}
			lit, ok := zeroLiteral(cols[c].dataType)
			require.True(t, ok, "assetstest: %s.%s (%s) needs a value in Raw", r.Table, c, cols[c].dataType)
			add(c, lit)
		}
		var id uint64
		q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING id", r.Table, strings.Join(names, ", "), strings.Join(values, ", "))
		require.NoError(t, e.DB.Raw(q, args...).Scan(&id).Error)
		if r.ID != 0 {
			// Keep later sequence IDs (publisher inserts) clear of explicit ones.
			require.NoError(t, e.DB.Exec(fmt.Sprintf("SELECT setval(pg_get_serial_sequence('%s', 'id'), (SELECT max(id) FROM %s))", r.Table, r.Table)).Error)
		}
		r.ID = id
		out = append(out, r)
	}
	return out
}

// InsertChange writes one change row with every column as given except the
// ID, which the sequence assigns, and returns it with that ID. It fails the
// test when the row violates a 00028 constraint; it never repairs the row.
func (e *Env) InsertChange(t *testing.T, c models.AssetsChange) models.AssetsChange {
	t.Helper()
	out, err := e.TryInsertChange(c)
	require.NoError(t, err, "assetstest: invalid change row")
	return out
}

// TryInsertChange is InsertChange returning the insert error instead of
// failing the test. Any ID set on c is ignored.
func (e *Env) TryInsertChange(c models.AssetsChange) (models.AssetsChange, error) {
	c.ID = 0
	if err := e.DB.Create(&c).Error; err != nil {
		return models.AssetsChange{}, err
	}
	return c, nil
}

// SeedUnit writes (or overwrites the recording state of) the unit row for
// u, with accepted_sweep_at = -infinity when the row is new.
func (e *Env) SeedUnit(t *testing.T, u unitspec.Unit, baselineAt *time.Time, gapStartedAt, gapEndedAt *time.Time) {
	t.Helper()
	require.NoError(t, unitspec.Validate(u))
	require.NoError(t, e.DB.Exec(`INSERT INTO assets_sync_units (cloud_account_id, resource_type, location_type, location, region, zone,
  accepted_sweep_at, change_baseline_at, change_gap_started_at, change_gap_ended_at)
VALUES (?, ?, ?, ?, ?, ?, '-infinity', ?, ?, ?)
ON CONFLICT (cloud_account_id, resource_type, location_type, location) DO UPDATE
SET change_baseline_at = EXCLUDED.change_baseline_at, change_gap_started_at = EXCLUDED.change_gap_started_at,
    change_gap_ended_at = EXCLUDED.change_gap_ended_at`,
		e.Account.ID, u.ResourceType, u.LocationType, u.Location, u.Region, u.Zone, baselineAt, gapStartedAt, gapEndedAt).Error)
}

// Admitted is one unit run admitted under its own planning head.
type Admitted struct {
	HeadID, RunID uint64
	Unit          unitspec.Unit
	Attempt       int64
	SweepAt       time.Time
}

// Admit opens a planning head for one unit and admits its run, as the
// engine does, at the account's current scope revision; returns the real
// head ID.
func (e *Env) Admit(t *testing.T, u unitspec.Unit, trigger string, actor *uint64) Admitted {
	t.Helper()
	ctx := context.Background()
	var revision int64
	require.NoError(t, e.DB.Raw("SELECT scope_revision FROM cloud_accounts WHERE id = ?", e.Account.ID).Scan(&revision).Error)
	head, err := e.Runs.InsertPlanning(ctx, runs.PlanningRequest{CloudAccountID: e.Account.ID, Provider: e.Account.Provider, ScopeRevision: revision, Trigger: trigger, TriggeredByUserID: actor, Timeout: 15 * time.Minute})
	require.NoError(t, err)
	require.NoError(t, e.DB.Transaction(func(tx *gorm.DB) error {
		return e.Runs.FinishPlanningSuccessTx(ctx, tx, head.ID, []string{unitspec.Element(u)})
	}))
	run, err := e.Runs.InsertUnit(ctx, runs.UnitRequest{ParentRunID: head.ID, CloudAccountID: e.Account.ID, Provider: e.Account.Provider, ScopeRevision: revision,
		ResourceType: u.ResourceType, LocationType: u.LocationType, Location: u.Location, Region: u.Region, Zone: u.Zone, Trigger: trigger, TriggeredByUserID: actor})
	require.NoError(t, err)
	return Admitted{HeadID: head.ID, RunID: run.ID, Unit: u, Attempt: run.Attempt, SweepAt: run.StartedAt}
}

// State is every row a publish of one unit may touch, as full column maps
// decoded from to_jsonb (timestamps are text with microseconds).
// Assets carry their table name under "_table" and are ordered by (table, id);
// Runs and Changes cover the whole account, ordered by id.
type State struct{ Assets, Unit, Runs, Changes []map[string]any }

// Snapshot reads the unit's asset rows (live and tombstoned, in the unit's
// location predicate), its unit row, and the account's runs and change rows.
// Compare two snapshots with require.Equal.
func (e *Env) Snapshot(t *testing.T, u unitspec.Unit) State {
	t.Helper()
	var s State
	ds := unitspec.Descriptors(u.Provider, u.ResourceType)
	require.NotEmpty(t, ds, "assetstest: unit outside the matrix")
	slices.SortFunc(ds, func(a, b unitspec.Descriptor) int { return strings.Compare(a.Table, b.Table) })
	for _, d := range ds {
		pred, args, err := unitspec.LocationPredicate(d, e.Account.ID, u)
		require.NoError(t, err)
		rows := e.jsonRows(t, "SELECT to_jsonb(t) FROM "+d.Table+" t WHERE "+pred+" ORDER BY id", args...)
		for _, r := range rows {
			r["_table"] = d.Table
		}
		s.Assets = append(s.Assets, rows...)
	}
	s.Unit = e.jsonRows(t, `SELECT to_jsonb(t) FROM assets_sync_units t WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		e.Account.ID, u.ResourceType, u.LocationType, u.Location)
	s.Runs = e.jsonRows(t, "SELECT to_jsonb(t) FROM assets_sync_runs t WHERE cloud_account_id = ? ORDER BY id", e.Account.ID)
	s.Changes = e.jsonRows(t, "SELECT to_jsonb(t) FROM assets_changes t WHERE cloud_account_id = ? ORDER BY id", e.Account.ID)
	return s
}

// jsonRows reads whole rows through to_jsonb, so every column (including
// -infinity timestamps, inet and arrays) compares by its exact text form;
// numbers stay json.Number.
func (e *Env) jsonRows(t *testing.T, query string, args ...any) []map[string]any {
	t.Helper()
	var raws []string
	require.NoError(t, e.DB.Raw(query, args...).Scan(&raws).Error)
	out := make([]map[string]any, 0, len(raws))
	for _, raw := range raws {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		row := map[string]any{}
		require.NoError(t, dec.Decode(&row))
		out = append(out, row)
	}
	return out
}

// ChangesForRun returns the change rows recorded by one unit run, by id.
func (e *Env) ChangesForRun(t *testing.T, runID uint64) []models.AssetsChange {
	t.Helper()
	var out []models.AssetsChange
	require.NoError(t, e.DB.Where("run_id = ?", runID).Order("id").Find(&out).Error)
	return out
}

// FailChangeInsertsMessage is the error text raised by FailChangeInserts.
const FailChangeInsertsMessage = "assetstest: injected change insert failure"

// FailChangeInserts installs a trigger on assets_changes that lets the next
// afterRows inserted rows through and fails every later one. The counter is a
// sequence, so rolled-back rows still count. t.Cleanup drops the trigger.
func FailChangeInserts(t *testing.T, db *gorm.DB, afterRows int) {
	t.Helper()
	require.GreaterOrEqual(t, afterRows, 0)
	for _, stmt := range []string{
		`CREATE SEQUENCE assetstest_change_insert_seq`,
		fmt.Sprintf(`CREATE FUNCTION assetstest_fail_change_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF nextval('assetstest_change_insert_seq') > %d THEN
    RAISE EXCEPTION '%s';
  END IF;
  RETURN NEW;
END $$`, afterRows, FailChangeInsertsMessage),
		`CREATE TRIGGER assetstest_fail_change_insert BEFORE INSERT ON assets_changes FOR EACH ROW EXECUTE FUNCTION assetstest_fail_change_insert()`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	t.Cleanup(func() {
		for _, stmt := range []string{
			`DROP TRIGGER IF EXISTS assetstest_fail_change_insert ON assets_changes`,
			`DROP FUNCTION IF EXISTS assetstest_fail_change_insert()`,
			`DROP SEQUENCE IF EXISTS assetstest_change_insert_seq`,
		} {
			if err := db.Exec(stmt).Error; err != nil {
				t.Errorf("assetstest: cleanup %q: %v", stmt, err)
			}
		}
	})
}

// LogRecord is one captured log entry with its resolved attributes; group
// names prefix keys as "group.key".
type LogRecord struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

// CaptureLogs returns a logger that records every entry at any level and a
// function returning a copy of the records so far.
func CaptureLogs(t *testing.T) (*slog.Logger, func() []LogRecord) {
	t.Helper()
	sink := &logSink{}
	return slog.New(&captureHandler{sink: sink}), func() []LogRecord {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return slices.Clone(sink.records)
	}
}

type logSink struct {
	mu      sync.Mutex
	records []LogRecord
}

type captureHandler struct {
	sink   *logSink
	attrs  []slog.Attr
	prefix string
}

func (*captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]any{}
	for _, a := range h.attrs {
		addAttr(attrs, "", a)
	}
	r.Attrs(func(a slog.Attr) bool {
		addAttr(attrs, h.prefix, a)
		return true
	})
	h.sink.mu.Lock()
	defer h.sink.mu.Unlock()
	h.sink.records = append(h.sink.records, LogRecord{Level: r.Level, Message: r.Message, Attrs: attrs})
	return nil
}

func addAttr(out map[string]any, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p = prefix + a.Key + "."
		}
		for _, g := range v.Group() {
			addAttr(out, p, g)
		}
		return
	}
	out[prefix+a.Key] = v.Any()
}

func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	next.attrs = slices.Clone(h.attrs)
	for _, a := range attrs {
		if h.prefix != "" {
			a.Key = h.prefix + a.Key
		}
		next.attrs = append(next.attrs, a)
	}
	return &next
}

func (h *captureHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.prefix = h.prefix + name + "."
	return &next
}
