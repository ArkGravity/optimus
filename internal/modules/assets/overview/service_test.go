package overview

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/sync/runs"
)

var testAsOf = time.Date(2026, 12, 31, 9, 30, 0, 123456000, time.UTC)

// call is one recorded dependency call: the method, the transaction, the
// as_of (zero for methods without one) and the provider.
type call struct {
	method   string
	tx       *gorm.DB
	asOf     time.Time
	provider string
}

// fakeDeps records every dependency call and returns the configured values.
type fakeDeps struct {
	tx       *gorm.DB
	readTx   int
	calls    []call
	counts   []query.FamilyRegionCount
	accounts int64
	summary  *runs.RoundSummary
	recent   history.RecentChanges
	facts    history.HistoryFacts
	codes    []history.CallerCodes
}

func newFakeDeps() *fakeDeps {
	return &fakeDeps{
		tx:      &gorm.DB{},
		counts:  []query.FamilyRegionCount{},
		summary: &runs.RoundSummary{Accounts: 5, Complete: 5},
		recent:  history.RecentChanges{WindowHours: 24, ByKind: map[string]int64{}, Items: []history.ChangeItem{}},
	}
}

func (f *fakeDeps) record(method string, tx *gorm.DB, asOf time.Time, provider string) {
	f.calls = append(f.calls, call{method: method, tx: tx, asOf: asOf, provider: provider})
}

func (f *fakeDeps) ReadTx(_ context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error {
	f.readTx++
	return fn(f.tx, testAsOf)
}

func (f *fakeDeps) OverviewCountsTx(_ context.Context, tx *gorm.DB, _ scope.Grants, provider string) ([]query.FamilyRegionCount, error) {
	f.record("counts", tx, time.Time{}, provider)
	return f.counts, nil
}

func (f *fakeDeps) OverviewFamilyCountsTx(_ context.Context, tx *gorm.DB, _ scope.Grants, family, provider string) ([]query.FamilyRegionCount, error) {
	f.record("family:"+family, tx, time.Time{}, provider)
	return nil, nil
}

func (f *fakeDeps) ReadAccountsTx(_ context.Context, tx *gorm.DB, _ scope.Grants, provider string) (int64, error) {
	f.record("accounts", tx, time.Time{}, provider)
	return f.accounts, nil
}

func (f *fakeDeps) RoundSummaryTx(_ context.Context, tx *gorm.DB, _ scope.Grants, asOf time.Time, provider string) (*runs.RoundSummary, error) {
	f.record("rounds", tx, asOf, provider)
	s := *f.summary
	s.AsOf = asOf
	return &s, nil
}

func (f *fakeDeps) RecentTx(_ context.Context, tx *gorm.DB, _ scope.Grants, codes history.CallerCodes, asOf time.Time, provider string) (history.RecentChanges, error) {
	f.record("recent", tx, asOf, provider)
	f.codes = append(f.codes, codes)
	return f.recent, nil
}

func (f *fakeDeps) FactsTx(_ context.Context, tx *gorm.DB, cfg history.FactsConfig, asOf time.Time) (history.HistoryFacts, error) {
	f.record("facts", tx, asOf, "")
	facts := f.facts
	facts.RecordingEnabled, facts.RetentionDays = cfg.RecordingEnabled, cfg.RetentionDays
	return facts, nil
}

func (f *fakeDeps) service() *Service {
	return NewService(Deps{Snapshot: f, Counts: f, Accounts: f, Rounds: f, History: f, Facts: history.FactsConfig{RecordingEnabled: true, RetentionDays: 180}})
}

func (f *fakeDeps) methods() []string {
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.method
	}
	return out
}

var (
	allFamilies = []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	bothCodes   = history.CallerCodes{SyncRead: true, ResourceRead: true}
)

func wholeGrants(ids ...uint64) scope.Grants {
	var g scope.Grants
	for i, id := range ids {
		g.Read = append(g.Read, scope.ReadGrant{PolicyID: uint64(i + 1), AccountID: id, Families: allFamilies})
	}
	return g
}

func ptr[T any](v T) *T { return &v }

func TestToTiles(t *testing.T) {
	rows := []query.FamilyRegionCount{
		{Family: "instance", Provider: "aws", Region: "eu-west-1", Live: 3, Unknown: 1, Untagged: 2},
		{Family: "instance", Provider: "aws", Region: "us-east-1", Live: 4, Unknown: 2, Untagged: 0},
		{Family: "instance", Provider: "gcp", Region: "us-central1", Live: 2},
		{Family: "vpc", Provider: "aws", Region: "eu-west-1", Live: 1},
		// GCP networks and firewalls are global and carry no tags; the
		// projection reports every row as unobserved.
		{Family: "vpc", Provider: "gcp", Region: "", Live: 4, Unknown: 4},
		{Family: "firewall", Provider: "gcp", Region: "", Live: 5, Unknown: 5},
	}
	counts, gaps := toTiles(rows)
	require.Equal(t, []CountRow{
		{Family: "instance", Provider: "aws", Region: "eu-west-1", Live: 3},
		{Family: "instance", Provider: "aws", Region: "us-east-1", Live: 4},
		{Family: "instance", Provider: "gcp", Region: "us-central1", Live: 2},
		{Family: "vpc", Provider: "aws", Region: "eu-west-1", Live: 1},
		{Family: "vpc", Provider: "gcp", Region: "", Live: 4},
		{Family: "firewall", Provider: "gcp", Region: "", Live: 5},
	}, counts)
	require.Equal(t, []TagGapRow{
		// Two regions of one pair sum into one gap row.
		{Family: "instance", Provider: "aws", Capability: "supported", Live: 7, Unknown: ptr(int64(3)), Untagged: ptr(int64(2))},
		// Supported pairs keep zeros.
		{Family: "instance", Provider: "gcp", Capability: "supported", Live: 2, Unknown: ptr(int64(0)), Untagged: ptr(int64(0))},
		{Family: "vpc", Provider: "aws", Capability: "supported", Live: 1, Unknown: ptr(int64(0)), Untagged: ptr(int64(0))},
		// Not-applicable pairs carry only live.
		{Family: "vpc", Provider: "gcp", Capability: "not_applicable", Live: 4},
		{Family: "firewall", Provider: "gcp", Capability: "not_applicable", Live: 5},
	}, gaps)

	raw, err := json.Marshal(gaps)
	require.NoError(t, err)
	var decoded []map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	for _, row := range decoded {
		if row["capability"] == "supported" {
			require.Contains(t, row, "unknown")
			require.Contains(t, row, "untagged")
			continue
		}
		require.NotContains(t, row, "unknown", "%v", row)
		require.NotContains(t, row, "untagged", "%v", row)
	}

	// Zero rows give empty arrays, never null, in inline mode.
	counts, gaps = toTiles(nil)
	require.NotNil(t, counts)
	require.NotNil(t, gaps)
	f := newFakeDeps()
	resp, err := f.service().Get(scope.WithGrants(context.Background(), scope.Grants{}), Query{}, history.CallerCodes{ResourceRead: true})
	require.NoError(t, err)
	raw, err = json.Marshal(resp)
	require.NoError(t, err)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &body))
	require.JSONEq(t, `[]`, string(body["counts"]))
	require.JSONEq(t, `[]`, string(body["tag_gaps"]))
	require.JSONEq(t, `"inline"`, string(body["counts_mode"]))
	require.JSONEq(t, `null`, string(body["sync"]))
}

func TestSyncTileGate(t *testing.T) {
	ctx := scope.WithGrants(context.Background(), wholeGrants(7))
	t.Run("resource read only", func(t *testing.T) {
		f := newFakeDeps()
		resp, err := f.service().Get(ctx, Query{}, history.CallerCodes{ResourceRead: true})
		require.NoError(t, err)
		require.Nil(t, resp.Sync)
		require.NotContains(t, f.methods(), "rounds")
	})
	t.Run("both codes, zero whole-read accounts", func(t *testing.T) {
		f := newFakeDeps()
		f.summary = &runs.RoundSummary{}
		resp, err := f.service().Get(ctx, Query{}, bothCodes)
		require.NoError(t, err)
		require.Equal(t, &SyncTile{WholeAccountAccounts: 0, Summary: nil}, resp.Sync)
	})
	t.Run("both codes, no whole-account predicate", func(t *testing.T) {
		f := newFakeDeps()
		split := scope.Grants{Read: []scope.ReadGrant{
			{PolicyID: 1, AccountID: 7, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
			{PolicyID: 2, AccountID: 7, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyDatabase}},
		}}
		resp, err := f.service().Get(scope.WithGrants(context.Background(), split), Query{}, bothCodes)
		require.NoError(t, err)
		require.Equal(t, &SyncTile{WholeAccountAccounts: 0, Summary: nil}, resp.Sync)
		require.NotContains(t, f.methods(), "rounds")
	})
	t.Run("both codes, five accounts", func(t *testing.T) {
		f := newFakeDeps()
		resp, err := f.service().Get(ctx, Query{}, bothCodes)
		require.NoError(t, err)
		require.NotNil(t, resp.Sync)
		require.EqualValues(t, 5, resp.Sync.WholeAccountAccounts)
		require.Equal(t, &runs.RoundSummary{AsOf: testAsOf, Accounts: 5, Complete: 5}, resp.Sync.Summary)
	})
}

func TestOverviewProviderParam(t *testing.T) {
	ctx := scope.WithGrants(context.Background(), wholeGrants(7))
	f := newFakeDeps()
	_, err := f.service().Get(ctx, Query{}, bothCodes)
	require.NoError(t, err)
	for _, c := range f.calls {
		require.Empty(t, c.provider, "an absent provider covers every provider: %s", c.method)
	}

	for _, bad := range []string{"", "azure", "AWS"} {
		f := newFakeDeps()
		_, err := f.service().Get(ctx, Query{Provider: ptr(bad)}, bothCodes)
		be, ok := apperr.AsBiz(err)
		require.True(t, ok, "%q: %v", bad, err)
		require.Equal(t, apperr.CodeValidation, be.Code, bad)
		require.Zero(t, f.readTx, "%q is refused before the transaction opens", bad)
		require.Empty(t, f.calls, bad)
	}

	for _, p := range []string{"aws", "aliyun", "gcp"} {
		f := newFakeDeps()
		_, err := f.service().Get(ctx, Query{Provider: ptr(p)}, bothCodes)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"accounts", "counts", "rounds", "recent", "facts"}, f.methods(), p)
		for _, c := range f.calls {
			if c.method == "facts" {
				continue // facts take no provider
			}
			require.Equal(t, p, c.provider, "%s narrows %s", p, c.method)
		}
	}
}

func TestOverviewSameTxAndInstant(t *testing.T) {
	split := scope.Grants{Read: []scope.ReadGrant{
		{PolicyID: 1, AccountID: 7, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
		{PolicyID: 2, AccountID: 7, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyDatabase}},
	}}
	actionOnly := scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 3, AllAccounts: true, Action: scope.ActionManage}}}
	cases := []struct {
		name   string
		g      scope.Grants
		codes  history.CallerCodes
		rounds bool
	}{
		{"zero grants, both codes", scope.Grants{}, bothCodes, false},
		{"action only, both codes", actionOnly, bothCodes, false},
		{"split grants, both codes", split, bothCodes, false},
		{"whole account, resource only", wholeGrants(7), history.CallerCodes{ResourceRead: true}, false},
		{"whole account, both codes", wholeGrants(7), bothCodes, true},
		{"system, both codes", scope.System(), bothCodes, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeDeps()
			resp, err := f.service().Get(scope.WithGrants(context.Background(), c.g), Query{}, c.codes)
			require.NoError(t, err)
			require.Equal(t, 1, f.readTx)
			want := []string{"accounts", "counts", "recent", "facts"}
			if c.rounds {
				want = []string{"accounts", "counts", "rounds", "recent", "facts"}
			}
			require.Equal(t, want, f.methods(), "zero-grant branches still run on the snapshot")
			for _, call := range f.calls {
				require.Same(t, f.tx, call.tx, "%s receives the transaction ReadTx yielded", call.method)
				switch call.method {
				case "rounds", "recent", "facts":
					require.True(t, testAsOf.Equal(call.asOf), "%s receives the snapshot as_of", call.method)
				}
			}
			require.Equal(t, []history.CallerCodes{c.codes}, f.codes, "recent changes get the caller's codes")
			require.Equal(t, history.Instant(testAsOf), resp.AsOf)
			require.Equal(t, "inline", resp.CountsMode)
			require.True(t, resp.History.RecordingEnabled)
			require.Equal(t, 180, resp.History.RetentionDays)
		})
	}
}
