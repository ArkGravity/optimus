//go:build dbtest

// Package changematrix runs the change-record gate matrix (spec 1B-2
// acceptance) through a real engine round: Fetch → PublishSnapshot under the
// real fence, settlement and change observer, per provider unit and gate.
//
// The per-provider test files supply a Provider: the fixture fetch path of
// that provider and the mapping of generic Items to its round items. AWS uses
// awstest in front of the real aws.Provider Fetch (real fetcher seam). Aliyun
// and GCP have no injectable fetcher, so their fixture Provider
// (aliyuntest/gcptest) replaces Plan and Fetch and publishes through the
// real Publish* functions; engine, fence, PublishSnapshot and the observer
// are real for all three. Their production SDK-backed Fetch is covered with
// recording on by TestChangesSDKRecording in each provider package (HTTP
// transport fixtures; lifecycle kinds, projections, run ids and counts),
// while the interval, gap, cascade and fault gates run only here.
package changematrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
	"github.com/ArkGravity/optimus/internal/modules/credentials"
	"github.com/ArkGravity/optimus/tests/dbtest"
)

// Gate names, in matrix order.
const (
	GateLifecycle               = "lifecycle"
	GateZeroDiff                = "zero_diff"
	GateEmptyFirstSuccess       = "empty_first_success"
	GateFailedFirstPublishRetry = "failed_first_publish_retry"
	GateReactivationIDs         = "reactivation_ids"
	GateGapRecovery             = "gap_recovery"
	GateAfterGapEnd             = "after_gap_end"
	GateSoftDeletedFalsified    = "soft_deleted_falsified"
	GatePreliveKeyRemoved       = "prelive_key_removed"
	GateNetworkIDCollision      = "network_id_collision"

	// PartLifecycleUpdated is the updated part of the lifecycle gate.
	PartLifecycleUpdated = "lifecycle/updated"
)

// Fixture field values. Base items carry the base value, modified items the
// modified one; the per-provider mapping must use exactly these.
const (
	StatusBase            = "running"
	StatusModified        = "stopped"
	PrivateIP             = "10.0.0.1"
	PublicIPModified      = "203.0.113.9"
	EngineVersionBase     = "8.0.35"
	EngineVersionModified = "8.0.36"
	NameBase              = "base"
	NameModified          = "modified"
)

// Status is the raw native instance status of an item.
func Status(modified bool) string {
	if modified {
		return StatusModified
	}
	return StatusBase
}

// PublicIP is the public address of an instance item ("" = none).
func PublicIP(modified bool) string {
	if modified {
		return PublicIPModified
	}
	return ""
}

// NICs is the stored network_interfaces JSON of an Aliyun/GCP instance item.
func NICs(modified bool) datatypes.JSON {
	if modified {
		return datatypes.JSON(`[{"private_ipv4":["` + PrivateIP + `"],"public_ipv4":["` + PublicIPModified + `"]}]`)
	}
	return datatypes.JSON(`[{"private_ipv4":["` + PrivateIP + `"]}]`)
}

// EngineVersion is the database engine version of an item.
func EngineVersion(modified bool) string {
	if modified {
		return EngineVersionModified
	}
	return EngineVersionBase
}

// PubliclyAccessible is the database exposure of an item.
func PubliclyAccessible(modified bool) bool { return modified }

// Name is a non-projected field that changes with every modified item, so
// lifecycle-only families prove that unprojected changes record nothing.
func Name(modified bool) string {
	if modified {
		return NameModified
	}
	return NameBase
}

// Item is one fetched resource of a unit table.
type Item struct {
	Table, NativeID string
	Modified        bool
}

// Unit is one provider unit of the matrix. Neighbour rows go to
// SiblingRegion (regional units) or SiblingZone (zone units); a global unit
// uses another account of the same provider.
type Unit struct {
	Spec                       unitspec.Unit
	SiblingRegion, SiblingZone string
}

// Provider is the fixture fetch path of one provider.
type Provider struct {
	Name     string
	Regions  []string // enabled regions of every gate account
	Units    []Unit
	Consumer assetsync.CloudKeyConsumer
	// New builds a fresh provider and the function queueing one round of
	// items for a unit (keyed by its location).
	New func(t *testing.T) (assetsync.Provider, func(u Unit, items []Item))
}

type exceptionKey struct{ provider, resourceType, gate string }

const (
	reasonSingleTable = "network_id_collision needs two asset tables in one unit; this unit publishes one table"
	reasonGCPNetwork  = "GCP network and subnet are separate units, each with one table, so their IDs never meet in one capture"
	reasonNoFields    = "Projection v1 has no fields for vpc/subnet/firewall; the lifecycle round still asserts that the changed unprojected Name records no updated row"
)

// exceptions is the complete list of inapplicable unit × gate combinations.
// Every other combination runs; shrinking the matrix needs a spec decision.
var exceptions = map[exceptionKey]string{
	{"aws", "instance", GateNetworkIDCollision}:          reasonSingleTable,
	{"aws", "database", GateNetworkIDCollision}:          reasonSingleTable,
	{"aws", "security_group", GateNetworkIDCollision}:    reasonSingleTable,
	{"aliyun", "instance", GateNetworkIDCollision}:       reasonSingleTable,
	{"aliyun", "database", GateNetworkIDCollision}:       reasonSingleTable,
	{"aliyun", "security_group", GateNetworkIDCollision}: reasonSingleTable,
	{"gcp", "network", GateNetworkIDCollision}:           reasonGCPNetwork,
	{"gcp", "firewall", GateNetworkIDCollision}:          reasonGCPNetwork,
	{"gcp", "subnet", GateNetworkIDCollision}:            reasonGCPNetwork,
	{"gcp", "database", GateNetworkIDCollision}:          reasonGCPNetwork,
	{"gcp", "instance", GateNetworkIDCollision}:          reasonGCPNetwork,

	{"aws", "network", PartLifecycleUpdated}:           reasonNoFields,
	{"aws", "security_group", PartLifecycleUpdated}:    reasonNoFields,
	{"aliyun", "network", PartLifecycleUpdated}:        reasonNoFields,
	{"aliyun", "security_group", PartLifecycleUpdated}: reasonNoFields,
	{"gcp", "network", PartLifecycleUpdated}:           reasonNoFields,
	{"gcp", "firewall", PartLifecycleUpdated}:          reasonNoFields,
	{"gcp", "subnet", PartLifecycleUpdated}:            reasonNoFields,
}

func skipIfException(t *testing.T, provider, resourceType, gate string) {
	t.Helper()
	if reason, ok := exceptions[exceptionKey{provider, resourceType, gate}]; ok {
		t.Skip(reason)
	}
}

type gate struct {
	name string
	run  func(*testing.T, *harness)
}

var gates = []gate{
	{GateLifecycle, lifecycle},
	{GateZeroDiff, zeroDiff},
	{GateEmptyFirstSuccess, emptyFirstSuccess},
	{GateFailedFirstPublishRetry, failedFirstPublishRetry},
	{GateReactivationIDs, reactivationIDs},
	{GateGapRecovery, gapRecovery},
	{GateAfterGapEnd, afterGapEnd},
	{GateSoftDeletedFalsified, softDeletedFalsified},
	{GatePreliveKeyRemoved, preliveKeyRemoved},
	{GateNetworkIDCollision, networkIDCollision},
}

// Run runs every gate for every unit of p as t/<resource type>/<gate>.
// resourceTypes is the provider's required unit list, in order.
func Run(t *testing.T, p Provider, resourceTypes []string) {
	got := make([]string, len(p.Units))
	for i, u := range p.Units {
		require.NoError(t, unitspec.Validate(u.Spec))
		require.Equal(t, p.Name, u.Spec.Provider)
		got[i] = u.Spec.ResourceType
	}
	require.Equal(t, resourceTypes, got, "every unit of the provider runs")
	for k := range exceptions {
		if k.provider == p.Name {
			require.Contains(t, resourceTypes, k.resourceType, "exception names a unit of the matrix")
		}
	}
	base := assetstest.NewEnv(t, p.Name, p.Regions...)
	actor := dbtest.SeedUser(t, base.DB, "changematrix-actor")
	for _, u := range p.Units {
		t.Run(u.Spec.ResourceType, func(t *testing.T) {
			for _, g := range gates {
				t.Run(g.name, func(t *testing.T) {
					skipIfException(t, p.Name, u.Spec.ResourceType, g.name)
					g.run(t, newHarness(t, base, p, u, actor.ID))
				})
			}
		})
	}
}

// harness is one gate: a fresh account on the shared database, a fresh
// provider and engine, and the unit under test.
type harness struct {
	env    *assetstest.Env
	p      Provider
	u      Unit
	actor  uint64
	tables []unitspec.Descriptor
	engine *assetsync.Engine
	queue  func(Unit, []Item)
	logs   func() []assetstest.LogRecord

	mu   stdsync.Mutex
	hook func(assetsync.Snapshot) assetsync.Snapshot
}

var accountSeq atomic.Int64

func newHarness(t *testing.T, base *assetstest.Env, p Provider, u Unit, actor uint64) *harness {
	t.Helper()
	env := &assetstest.Env{DB: base.DB, Runs: base.Runs, Account: newAccount(t, base)}
	h := &harness{env: env, p: p, u: u, actor: actor, tables: unitspec.Descriptors(u.Spec.Provider, u.Spec.ResourceType)}
	inner, queue := p.New(t)
	h.queue = queue
	registry, err := assetsync.NewRegistry(&hookedProvider{Provider: inner, h: h})
	require.NoError(t, err)
	h.engine = assetsync.NewProviderEngine(env.DB, env.Runs, registry, p.Consumer, 30*time.Second, assetsync.DefaultAccountTimeout)
	h.engine.SetChangeRecorder(changes.NewRecorder(true))
	logger, logs := assetstest.CaptureLogs(t)
	h.engine.SetLogger(logger)
	h.logs = logs
	return h
}

// newAccount adds another enabled account of base's provider, key, project
// and regions, so every gate starts from empty asset, unit and run state.
func newAccount(t *testing.T, base *assetstest.Env) *models.CloudAccount {
	t.Helper()
	acc := &models.CloudAccount{
		Name:     fmt.Sprintf("changematrix-%d", accountSeq.Add(1)),
		Provider: base.Account.Provider, CloudKeyID: base.Account.CloudKeyID, ProjectID: base.Account.ProjectID,
		Enabled: true, EnabledRegions: slices.Clone(base.Account.EnabledRegions),
	}
	require.NoError(t, base.DB.Create(acc).Error)
	return acc
}

// hookedProvider lets a gate rewrite the snapshot of the unit under test
// after the real Fetch, e.g. to falsify its stats.
type hookedProvider struct {
	assetsync.Provider
	h *harness
}

func (p *hookedProvider) Fetch(ctx context.Context, unit assetsync.Unit, key *credentials.CloudKey) (assetsync.Snapshot, error) {
	s, err := p.Provider.Fetch(ctx, unit, key)
	if err != nil {
		return s, err
	}
	p.h.mu.Lock()
	hook := p.h.hook
	p.h.mu.Unlock()
	if hook != nil && unit.ResourceType == p.h.u.Spec.ResourceType && unit.Location == p.h.u.Spec.Location {
		s = hook(s)
	}
	return s, nil
}

func (p *hookedProvider) RequestTimeout() time.Duration {
	if timed, ok := p.Provider.(interface{ RequestTimeout() time.Duration }); ok {
		return timed.RequestTimeout()
	}
	return 0
}

func (h *harness) setHook(hook func(assetsync.Snapshot) assetsync.Snapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hook = hook
}

func (h *harness) setRecording(enabled bool) {
	h.engine.SetChangeRecorder(changes.NewRecorder(enabled))
}

// nativeID is the native ID of name in table.
func (h *harness) nativeID(table, name string) string {
	return familyOf(h.tables, table) + "-" + name
}

func familyOf(ds []unitspec.Descriptor, table string) string {
	for _, d := range ds {
		if d.Table == table {
			return d.Family
		}
	}
	panic("changematrix: table outside the unit: " + table)
}

// items builds the named items in every unit table; a trailing "*" marks a
// modified item.
func (h *harness) items(names ...string) []Item {
	var out []Item
	for _, d := range h.tables {
		for _, n := range names {
			base, modified := strings.CutSuffix(n, "*")
			out = append(out, Item{Table: d.Table, NativeID: h.nativeID(d.Table, base), Modified: modified})
		}
	}
	return out
}

// round queues items for the unit, runs one manual account round and
// returns the unit's run of that round.
func (h *harness) round(t *testing.T, items []Item, wantErr bool) models.AssetsSyncRun {
	t.Helper()
	h.queue(h.u, items)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	err := h.engine.RunAccount(ctx, h.env.Account.ID, "manual", &h.actor)
	if wantErr {
		require.Error(t, err)
	} else {
		require.NoError(t, err)
	}
	var run models.AssetsSyncRun
	require.NoError(t, h.env.DB.Where("cloud_account_id = ? AND parent_run_id IS NOT NULL AND resource_type = ? AND location_type = ? AND location = ?",
		h.env.Account.ID, h.u.Spec.ResourceType, h.u.Spec.LocationType, h.u.Spec.Location).Order("id DESC").First(&run).Error)
	require.NotNil(t, run.ParentRunID)
	require.Equal(t, "manual", run.Trigger)
	if !wantErr {
		require.Equal(t, "success", run.Status)
	}
	return run
}

// unitState is the unit row's fence and recording state.
type unitState struct {
	Found                                bool
	AcceptedAttempt                      *int64
	AcceptedRunID                        *uint64
	AcceptedSweepAt                      *time.Time // NULL while -infinity
	ChangeBaselineAt                     *time.Time
	ChangeBaselineRunID                  *uint64
	ChangeGapStartedAt, ChangeGapEndedAt *time.Time
}

func (h *harness) unit(t *testing.T) unitState {
	t.Helper()
	var rows []unitState
	require.NoError(t, h.env.DB.Raw(`SELECT true AS found, accepted_attempt, accepted_run_id,
  CASE WHEN isfinite(accepted_sweep_at) THEN accepted_sweep_at END AS accepted_sweep_at,
  change_baseline_at, change_baseline_run_id, change_gap_started_at, change_gap_ended_at
FROM assets_sync_units WHERE cloud_account_id = ? AND resource_type = ? AND location_type = ? AND location = ?`,
		h.env.Account.ID, h.u.Spec.ResourceType, h.u.Spec.LocationType, h.u.Spec.Location).Scan(&rows).Error)
	require.LessOrEqual(t, len(rows), 1)
	if len(rows) == 0 {
		return unitState{}
	}
	return rows[0]
}

func requireTime(t *testing.T, want time.Time, got *time.Time, msgAndArgs ...any) {
	t.Helper()
	require.NotNil(t, got, msgAndArgs...)
	require.True(t, want.Equal(*got), "want %s, got %s %v", want, *got, fmt.Sprint(msgAndArgs...))
}

func (h *harness) requireBaseline(t *testing.T, run models.AssetsSyncRun) {
	t.Helper()
	u := h.unit(t)
	requireTime(t, run.StartedAt, u.ChangeBaselineAt, "baseline at")
	require.NotNil(t, u.ChangeBaselineRunID)
	require.Equal(t, run.ID, *u.ChangeBaselineRunID)
}

// view is the unit's publish-visible state without the account-wide runs.
func (h *harness) view(t *testing.T) assetstest.State {
	t.Helper()
	s := h.env.Snapshot(t, h.u.Spec)
	s.Runs = nil
	return s
}

// assetRow reads one row of the unit table by native ID in the unit scope.
func (h *harness) assetRow(t *testing.T, env *assetstest.Env, table, nativeID string, spec unitspec.Unit) (id uint64, deletedAt *time.Time) {
	t.Helper()
	d := h.descriptor(table)
	pred, args, err := unitspec.LocationPredicate(d, env.Account.ID, spec)
	require.NoError(t, err)
	var rows []struct {
		ID        uint64
		DeletedAt *time.Time
	}
	require.NoError(t, env.DB.Raw("SELECT id, deleted_at FROM "+table+" WHERE "+pred+" AND "+d.NativeIDColumn+" = ?", append(args, nativeID)...).Scan(&rows).Error)
	require.Len(t, rows, 1, "%s %s", table, nativeID)
	return rows[0].ID, rows[0].DeletedAt
}

func (h *harness) descriptor(table string) unitspec.Descriptor {
	for _, d := range h.tables {
		if d.Table == table {
			return d
		}
	}
	panic("changematrix: table outside the unit: " + table)
}

// want is one expected change row of a run.
type want struct{ kind, table, nativeID string }

func (h *harness) wants(kind string, names ...string) []want {
	var out []want
	for _, d := range h.tables {
		for _, n := range names {
			out = append(out, want{kind, d.Table, h.nativeID(d.Table, n)})
		}
	}
	return out
}

// fieldWants is wants restricted to tables whose family has v1 fields.
func (h *harness) fieldWants(kind string, names ...string) []want {
	var out []want
	for _, w := range h.wants(kind, names...) {
		if hasFields(familyOf(h.tables, w.table)) {
			out = append(out, w)
		}
	}
	return out
}

func hasFields(family string) bool { return family == "instance" || family == "database" }

type rowKey struct{ kind, table, nativeID string }

// expect asserts that run recorded exactly wants, each with the run's
// context and its current asset row, and returns them by key.
func (h *harness) expect(t *testing.T, run models.AssetsSyncRun, wants ...want) map[rowKey]models.AssetsChange {
	t.Helper()
	rows := h.env.ChangesForRun(t, run.ID)
	tableOf := map[string]string{}
	for _, d := range h.tables {
		tableOf[d.Family] = d.Table
	}
	got := make([]string, 0, len(rows))
	out := map[rowKey]models.AssetsChange{}
	for _, r := range rows {
		table, ok := tableOf[r.Family]
		require.True(t, ok, "family %s outside the unit", r.Family)
		got = append(got, r.Kind+" "+table+" "+r.NativeID)
		out[rowKey{r.Kind, table, r.NativeID}] = r

		require.Equal(t, h.env.Account.ID, r.CloudAccountID)
		require.Equal(t, h.p.Name, r.Provider)
		require.Equal(t, changes.SourceSync, r.Source)
		require.NotNil(t, r.RunID)
		require.Equal(t, run.ID, *r.RunID, "run_id is the unit run")
		require.NotNil(t, r.RoundID)
		require.Equal(t, *run.ParentRunID, *r.RoundID, "round_id is the unit run's head")
		require.NotNil(t, r.Trigger)
		require.Equal(t, "manual", *r.Trigger)
		require.NotNil(t, r.TriggeredByUserID)
		require.Equal(t, h.actor, *r.TriggeredByUserID)
		require.True(t, run.StartedAt.Equal(r.ObservedAt), "observed_at is the sweep time")
		require.Equal(t, changes.ProjectionVersion, r.ProjectionVersion)
		require.Equal(t, run.ScopeRevision, r.ScopeRevision)
		require.Equal(t, h.u.Spec.Region, r.Region)
		id, _ := h.assetRow(t, h.env, table, r.NativeID, h.u.Spec)
		require.Equal(t, id, r.AssetRowID, "asset_row_id is the asset row")
	}
	exp := make([]string, 0, len(wants))
	for _, w := range wants {
		exp = append(exp, w.kind+" "+w.table+" "+w.nativeID)
	}
	slices.Sort(got)
	slices.Sort(exp)
	require.Equal(t, exp, got, "change rows of run %d", run.ID)
	return out
}

func (h *harness) accountChanges(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, h.env.DB.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", h.env.Account.ID).Count(&n).Error)
	return n
}

// projection is the expected v1 projection JSON of an item of table, or
// nil for a family without fields.
func (h *harness) projection(table string, modified bool) []byte {
	var p map[string]any
	switch familyOf(h.tables, table) {
	case "instance":
		addrs := []string{PrivateIP}
		if modified {
			addrs = append(addrs, PublicIPModified)
		}
		p = map[string]any{"status": Status(modified), "addresses": addrs}
	case "database":
		p = map[string]any{"publicly_accessible": PubliclyAccessible(modified), "engine_version": EngineVersion(modified)}
	default:
		return nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return b
}

func requireJSON(t *testing.T, want []byte, got datatypes.JSON, field string) {
	t.Helper()
	if want == nil {
		require.Empty(t, got, "%s is NULL", field)
		return
	}
	require.JSONEq(t, string(want), string(got), field)
}

func changedFields(family string) []string {
	switch family {
	case "instance":
		return []string{"addresses", "status"}
	case "database":
		return []string{"engine_version", "publicly_accessible"}
	}
	return nil
}

// requireStoredDBError asserts the run failed with the safe database error.
func requireStoredDBError(t *testing.T, run models.AssetsSyncRun) {
	t.Helper()
	require.Equal(t, "failed", run.Status)
	require.EqualValues(t, apperr.CodeDBError, run.ErrorCode)
	require.Equal(t, "asset persistence failed", run.Error)
}

func (h *harness) inconsistentLogs() []assetstest.LogRecord {
	var out []assetstest.LogRecord
	for _, r := range h.logs() {
		if r.Message == "assets.sync.changes.inconsistent" {
			out = append(out, r)
		}
	}
	return out
}

// lifecycle: baseline, then updated/first_seen/missing_sweep, then
// reappeared bound to the exit, then an identical round.
func lifecycle(t *testing.T, h *harness) {
	r1 := h.round(t, h.items("a", "b", "c"), false)
	h.expect(t, r1)
	h.requireBaseline(t, r1)

	r2 := h.round(t, h.items("a*", "c", "d"), false)
	wants := append(h.fieldWants(changes.KindUpdated, "a"), h.wants(changes.KindFirstSeen, "d")...)
	wants = append(wants, h.wants(changes.KindMissingSweep, "b")...)
	rows := h.expect(t, r2, wants...)
	t.Run("updated", func(t *testing.T) {
		skipIfException(t, h.p.Name, h.u.Spec.ResourceType, PartLifecycleUpdated)
		for _, d := range h.tables {
			r := rows[rowKey{changes.KindUpdated, d.Table, h.nativeID(d.Table, "a")}]
			require.Equal(t, changedFields(d.Family), []string(r.ChangedFields))
			requireJSON(t, h.projection(d.Table, false), r.Before, "before")
			requireJSON(t, h.projection(d.Table, true), r.After, "after")
			requireTime(t, r1.StartedAt, r.PreviousObservedAt, "updated previous_observed_at")
			require.Equal(t, changes.EvidenceSweep, r.Evidence)
			require.Nil(t, r.AssetDeletedAt)
		}
	})
	exits := map[string]time.Time{}
	for _, d := range h.tables {
		first := rows[rowKey{changes.KindFirstSeen, d.Table, h.nativeID(d.Table, "d")}]
		require.Empty(t, first.Before)
		requireJSON(t, h.projection(d.Table, false), first.After, "first_seen after")
		require.Nil(t, first.PreviousObservedAt)
		require.Empty(t, first.ChangedFields)

		missing := rows[rowKey{changes.KindMissingSweep, d.Table, h.nativeID(d.Table, "b")}]
		_, deletedAt := h.assetRow(t, h.env, d.Table, h.nativeID(d.Table, "b"), h.u.Spec)
		require.NotNil(t, deletedAt)
		requireTime(t, *deletedAt, missing.AssetDeletedAt, "missing_sweep asset_deleted_at")
		requireTime(t, r1.StartedAt, missing.PreviousObservedAt, "missing_sweep previous_observed_at")
		requireJSON(t, h.projection(d.Table, false), missing.Before, "missing_sweep before")
		require.Empty(t, missing.After)
		require.Equal(t, changes.EvidenceSweep, missing.Evidence)
		exits[d.Table] = missing.ObservedAt
	}

	r3 := h.round(t, h.items("a*", "b", "c", "d"), false)
	rows = h.expect(t, r3, h.wants(changes.KindReappeared, "b")...)
	for _, d := range h.tables {
		r := rows[rowKey{changes.KindReappeared, d.Table, h.nativeID(d.Table, "b")}]
		requireTime(t, exits[d.Table], r.PreviousObservedAt, "reappeared bound to round 2's exit")
		requireTime(t, r2.StartedAt, r.PreviousObservedAt)
		require.Equal(t, changes.EvidenceSweep, r.Evidence)
		require.Empty(t, r.Before)
		requireJSON(t, h.projection(d.Table, false), r.After, "reappeared after")
		require.Nil(t, r.AssetDeletedAt)
	}

	before := h.accountChanges(t)
	r4 := h.round(t, h.items("a*", "b", "c", "d"), false)
	h.expect(t, r4)
	require.Equal(t, before, h.accountChanges(t))
}

// zeroDiff: an identical round writes nothing and still advances the fence.
func zeroDiff(t *testing.T, h *harness) {
	r1 := h.round(t, h.items("a", "b"), false)
	h.expect(t, r1)
	r2 := h.round(t, h.items("a", "b"), false)
	h.expect(t, r2)
	require.Zero(t, h.accountChanges(t))
	u := h.unit(t)
	require.NotNil(t, u.AcceptedAttempt)
	require.NotNil(t, r2.Attempt)
	require.Equal(t, *r2.Attempt, *u.AcceptedAttempt, "accepted_attempt advanced")
	requireTime(t, r2.StartedAt, u.AcceptedSweepAt, "accepted_sweep_at advanced")
	require.NotNil(t, u.AcceptedRunID)
	require.Equal(t, r2.ID, *u.AcceptedRunID)
	h.requireBaseline(t, r1)
}

// emptyFirstSuccess: an empty first round is a baseline; the next new ID is
// first_seen.
func emptyFirstSuccess(t *testing.T, h *harness) {
	r1 := h.round(t, nil, false)
	require.Zero(t, r1.ItemsSeen)
	h.expect(t, r1)
	h.requireBaseline(t, r1)

	first := h.tables[0].Table
	r2 := h.round(t, []Item{{Table: first, NativeID: h.nativeID(first, "n")}}, false)
	h.expect(t, r2, want{changes.KindFirstSeen, first, h.nativeID(first, "n")})
	h.requireBaseline(t, r1)
}

// failedFirstPublishRetry: a first publish whose change insert fails rolls
// back the baseline; the retry is the baseline.
func failedFirstPublishRetry(t *testing.T, h *harness) {
	// A tombstone makes the baseline publish write a reappeared row, so the
	// injected insert failure fires; "n" is new and must stay silent.
	for _, d := range h.tables {
		deleted := time.Now().Add(-time.Hour)
		h.env.Seed(t, assetstest.Row{Table: d.Table, NativeID: h.nativeID(d.Table, "t"), Region: h.u.Spec.Region, Zone: h.u.Spec.Zone, DeletedAt: &deleted})
	}
	items := h.items("t", "n")
	t.Run("first_publish_fails", func(t *testing.T) {
		assetstest.FailChangeInserts(t, h.env.DB, 0)
		before := h.view(t)
		r1 := h.round(t, items, true)
		requireStoredDBError(t, r1)
		require.Equal(t, before, h.view(t), "the failed publish rolled back")
		u := h.unit(t)
		require.Nil(t, u.ChangeBaselineAt)
		require.Nil(t, u.ChangeBaselineRunID)
		require.Empty(t, h.env.ChangesForRun(t, r1.ID))
		require.Empty(t, h.inconsistentLogs())
	})
	r2 := h.round(t, items, false)
	h.requireBaseline(t, r2)
	h.expect(t, r2, h.wants(changes.KindReappeared, "t")...)
}

// reactivationIDs: tombstones at the table's highest ID and at an explicit
// high ID reappear; a neighbour tombstone with the same native ID does not.
func reactivationIDs(t *testing.T, h *harness) {
	r1 := h.round(t, h.items("a"), false)
	h.expect(t, r1)

	neighbourEnv, neighbourSpec := h.neighbour(t)
	deleted := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	type tomb struct{ explicit, highest, neighbour uint64 }
	tombs := map[string]tomb{}
	for _, d := range h.tables {
		var tb tomb
		tb.explicit = h.env.Seed(t, assetstest.Row{Table: d.Table, ID: 10_000_000, NativeID: h.nativeID(d.Table, "x"), Region: h.u.Spec.Region, Zone: h.u.Spec.Zone, DeletedAt: &deleted})[0].ID
		require.EqualValues(t, 10_000_000, tb.explicit)
		tb.neighbour = neighbourEnv.Seed(t, assetstest.Row{Table: d.Table, NativeID: h.nativeID(d.Table, "h"), Region: neighbourSpec.Region, Zone: neighbourSpec.Zone, DeletedAt: &deleted})[0].ID
		tb.highest = h.env.Seed(t, assetstest.Row{Table: d.Table, NativeID: h.nativeID(d.Table, "h"), Region: h.u.Spec.Region, Zone: h.u.Spec.Zone, DeletedAt: &deleted})[0].ID
		var maxID uint64
		require.NoError(t, h.env.DB.Raw("SELECT max(id) FROM "+d.Table).Scan(&maxID).Error)
		require.Equal(t, maxID, tb.highest, "the in-scope tombstone holds the table's highest ID")
		tombs[d.Table] = tb
	}

	r2 := h.round(t, h.items("a", "x", "h"), false)
	rows := h.expect(t, r2, h.wants(changes.KindReappeared, "x", "h")...)
	for _, r := range rows {
		require.Nil(t, r.PreviousObservedAt, "no exit record binds a seeded tombstone")
		require.Equal(t, changes.EvidenceSweep, r.Evidence)
	}
	for _, d := range h.tables {
		tb := tombs[d.Table]
		require.Equal(t, tb.explicit, rows[rowKey{changes.KindReappeared, d.Table, h.nativeID(d.Table, "x")}].AssetRowID)
		require.Equal(t, tb.highest, rows[rowKey{changes.KindReappeared, d.Table, h.nativeID(d.Table, "h")}].AssetRowID)
		id, stillDeleted := h.assetRow(t, neighbourEnv, d.Table, h.nativeID(d.Table, "h"), neighbourSpec)
		require.Equal(t, tb.neighbour, id)
		require.NotNil(t, stillDeleted, "the neighbour tombstone is untouched")
		require.True(t, deleted.Equal(*stillDeleted))
		var recorded int64
		require.NoError(t, h.env.DB.Model(&models.AssetsChange{}).Where("provider = ? AND family = ? AND asset_row_id = ?", h.p.Name, d.Family, tb.neighbour).Count(&recorded).Error)
		require.Zero(t, recorded, "nothing recorded for the neighbour row")
	}
	if neighbourEnv != h.env {
		var recorded int64
		require.NoError(t, h.env.DB.Model(&models.AssetsChange{}).Where("cloud_account_id = ?", neighbourEnv.Account.ID).Count(&recorded).Error)
		require.Zero(t, recorded)
	}
}

// neighbour returns where a neighbour row of the unit lives: the sibling
// location on this account, or another account for a global unit.
func (h *harness) neighbour(t *testing.T) (*assetstest.Env, unitspec.Unit) {
	t.Helper()
	spec := h.u.Spec
	switch spec.LocationType {
	case "global":
		return &assetstest.Env{DB: h.env.DB, Runs: h.env.Runs, Account: newAccount(t, h.env)}, spec
	case "zone":
		require.NotEmpty(t, h.u.SiblingZone)
		spec.Location, spec.Zone = h.u.SiblingZone, h.u.SiblingZone
	default:
		require.NotEmpty(t, h.u.SiblingRegion)
		spec.Location, spec.Region = h.u.SiblingRegion, h.u.SiblingRegion
	}
	require.NoError(t, unitspec.Validate(spec))
	return h.env, spec
}

// gapRecovery: a disabled round records nothing and opens a gap; the next
// enabled round closes it, binds no reappearance and records no first_seen.
func gapRecovery(t *testing.T, h *harness) {
	r1 := h.round(t, h.items("a", "b"), false)
	h.expect(t, r1)
	r2 := h.round(t, h.items("a"), false)
	h.expect(t, r2, h.wants(changes.KindMissingSweep, "b")...)

	h.setRecording(false)
	r3 := h.round(t, nil, false)
	h.expect(t, r3)
	u := h.unit(t)
	requireTime(t, r3.StartedAt, u.ChangeGapStartedAt, "gap start")
	require.Nil(t, u.ChangeGapEndedAt)
	_, aDeleted := h.assetRow(t, h.env, h.tables[0].Table, h.nativeID(h.tables[0].Table, "a"), h.u.Spec)
	require.NotNil(t, aDeleted, "the disabled round still published")

	h.setRecording(true)
	r4 := h.round(t, h.items("a", "b", "n"), false)
	rows := h.expect(t, r4, h.wants(changes.KindReappeared, "a", "b")...)
	for _, r := range rows {
		require.Nil(t, r.PreviousObservedAt, "the recovery publish rejects every pre-gap exit")
		require.Equal(t, changes.EvidenceSweep, r.Evidence)
	}
	u = h.unit(t)
	requireTime(t, r4.StartedAt, u.ChangeGapEndedAt, "gap end")
	require.Nil(t, u.ChangeGapStartedAt)
	h.requireBaseline(t, r1)
}

// afterGapEnd: after a recovery, an exit observed before the gap end binds
// nothing and one observed after it binds.
func afterGapEnd(t *testing.T, h *harness) {
	h.round(t, h.items("a", "b"), false)
	r2 := h.round(t, h.items("a"), false)
	h.expect(t, r2, h.wants(changes.KindMissingSweep, "b")...)
	h.setRecording(false)
	h.round(t, h.items("a"), false)
	h.setRecording(true)
	r4 := h.round(t, h.items("a"), false)
	h.expect(t, r4)
	u := h.unit(t)
	requireTime(t, r4.StartedAt, u.ChangeGapEndedAt, "gap end")
	r5 := h.round(t, nil, false)
	h.expect(t, r5, h.wants(changes.KindMissingSweep, "a")...)

	r6 := h.round(t, h.items("a", "b"), false)
	rows := h.expect(t, r6, h.wants(changes.KindReappeared, "a", "b")...)
	for _, d := range h.tables {
		a := rows[rowKey{changes.KindReappeared, d.Table, h.nativeID(d.Table, "a")}]
		requireTime(t, r5.StartedAt, a.PreviousObservedAt, "an exit after the gap end binds")
		require.Equal(t, changes.EvidenceSweep, a.Evidence)
		b := rows[rowKey{changes.KindReappeared, d.Table, h.nativeID(d.Table, "b")}]
		require.Nil(t, b.PreviousObservedAt, "an exit before the gap end binds nothing")
		require.Equal(t, changes.EvidenceSweep, b.Evidence)
	}
}

// requireRolledBack runs one failing round and asserts the unit state is
// unchanged, the run stored 10002 and exactly one inconsistency log with
// counts only.
func (h *harness) requireRolledBack(t *testing.T, items []Item, postLive, seen, missing, softDeleted int64) {
	t.Helper()
	before := h.view(t)
	run := h.round(t, items, true)
	requireStoredDBError(t, run)
	require.Equal(t, before, h.view(t), "the inconsistent publish rolled back")
	logs := h.inconsistentLogs()
	require.Len(t, logs, 1)
	require.Equal(t, map[string]any{"run_id": run.ID, "post_live": postLive, "seen": seen, "missing": missing, "soft_deleted": softDeleted}, logs[0].Attrs)
}

// softDeletedFalsified: a snapshot whose SoftDeleted is off by one rolls
// back.
func softDeletedFalsified(t *testing.T, h *harness) {
	h.round(t, h.items("a", "b"), false)
	h.setHook(func(s assetsync.Snapshot) assetsync.Snapshot {
		inner := s.Publish
		s.Publish = func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
			stats, err := inner(ctx, tx)
			stats.SoftDeleted++
			return stats, err
		}
		return s
	})
	n := int64(len(h.tables))
	h.requireRolledBack(t, h.items("a"), n, n, n, n+1)
}

// preliveKeyRemoved: a pre-live row physically deleted inside the publish,
// with the publisher's own (plausible) counts, rolls back.
func preliveKeyRemoved(t *testing.T, h *harness) {
	h.round(t, h.items("a", "b"), false)
	victim := h.tables[0].Table
	victimID, _ := h.assetRow(t, h.env, victim, h.nativeID(victim, "b"), h.u.Spec)
	h.setHook(func(s assetsync.Snapshot) assetsync.Snapshot {
		inner := s.Publish
		s.Publish = func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
			stats, err := inner(ctx, tx)
			if err != nil {
				return stats, err
			}
			res := tx.WithContext(ctx).Exec("DELETE FROM "+victim+" WHERE id = ?", victimID)
			if res.Error == nil && res.RowsAffected != 1 {
				return stats, errors.New("changematrix: victim row not deleted")
			}
			return stats, res.Error
		}
		return s
	})
	n := int64(len(h.tables))
	h.requireRolledBack(t, h.items("a"), n, n, n-1, n)
}

// networkIDCollision: a VPC and a subnet with the same numeric ID both go
// through a lifecycle as separate rows; the combined network counts pass
// reconciliation.
func networkIDCollision(t *testing.T, h *harness) {
	require.Len(t, h.tables, 2, "a network unit publishes two tables")
	const sharedID = 7_000_000
	for _, d := range h.tables {
		row := h.env.Seed(t, assetstest.Row{Table: d.Table, ID: sharedID, NativeID: h.nativeID(d.Table, "x"), Region: h.u.Spec.Region, Zone: h.u.Spec.Zone})[0]
		require.EqualValues(t, sharedID, row.ID)
	}
	r1 := h.round(t, h.items("x", "y"), false)
	h.expect(t, r1)
	require.EqualValues(t, 4, r1.ItemsSeen, "Seen = vpcs + subnets")

	// Both tombstones get the same deleted_at (the transaction's now(), as a
	// DB-clock publisher writes it), so only the family tells the two exits
	// apart when the reappearances are paired.
	h.setHook(func(s assetsync.Snapshot) assetsync.Snapshot {
		inner := s.Publish
		s.Publish = func(ctx context.Context, tx *gorm.DB) (assetsync.Stats, error) {
			stats, err := inner(ctx, tx)
			for _, d := range h.tables {
				if err != nil {
					break
				}
				res := tx.WithContext(ctx).Exec("UPDATE "+d.Table+" SET deleted_at = now() WHERE id = ? AND deleted_at IS NOT NULL", sharedID)
				if err = res.Error; err == nil && res.RowsAffected != 1 {
					err = errors.New("changematrix: shared-ID tombstone missing")
				}
			}
			return stats, err
		}
		return s
	})
	r2 := h.round(t, h.items("y"), false)
	h.setHook(nil)
	rows := h.expect(t, r2, h.wants(changes.KindMissingSweep, "x")...)
	require.Len(t, rows, 2)
	var tombstoned []time.Time
	for _, r := range rows {
		require.NotNil(t, r.AssetDeletedAt)
		tombstoned = append(tombstoned, *r.AssetDeletedAt)
	}
	require.True(t, tombstoned[0].Equal(tombstoned[1]), "both exits carry the same tombstone time")
	require.EqualValues(t, 2, r2.ItemsSeen)
	require.EqualValues(t, 2, r2.ItemsSoftDeleted, "SoftDeleted = vpcDeleted + subnetDeleted")
	families := map[string]bool{}
	for _, r := range rows {
		require.EqualValues(t, sharedID, r.AssetRowID)
		families[r.Family] = true
	}
	require.Len(t, families, 2, "one row per family")

	r3 := h.round(t, h.items("x", "y"), false)
	rows = h.expect(t, r3, h.wants(changes.KindReappeared, "x")...)
	require.EqualValues(t, 4, r3.ItemsSeen)
	for _, r := range rows {
		require.EqualValues(t, sharedID, r.AssetRowID)
		requireTime(t, r2.StartedAt, r.PreviousObservedAt, "each family binds its own exit")
	}
}
