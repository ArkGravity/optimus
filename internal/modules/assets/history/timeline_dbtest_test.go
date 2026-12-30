//go:build dbtest

package history_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

var bothCodes = history.CallerCodes{SyncRead: true, ResourceRead: true}

// timeline runs one timeline read in its own ReadTx.
func timeline(t *testing.T, gdb *gorm.DB, g scope.Grants, codes history.CallerCodes, family, key string, p history.TimelineParams) (history.TimelinePage, error) {
	t.Helper()
	repo := history.NewRepo(gdb)
	var page history.TimelinePage
	err := repo.ReadTx(context.Background(), func(tx *gorm.DB, asOf time.Time) error {
		var err error
		page, err = repo.TimelineTx(context.Background(), tx, g, codes, asOf, family, key, p)
		return err
	})
	return page, err
}

func firstPage(size int) history.TimelineParams {
	return history.TimelineParams{Direction: history.DirectionOlder, Size: size}
}

// findDetail is the family detail lookup with include_deleted the timeline
// must agree with.
func findDetail(gdb *gorm.DB, g scope.Grants, family, key string) error {
	repo, ctx := query.NewRepo(gdb), context.Background()
	var err error
	switch family {
	case "instance":
		_, err = repo.FindInstance(ctx, g, key, true)
	case "vpc":
		_, err = repo.FindVPC(ctx, g, key, true)
	case "subnet":
		_, err = repo.FindSubnet(ctx, g, key, true)
	case "firewall":
		_, err = repo.FindFirewall(ctx, g, key, true)
	case "database":
		_, err = repo.FindDatabase(ctx, g, key, true)
	default:
		return fmt.Errorf("unknown family %q", family)
	}
	return err
}

func requireValidation(t *testing.T, err error, msgAndArgs ...any) {
	t.Helper()
	require.Error(t, err, msgAndArgs...)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, msgAndArgs...)
	require.Equal(t, apperr.CodeValidation, be.Code, msgAndArgs...)
}

func TestTimelineResolveEqualsDetail(t *testing.T) {
	w := historyworld.Build(t)
	keys := map[string][]string{}
	for _, a := range w.Assets {
		keys[a.Family] = append(keys[a.Family], a.Key())
	}
	for _, fam := range historyworld.Families {
		// Valid keys of absent rows on every provider.
		for _, p := range []string{"aws", "aliyun", "gcp"} {
			keys[fam] = append(keys[fam], p+":"+fam+":999")
		}
	}
	for _, c := range w.Matrix() {
		t.Run(c.Name, func(t *testing.T) {
			readable := map[string]int{}
			for _, fam := range historyworld.Families {
				for _, key := range keys[fam] {
					want := findDetail(w.DB, c.Grants, fam, key)
					if want != nil {
						require.ErrorIs(t, want, gorm.ErrRecordNotFound, key)
					}
					page, err := timeline(t, w.DB, c.Grants, bothCodes, fam, key, firstPage(20))
					if want != nil {
						require.ErrorIs(t, err, gorm.ErrRecordNotFound, key)
						continue
					}
					require.NoError(t, err, key)
					require.Equal(t, key, page.Asset.AssetKey)
					readable[fam]++
				}
			}
			switch c.Name {
			case "none", "action-only":
				require.Empty(t, readable, "the denying shapes resolve nothing")
			case "irrelevant family":
				require.Zero(t, readable[c.Family], "no %s resolves", c.Family)
				require.Positive(t, readable["database"])
			default:
				require.NotEmpty(t, readable)
			}
		})
	}
	t.Run("malformed and wrong-family keys", func(t *testing.T) {
		vpc := w.Asset(t, w.A.ID, "web-a-vpc-1")
		for _, c := range []struct{ family, key string }{
			{"instance", ""},
			{"instance", "abc"},
			{"instance", "0"},
			{"instance", "01"},
			{"instance", "aws:instance:0"},
			{"instance", "aws:instance:01"},
			{"instance", "azure:instance:1"},
			{"instance", "aws:instance"},
			{"instance", vpc.Key()},
			{"subnet", vpc.Key()},
			{"vpc", "aws:subnet:1"},
			{"firewall", "aws:database:1"},
			{"database", "gcp:firewall:1"},
			{"eip", "aws:eip:1"},
		} {
			_, err := timeline(t, w.DB, scope.System(), bothCodes, c.family, c.key, firstPage(20))
			requireValidation(t, err, "%s %q", c.family, c.key)
		}
	})
	t.Run("invalid size", func(t *testing.T) {
		a := w.Asset(t, w.A.ID, "web-a-instance-1")
		for _, size := range []int{0, 101} {
			_, err := timeline(t, w.DB, scope.System(), bothCodes, "instance", a.Key(), firstPage(size))
			requireValidation(t, err, "size %d", size)
		}
	})
	t.Run("numeric and canonical AWS keys", func(t *testing.T) {
		a := w.Asset(t, w.A.ID, "web-a-instance-1")
		canonical, err := timeline(t, w.DB, scope.System(), bothCodes, "instance", a.Key(), firstPage(100))
		require.NoError(t, err)
		numeric, err := timeline(t, w.DB, scope.System(), bothCodes, "instance", strconv.FormatUint(a.ID, 10), firstPage(100))
		require.NoError(t, err)
		require.Equal(t, a.Key(), numeric.Asset.AssetKey)
		require.Equal(t, canonical, numeric)
		require.NotEmpty(t, numeric.Rows)
	})
}

func TestTimelineDenialRunsNoUnitQuery(t *testing.T) {
	w := historyworld.Build(t)
	session, logs := captured(w.DB)
	vpc := w.Asset(t, w.A.ID, "web-a-vpc-1")
	for _, c := range []struct {
		name   string
		grants scope.Grants
	}{
		{"zero grants", scope.Grants{}},
		{"action-only", scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 1, AllAccounts: true, Action: scope.ActionManage}}}},
		{"irrelevant family", scope.Grants{Read: []scope.ReadGrant{{PolicyID: 2, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyDatabase}}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs.take()
			_, err := timeline(t, session, c.grants, bothCodes, "vpc", vpc.Key(), firstPage(20))
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			sqls := logs.take()
			require.NotEmpty(t, sqls, "the transaction statements were captured")
			require.Empty(t, naming(sqls, historyTables()...), "no data statement runs")
		})
	}

	inst := w.Asset(t, w.A.ID, "web-a-instance-1")
	require.Equal(t, "eu-west-1", inst.Region)
	var oldest *time.Time
	for _, ch := range w.Changes {
		if ch.CloudAccountID == inst.AccountID && ch.Provider == inst.Provider && ch.Family == inst.Family && ch.AssetRowID == inst.ID {
			if oldest == nil || ch.ObservedAt.Before(*oldest) {
				at := ch.ObservedAt
				oldest = &at
			}
		}
	}
	require.NotNil(t, oldest)
	regional := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 3, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"eu-west-1"}}}}
	whole := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 4, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}}}}
	for _, c := range []struct {
		name      string
		grants    scope.Grants
		codes     history.CallerCodes
		unitQuery bool
	}{
		{"regional with both codes", regional, bothCodes, false},
		{"whole account without sync read", whole, history.CallerCodes{ResourceRead: true}, false},
		{"whole account without resource read", whole, history.CallerCodes{SyncRead: true}, false},
		{"whole account with both codes", whole, bothCodes, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs.take()
			page, err := timeline(t, session, c.grants, c.codes, "instance", inst.Key(), firstPage(20))
			require.NoError(t, err)
			require.NotNil(t, page.EarliestRetainedAt)
			require.True(t, oldest.Equal(*page.EarliestRetainedAt), "exact oldest entry")
			units := naming(logs.take(), "assets_sync_units")
			if !c.unitQuery {
				require.Nil(t, page.Coverage)
				require.Empty(t, units, "no unit statement")
				return
			}
			require.NotNil(t, page.Coverage)
			require.Len(t, units, 1, "one unit statement")
			require.Equal(t, history.UnitCoverage{Unit: history.UnitRef{ResourceType: "instance", LocationType: "region", Location: "eu-west-1"}}, *page.Coverage)
		})
	}
}

// changeRef is the stored identity a timeline binds: account, provider,
// family and row ID.
type changeRef struct {
	accountID uint64
	provider  string
	family    string
	rowID     uint64
}

func refOf(a historyworld.Asset) changeRef {
	return changeRef{a.AccountID, a.Provider, a.Family, a.ID}
}

// addChange inserts one sync-sourced updated row for ref at at.
func addChange(t *testing.T, env *assetstest.Env, ref changeRef, at time.Time, native, region string) models.AssetsChange {
	t.Helper()
	run, round, trigger := uint64(9100), uint64(9000), "cron"
	prev := at.Add(-time.Hour)
	c := env.InsertChange(t, models.AssetsChange{CloudAccountID: ref.accountID, Provider: ref.provider, Family: ref.family, AssetRowID: ref.rowID,
		NativeID: native, Region: region, Kind: "updated", Evidence: "sweep", ChangedFields: models.StringArray{"status"},
		Before: datatypes.JSON(`{"status":"a"}`), After: datatypes.JSON(`{"status":"b"}`), ProjectionVersion: 1,
		PreviousObservedAt: &prev, ObservedAt: at.UTC().Truncate(time.Microsecond), Source: "sync", ScopeRevision: 1,
		RunID: &run, RoundID: &round, Trigger: &trigger})
	return c
}

// storedOf returns the stored rows of ref in display order.
func storedOf(t *testing.T, gdb *gorm.DB, ref changeRef) []models.AssetsChange {
	t.Helper()
	var out []models.AssetsChange
	require.NoError(t, gdb.Where("cloud_account_id = ? AND provider = ? AND family = ? AND asset_row_id = ?", ref.accountID, ref.provider, ref.family, ref.rowID).
		Order("observed_at DESC, id DESC").Find(&out).Error)
	return out
}

func timelineIDs(p history.TimelinePage) []uint64 {
	out := make([]uint64, len(p.Rows))
	for i, r := range p.Rows {
		out[i] = r.ID
	}
	return out
}

// expectTimeline cuts the page p asks for out of the per-asset display
// order all, with the change-list paging rules (no window).
func expectTimeline(all []models.AssetsChange, p history.TimelineParams) (ids []uint64, hasOlder, hasNewer bool) {
	ids = []uint64{}
	if p.Cursor == nil {
		for _, c := range all[:min(p.Size, len(all))] {
			ids = append(ids, c.ID)
		}
		return ids, len(all) > p.Size, false
	}
	tuple := func(c models.AssetsChange) history.Cursor { return history.Cursor{ObservedAt: c.ObservedAt, ID: c.ID} }
	lt := func(a, b history.Cursor) bool {
		if !a.ObservedAt.Equal(b.ObservedAt) {
			return a.ObservedAt.Before(b.ObservedAt)
		}
		return a.ID < b.ID
	}
	var below, above []int
	for i, c := range all {
		switch {
		case lt(tuple(c), *p.Cursor):
			below = append(below, i)
		case lt(*p.Cursor, tuple(c)):
			above = append(above, i)
		}
	}
	if p.Direction == history.DirectionNewer {
		picked := above[max(0, len(above)-p.Size):]
		for _, i := range picked {
			ids = append(ids, all[i].ID)
		}
		hasOlder = len(below) > 0
		if len(picked) > 0 {
			hasOlder = picked[len(picked)-1] < len(all)-1
		}
		return ids, hasOlder, len(above) > p.Size
	}
	picked := below[:min(p.Size, len(below))]
	for _, i := range picked {
		ids = append(ids, all[i].ID)
	}
	hasNewer = len(above) > 0
	if len(picked) > 0 {
		hasNewer = picked[0] > 0
	}
	return ids, len(below) > p.Size, hasNewer
}

func TestTimelinePageSequenceBothDirections(t *testing.T) {
	w := historyworld.Build(t)
	target := w.Asset(t, w.A.ID, "web-a-instance-1")
	ref := refOf(target)
	require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE provider = ? AND family = ? AND asset_row_id = ?", ref.provider, ref.family, ref.rowID).Error)

	// Colliding neighbours: the same row ID in another family, in other
	// providers, and (an impossible row) in another account.
	neighbours := []changeRef{{w.A.ID, "aws", "vpc", target.ID}, {w.B.ID, "aws", "instance", target.ID}}
	for _, a := range w.Assets {
		if a.ID == target.ID && a.Family == "instance" && a.Provider != "aws" {
			neighbours = append(neighbours, refOf(a))
		}
	}
	require.Len(t, neighbours, 4)

	base := w.Until.Add(-5 * 24 * time.Hour)
	tie := base.Add(-7 * time.Hour)
	for k := range 45 {
		at := base.Add(-time.Duration(k) * time.Hour)
		if k >= 5 && k < 25 {
			at = tie
		}
		addChange(t, w.Env, ref, at, target.Name, target.Region)
		// Interleave neighbour rows: inside the tie, above the newest and
		// below the oldest target rows.
		if k%9 == 0 {
			for _, n := range neighbours {
				addChange(t, w.Env, n, at, "neighbour", "eu-west-1")
			}
		}
	}
	for _, n := range neighbours {
		addChange(t, w.Env, n, base.Add(time.Hour), "neighbour", "eu-west-1")
		addChange(t, w.Env, n, base.Add(-100*time.Hour), "neighbour", "eu-west-1")
	}
	all := storedOf(t, w.DB, ref)
	require.Len(t, all, 45)
	tied := 0
	for _, c := range all {
		if c.ObservedAt.Equal(tie) {
			tied++
		}
	}
	require.Equal(t, 20, tied)

	check := func(p history.TimelineParams, label string) history.TimelinePage {
		t.Helper()
		page, err := timeline(t, w.DB, scope.System(), bothCodes, "instance", target.Key(), p)
		require.NoError(t, err, label)
		want, older, newer := expectTimeline(all, p)
		require.Equal(t, want, timelineIDs(page), label)
		require.Equal(t, older, page.HasOlder, label+": HasOlder")
		require.Equal(t, newer, page.HasNewer, label+": HasNewer")
		require.Equal(t, p.Cursor, page.Seek, label+": Seek")
		for _, r := range page.Rows {
			require.Equal(t, ref, changeRef{r.CloudAccountID, r.Provider, r.Family, r.AssetRowID}, label)
		}
		return page
	}

	p := firstPage(20)
	var forward [][]uint64
	var page history.TimelinePage
	for i := 0; ; i++ {
		require.Less(t, i, 10, "runaway walk")
		page = check(p, fmt.Sprintf("older %d", i))
		forward = append(forward, timelineIDs(page))
		older, _ := page.CursorTuples()
		if older == nil {
			require.False(t, page.HasOlder)
			break
		}
		p.Cursor = older
	}
	require.Len(t, forward, 3)
	var flat []uint64
	for _, f := range forward {
		flat = append(flat, f...)
	}
	want := make([]uint64, len(all))
	for i, c := range all {
		want[i] = c.ID
	}
	require.Equal(t, want, flat, "the forward walk covers the asset")

	back := [][]uint64{timelineIDs(page)}
	p.Direction = history.DirectionNewer
	for i := 0; ; i++ {
		require.Less(t, i, 10, "runaway return walk")
		_, newer := page.CursorTuples()
		if newer == nil {
			require.False(t, page.HasNewer)
			break
		}
		p.Cursor = newer
		page = check(p, fmt.Sprintf("newer %d", i))
		back = append(back, timelineIDs(page))
	}
	slices.Reverse(back)
	require.Equal(t, forward, back, "the reversed return walk equals the forward walk")

	t.Run("neighbour boundaries never set a flag", func(t *testing.T) {
		// Cursors at the target's newest and oldest rows: only neighbour
		// rows lie beyond them.
		newest := history.Cursor{ObservedAt: all[0].ObservedAt, ID: all[0].ID}
		oldest := history.Cursor{ObservedAt: all[len(all)-1].ObservedAt, ID: all[len(all)-1].ID}
		above := check(history.TimelineParams{Cursor: &history.Cursor{ObservedAt: newest.ObservedAt, ID: newest.ID + 1_000_000}, Direction: history.DirectionNewer, Size: 20}, "newer above the newest")
		require.Empty(t, above.Rows)
		require.False(t, above.HasNewer)
		below := check(history.TimelineParams{Cursor: &history.Cursor{ObservedAt: oldest.ObservedAt.Add(-time.Microsecond), ID: 1}, Direction: history.DirectionOlder, Size: 20}, "older below the oldest")
		require.Empty(t, below.Rows)
		require.False(t, below.HasOlder)
		first := check(firstPage(45), "one page")
		require.False(t, first.HasOlder || first.HasNewer)
	})
}

func TestEarliestRetainedAtOwnAssetOnly(t *testing.T) {
	w := historyworld.Build(t)
	target := w.Asset(t, w.A.ID, "web-a-instance-1")
	own := storedOf(t, w.DB, refOf(target))
	require.NotEmpty(t, own)
	oldest := own[len(own)-1].ObservedAt
	// Older rows of other assets: a colliding vpc and another instance.
	addChange(t, w.Env, changeRef{w.A.ID, "aws", "vpc", target.ID}, oldest.Add(-48*time.Hour), "other", "eu-west-1")
	other := w.Asset(t, w.A.ID, "db-a-instance-1")
	addChange(t, w.Env, refOf(other), oldest.Add(-72*time.Hour), other.Name, other.Region)

	read := func(a historyworld.Asset) history.TimelinePage {
		t.Helper()
		page, err := timeline(t, w.DB, scope.System(), bothCodes, a.Family, a.Key(), firstPage(20))
		require.NoError(t, err)
		return page
	}
	page := read(target)
	require.NotNil(t, page.EarliestRetainedAt)
	require.True(t, oldest.Equal(*page.EarliestRetainedAt))
	require.Nil(t, page.Coverage.BaselineAt, "no unit row yet")

	// The unit row does not change it.
	baseline := oldest.Add(24 * time.Hour)
	w.SeedUnit(t, unitspec.Unit{Provider: "aws", ResourceType: "instance", LocationType: "region", Location: target.Region, Region: target.Region}, &baseline, nil, nil)
	withUnit := read(target)
	require.True(t, withUnit.Coverage.UnitKnown)
	require.Equal(t, page.EarliestRetainedAt, withUnit.EarliestRetainedAt)

	// An asset without rows has none.
	require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE provider = 'aws' AND family = 'instance' AND asset_row_id = ?", target.ID).Error)
	empty := read(target)
	require.Empty(t, empty.Rows)
	require.Nil(t, empty.EarliestRetainedAt)
	require.False(t, empty.HasOlder || empty.HasNewer)
}

func TestTimelineCurrentNamesHistoricalEvents(t *testing.T) {
	w := historyworld.Build(t)
	target := w.Asset(t, w.A.ID, "web-a-instance-1")
	stored := storedOf(t, w.DB, refOf(target))
	require.NotEmpty(t, stored)
	_, d, ok := unitspec.DescriptorByTable(target.Table)
	require.True(t, ok)
	require.NoError(t, w.DB.Exec("UPDATE "+target.Table+" SET name = 'renamed-instance', region = 'us-east-1', "+d.NativeIDColumn+" = 'i-new' WHERE id = ?", target.ID).Error)
	require.NoError(t, w.DB.Exec("UPDATE cloud_accounts SET name = 'renamed-account' WHERE id = ?", w.A.ID).Error)

	page, err := timeline(t, w.DB, scope.System(), bothCodes, "instance", target.Key(), firstPage(100))
	require.NoError(t, err)
	require.Equal(t, history.TimelineAsset{AssetKey: target.Key(), Name: "renamed-instance", Deleted: false}, page.Asset)
	require.Len(t, page.Rows, len(stored))
	for i, r := range page.Rows {
		s := stored[i]
		require.Equal(t, s.ID, r.ID)
		require.Equal(t, "renamed-instance", r.Name)
		require.Equal(t, "renamed-account", r.CloudAccountName)
		require.False(t, r.AssetDeleted)
		require.Equal(t, s.NativeID, r.NativeID, "native_id keeps the stored value")
		require.Equal(t, "eu-west-1", r.Region, "region keeps the stored value")
		require.True(t, s.ObservedAt.Equal(r.ObservedAt), "observed_at keeps the stored value")
		require.Equal(t, s.Kind, r.Kind)
		require.Equal(t, s.Source, r.Source)
		require.Equal(t, s.RunID, r.RunID)
		require.Equal(t, s.RoundID, r.RoundID)
		require.Equal(t, s.Trigger, r.Trigger)
	}
	// The coverage unit follows the current row's region.
	require.Equal(t, "us-east-1", page.Coverage.Unit.Location)

	t.Run("deleted asset", func(t *testing.T) {
		gone := w.Asset(t, w.A.ID, "web-a-instance-gone")
		page, err := timeline(t, w.DB, scope.System(), bothCodes, "instance", gone.Key(), firstPage(100))
		require.NoError(t, err)
		require.True(t, page.Asset.Deleted)
		require.NotEmpty(t, page.Rows)
		for _, r := range page.Rows {
			require.True(t, r.AssetDeleted)
		}
		// A regional reader cannot see the deleted row at all.
		regional := scope.Grants{Read: []scope.ReadGrant{{PolicyID: 3, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"eu-west-1"}}}}
		_, err = timeline(t, w.DB, regional, bothCodes, "instance", gone.Key(), firstPage(100))
		require.True(t, errors.Is(err, gorm.ErrRecordNotFound))
	})
}
