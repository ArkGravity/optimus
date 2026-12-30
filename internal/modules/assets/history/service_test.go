package history

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// fakeReader is the injectable reader seam: it records every call and
// returns the configured page, timeline, facts and errors.
type fakeReader struct {
	asOf      time.Time
	page      ChangePage
	timeline  TimelinePage
	facts     HistoryFacts
	listErr   error
	timeErr   error
	readTx    int
	filters   []ListFilter
	codes     []CallerCodes
	grants    []scope.Grants
	keys      []string
	factCalls int
}

func (f *fakeReader) ReadTx(_ context.Context, fn func(tx *gorm.DB, asOf time.Time) error) error {
	f.readTx++
	return fn(nil, f.asOf)
}

func (f *fakeReader) ListChangesTx(_ context.Context, _ *gorm.DB, g scope.Grants, _ time.Time, lf ListFilter) (ChangePage, error) {
	f.filters = append(f.filters, lf)
	f.grants = append(f.grants, g)
	return f.page, f.listErr
}

func (f *fakeReader) TimelineTx(_ context.Context, _ *gorm.DB, g scope.Grants, codes CallerCodes, _ time.Time, family, key string, _ TimelineParams) (TimelinePage, error) {
	f.codes = append(f.codes, codes)
	f.grants = append(f.grants, g)
	f.keys = append(f.keys, family+"/"+key)
	return f.timeline, f.timeErr
}

func (f *fakeReader) FactsTx(_ context.Context, _ *gorm.DB, cfg FactsConfig, _ time.Time) (HistoryFacts, error) {
	f.factCalls++
	facts := f.facts
	facts.RecordingEnabled, facts.RetentionDays = cfg.RecordingEnabled, cfg.RetentionDays
	return facts, nil
}

var testAsOf = time.Date(2026, 12, 30, 10, 0, 0, 123456000, time.UTC)

func ptrTo[T any](v T) *T { return &v }

func syncRow(id, accountID uint64, provider, family string) ChangeRow {
	return ChangeRow{
		ID: id, CloudAccountID: accountID, Provider: provider, Family: family, AssetRowID: 42, NativeID: "n-1",
		Region: "eu-west-1", Kind: "updated", Evidence: "sweep", Source: "sync",
		ChangedFields: models.StringArray{"status"}, Before: datatypes.JSON(`{"status":"running"}`), After: datatypes.JSON(`{"status":"stopped"}`),
		ProjectionVersion: 1, ObservedAt: testAsOf.Add(-time.Hour), RunID: ptrTo(uint64(991)), RoundID: ptrTo(uint64(990)), Trigger: ptrTo("cron"),
		Name: "web-1", CloudAccountName: "prod",
	}
}

func wholeAccount(ids ...uint64) scope.Grants {
	var g scope.Grants
	for i, id := range ids {
		g.Read = append(g.Read, scope.ReadGrant{PolicyID: uint64(i + 1), AccountID: id,
			Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}})
	}
	return g
}

func TestToItemsSyncGate(t *testing.T) {
	sync7 := syncRow(1, 7, "aws", "instance")
	scopeExit := syncRow(2, 7, "aws", "firewall")
	scopeExit.Kind, scopeExit.Source, scopeExit.Evidence = "scope_removed", "scope_change", "local_scope"
	accountExit := syncRow(3, 7, "aws", "vpc")
	accountExit.Kind, accountExit.Source, accountExit.Evidence = "account_deleted", "account_delete", "local_scope"
	gcpInstance := syncRow(4, 9, "gcp", "instance")
	gcpInstance.Region = "europe-west1"
	rows := []ChangeRow{sync7, scopeExit, accountExit, gcpInstance}
	both := CallerCodes{SyncRead: true, ResourceRead: true}
	regional := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 1, AccountID: 7,
		Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall}, Regions: []string{"eu-west-1"}}}}

	cases := []struct {
		name  string
		g     scope.Grants
		codes CallerCodes
		want  []bool // sync present per row
	}{
		{"whole account with both codes", wholeAccount(7, 9), both, []bool{true, false, false, true}},
		{"resource read only", wholeAccount(7, 9), CallerCodes{ResourceRead: true}, []bool{false, false, false, false}},
		{"sync read only", wholeAccount(7, 9), CallerCodes{SyncRead: true}, []bool{false, false, false, false}},
		{"regional grant", regional, both, []bool{false, false, false, false}},
		{"whole account on the other account only", wholeAccount(9), both, []bool{false, false, false, true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items := toItems(rows, tc.g, tc.codes)
			require.Len(t, items, len(rows))
			for i, item := range items {
				require.Equal(t, tc.want[i], item.Sync != nil, "row %d", rows[i].ID)
			}
		})
	}
	items := toItems(rows[:1], wholeAccount(7), both)
	require.Equal(t, &SyncRef{Trigger: "cron", RunID: 991, RoundID: 990}, items[0].Sync)
	require.Equal(t, "aws:instance:42", items[0].AssetKey)
	require.Equal(t, "web-1", items[0].Name)
	require.Equal(t, "prod", items[0].CloudAccountName)

	// A sync row missing its run reference never claims sync metadata.
	broken := syncRow(5, 7, "aws", "instance")
	broken.RunID = nil
	require.Nil(t, toItems([]ChangeRow{broken}, wholeAccount(7), both)[0].Sync)
}

func TestServicePageCursorsFromBoundaryRows(t *testing.T) {
	first, last := syncRow(9, 7, "aws", "instance"), syncRow(4, 7, "aws", "instance")
	last.ObservedAt = first.ObservedAt.Add(-time.Second)
	firstTuple := Cursor{ObservedAt: first.ObservedAt, ID: 9}
	lastTuple := Cursor{ObservedAt: last.ObservedAt, ID: 4}
	seek := Cursor{ObservedAt: testAsOf.Add(-time.Minute), ID: 77}
	cases := []struct {
		name         string
		page         ChangePage
		older, newer *string
	}{
		{"both flags", ChangePage{Rows: []ChangeRow{first, last}, HasOlder: true, HasNewer: true, Seek: &seek},
			ptrTo(EncodeCursor(lastTuple)), ptrTo(EncodeCursor(firstTuple))},
		{"older only", ChangePage{Rows: []ChangeRow{first, last}, HasOlder: true}, ptrTo(EncodeCursor(lastTuple)), nil},
		{"newer only", ChangePage{Rows: []ChangeRow{first, last}, HasNewer: true, Seek: &seek}, nil, ptrTo(EncodeCursor(firstTuple))},
		{"no flags", ChangePage{Rows: []ChangeRow{first, last}}, nil, nil},
		{"empty page keeps its seek", ChangePage{Rows: []ChangeRow{}, HasNewer: true, Seek: &seek}, nil, ptrTo(EncodeCursor(seek))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			older, newer := encodedCursors(tc.page)
			require.Equal(t, tc.older, older)
			require.Equal(t, tc.newer, newer)

			fake := &fakeReader{asOf: testAsOf, page: tc.page}
			resp, err := NewService(fake, FactsConfig{}).List(scope.WithGrants(context.Background(), wholeAccount(7)), ListQuery{}, CallerCodes{})
			require.NoError(t, err)
			require.Equal(t, tc.older, resp.OlderCursor)
			require.Equal(t, tc.newer, resp.NewerCursor)

			fake = &fakeReader{asOf: testAsOf, timeline: TimelinePage{ChangePage: tc.page}}
			tl, err := NewService(fake, FactsConfig{}).Timeline(context.Background(), "instance", "aws:instance:42", TimelineQuery{}, CallerCodes{})
			require.NoError(t, err)
			require.Equal(t, tc.older, tl.OlderCursor)
			require.Equal(t, tc.newer, tl.NewerCursor)
		})
	}
}

func TestListResponseShape(t *testing.T) {
	row := syncRow(1, 7, "aws", "instance")
	row.Kind, row.ChangedFields, row.Before, row.After, row.Source = "first_seen", nil, nil, nil, "sync"
	fake := &fakeReader{asOf: testAsOf, page: ChangePage{Rows: []ChangeRow{row}}}
	svc := NewService(fake, FactsConfig{RecordingEnabled: true, RetentionDays: 180})
	q := ListQuery{Since: ptrTo("2026-12-25T11:00:00.1234567+01:00"), Until: ptrTo("2026-12-29T12:00:00+02:00")}
	resp, err := svc.List(context.Background(), q, CallerCodes{})
	require.NoError(t, err)
	b, err := json.Marshal(resp)
	require.NoError(t, err)

	var data map[string]any
	require.NoError(t, json.Unmarshal(b, &data))
	require.Equal(t, "2026-12-30T10:00:00.123456Z", data["as_of"])
	require.Equal(t, map[string]any{"since": "2026-12-25T10:00:00.123456Z", "until": "2026-12-29T10:00:00.000000Z"}, data["window"])
	require.NotContains(t, data, "total")
	require.Contains(t, data, "older_cursor")
	require.Nil(t, data["older_cursor"])
	require.Contains(t, data, "newer_cursor")
	require.Nil(t, data["newer_cursor"])
	history := data["history"].(map[string]any)
	require.Equal(t, true, history["recording_enabled"])
	require.EqualValues(t, 180, history["retention_days"])
	items := data["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.Equal(t, []any{}, item["changed_fields"])
	for _, key := range []string{"before", "after", "previous_observed_at", "asset_deleted_at", "sync"} {
		require.Contains(t, item, key)
		require.Nil(t, item[key], key)
	}
	for _, key := range []string{"triggered_by_user_id", "scope_revision", "run_id", "round_id", "trigger"} {
		require.NotContains(t, item, key)
	}

	// The service passes the normalized window to the read.
	require.Len(t, fake.filters, 1)
	require.Equal(t, time.Date(2026, 12, 25, 10, 0, 0, 123456000, time.UTC), fake.filters[0].Since)
	require.Equal(t, time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), fake.filters[0].Until)

	// An empty page is items [], never null.
	fake = &fakeReader{asOf: testAsOf, page: ChangePage{}}
	resp, err = NewService(fake, FactsConfig{}).List(context.Background(), ListQuery{}, CallerCodes{})
	require.NoError(t, err)
	b, err = json.Marshal(resp)
	require.NoError(t, err)
	require.Contains(t, string(b), `"items":[]`)
}

func TestServiceValidationBeforeTransaction(t *testing.T) {
	for name, q := range map[string]ListQuery{
		"malformed cursor": {Cursor: ptrTo("not a cursor")},
		"unknown kind":     {Kind: ptrTo("deleted")},
		"size 101":         {Size: ptrTo("101")},
		"size 0":           {Size: ptrTo("0")},
		"account_id 0":     {AccountID: ptrTo("0")},
		"empty region":     {Region: ptrTo("")},
	} {
		t.Run("list "+name, func(t *testing.T) {
			fake := &fakeReader{asOf: testAsOf}
			_, err := NewService(fake, FactsConfig{}).List(context.Background(), q, CallerCodes{})
			requireValidation(t, err)
			require.Zero(t, fake.readTx)
		})
	}
	for name, q := range map[string]TimelineQuery{
		"malformed cursor":  {Cursor: ptrTo("not a cursor")},
		"size 101":          {Size: ptrTo("101")},
		"unknown direction": {Direction: ptrTo("sideways")},
	} {
		t.Run("timeline "+name, func(t *testing.T) {
			fake := &fakeReader{asOf: testAsOf}
			_, err := NewService(fake, FactsConfig{}).Timeline(context.Background(), "instance", "aws:instance:1", q, CallerCodes{})
			requireValidation(t, err)
			require.Zero(t, fake.readTx)
		})
	}
}

func TestServiceWindowValidatedAtAsOf(t *testing.T) {
	until := testAsOf
	tooWide := until.Add(-31*24*time.Hour - time.Microsecond)
	fake := &fakeReader{asOf: testAsOf}
	_, err := NewService(fake, FactsConfig{}).List(context.Background(), ListQuery{
		Since: ptrTo(tooWide.Format(time.RFC3339Nano)), Until: ptrTo(until.Format(time.RFC3339Nano)),
	}, CallerCodes{})
	requireValidation(t, err)
	require.Equal(t, 1, fake.readTx, "the window is checked at as_of, inside the transaction")
	require.Empty(t, fake.filters, "no read runs on an invalid window")

	// Exactly 31 days is valid.
	fake = &fakeReader{asOf: testAsOf}
	_, err = NewService(fake, FactsConfig{}).List(context.Background(), ListQuery{
		Since: ptrTo(until.Add(-31 * 24 * time.Hour).Format(time.RFC3339Nano)), Until: ptrTo(until.Format(time.RFC3339Nano)),
	}, CallerCodes{})
	require.NoError(t, err)

	// until beyond as_of + 5 minutes is refused at as_of.
	fake = &fakeReader{asOf: testAsOf}
	_, err = NewService(fake, FactsConfig{}).List(context.Background(), ListQuery{
		Until: ptrTo(testAsOf.Add(5*time.Minute + time.Microsecond).Format(time.RFC3339Nano)),
	}, CallerCodes{})
	requireValidation(t, err)
}

func TestServiceErrorMapping(t *testing.T) {
	raw := errors.New("pq: relation secret_table does not exist")
	cases := []struct {
		name    string
		err     error
		code    apperr.Code
		key     string
		message string
	}{
		{"validation passes through", validation("invalid asset key"), apperr.CodeValidation, "common.validation", "invalid asset key"},
		{"not found", gorm.ErrRecordNotFound, apperr.CodeNotFound, "common.not_found", "asset not found"},
		{"wrapped not found", errors.Join(errors.New("x"), gorm.ErrRecordNotFound), apperr.CodeNotFound, "common.not_found", "asset not found"},
		{"anything else", raw, apperr.CodeDBError, "common.database_error", "database operation failed"},
		{"other app error", apperr.New(apperr.CodeInternal, "common.internal_error", "unit unavailable"), apperr.CodeDBError, "common.database_error", "database operation failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeReader{asOf: testAsOf, timeErr: tc.err, listErr: tc.err}
			svc := NewService(fake, FactsConfig{})
			_, terr := svc.Timeline(context.Background(), "vpc", "aws:vpc:1", TimelineQuery{}, CallerCodes{})
			_, lerr := svc.List(context.Background(), ListQuery{}, CallerCodes{})
			for _, err := range []error{terr, lerr} {
				be, ok := apperr.AsBiz(err)
				require.True(t, ok)
				require.Equal(t, tc.code, be.Code)
				require.Equal(t, tc.key, be.MessageKey)
				require.Equal(t, tc.message, be.Message)
			}
		})
	}
}

func TestTimelineResponse(t *testing.T) {
	zone := time.FixedZone("x", 3*3600)
	earliest := time.Date(2026, 12, 1, 13, 0, 0, 987654321, zone)
	cov := &UnitCoverage{Unit: UnitRef{ResourceType: "instance", LocationType: "region", Location: "eu-west-1"}, UnitKnown: true}
	fake := &fakeReader{asOf: testAsOf, timeline: TimelinePage{
		ChangePage:         ChangePage{Rows: []ChangeRow{syncRow(3, 7, "aws", "instance")}},
		Asset:              TimelineAsset{AssetKey: "aws:instance:42", Name: "web-1"},
		EarliestRetainedAt: &earliest,
		Coverage:           cov,
	}}
	codes := CallerCodes{SyncRead: true, ResourceRead: true}
	ctx := scope.WithGrants(context.Background(), wholeAccount(7))
	resp, err := NewService(fake, FactsConfig{RetentionDays: 30}).Timeline(ctx, "instance", "42", TimelineQuery{}, codes)
	require.NoError(t, err)
	require.Equal(t, []CallerCodes{codes}, fake.codes)
	require.Equal(t, []string{"instance/42"}, fake.keys)
	require.Equal(t, wholeAccount(7), fake.grants[0])
	require.Equal(t, 1, fake.factCalls)
	b, err := json.Marshal(resp)
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, json.Unmarshal(b, &data))
	require.Equal(t, "2026-12-01T10:00:00.987654Z", data["earliest_retained_at"])
	require.Equal(t, map[string]any{"asset_key": "aws:instance:42", "name": "web-1", "deleted": false}, data["asset"])
	require.NotNil(t, data["coverage"])
	require.NotContains(t, data, "window")
	require.EqualValues(t, 30, data["history"].(map[string]any)["retention_days"])
	item := data["items"].([]any)[0].(map[string]any)
	require.NotNil(t, item["sync"])

	// Without an oldest entry or coverage both are JSON null.
	fake = &fakeReader{asOf: testAsOf, timeline: TimelinePage{ChangePage: ChangePage{}}}
	resp, err = NewService(fake, FactsConfig{}).Timeline(ctx, "instance", "42", TimelineQuery{}, CallerCodes{})
	require.NoError(t, err)
	b, err = json.Marshal(resp)
	require.NoError(t, err)
	require.Contains(t, string(b), `"earliest_retained_at":null`)
	require.Contains(t, string(b), `"coverage":null`)
	require.Contains(t, string(b), `"items":[]`)
}
