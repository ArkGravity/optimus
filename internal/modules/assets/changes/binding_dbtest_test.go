//go:build dbtest

package changes_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aliyun/aliyuntest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/aws/awstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/providers/gcp/gcptest"
	assetsync "github.com/ArkGravity/optimus/internal/modules/assets/sync"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// key identifies one asset row; the projector keys by (table, id) because
// numeric IDs overlap between tables (both network tables in particular).
type key struct {
	Table string
	ID    uint64
}

func sortKeys(ks []key) []key {
	slices.SortFunc(ks, func(a, b key) int {
		return cmp.Or(cmp.Compare(a.Table, b.Table), cmp.Compare(a.ID, b.ID))
	})
	return ks
}

type rowState int

const (
	live rowState = iota
	deleted
)

// binding is the (account, canonical unit) a projector read is bound from.
type binding struct {
	accountID uint64
	unit      unitspec.Unit
}

// bindingSet reads the exact (table, id) set the registry selects for b in
// state, through specsFor + unitScope and the projector's own queries.
func bindingSet(t *testing.T, tx *gorm.DB, b binding, state rowState) []key {
	t.Helper()
	specs, err := changes.SpecsFor(b.unit.Provider, b.unit.ResourceType)
	require.NoError(t, err)
	var out []key
	for _, s := range specs {
		where, args, err := changes.UnitScope(s.Descriptor, b.accountID, b.unit)
		require.NoError(t, err)
		q := s.LiveQuery(where)
		if state == deleted {
			q = s.TombstoneQuery(where)
		}
		var ids []uint64
		require.NoError(t, tx.Raw("SELECT id FROM ("+q+") AS projected", args...).Scan(&ids).Error)
		for _, id := range ids {
			out = append(out, key{s.Table, id})
		}
	}
	return sortKeys(out)
}

// expected is an exact binding result: live keys and tombstone keys.
type expected struct{ live, deleted []key }

// checkBinding compares the binding's live and tombstone sets with want by
// exact equality and returns a mismatch error.
func checkBinding(t *testing.T, tx *gorm.DB, b binding, want expected) error {
	t.Helper()
	gotLive, gotDeleted := bindingSet(t, tx, b, live), bindingSet(t, tx, b, deleted)
	if !slices.Equal(gotLive, sortKeys(slices.Clone(want.live))) || !slices.Equal(gotDeleted, sortKeys(slices.Clone(want.deleted))) {
		return fmt.Errorf("binding account %d unit %s: live %v, want %v; deleted %v, want %v",
			b.accountID, unitspec.Element(b.unit), gotLive, want.live, gotDeleted, want.deleted)
	}
	return nil
}

func regional(provider, resourceType, region string) unitspec.Unit {
	return unitspec.Unit{Provider: provider, ResourceType: resourceType, LocationType: "region", Location: region, Region: region}
}

func zonal(zone, region string) unitspec.Unit {
	return unitspec.Unit{Provider: "gcp", ResourceType: "instance", LocationType: "zone", Location: zone, Region: region, Zone: zone}
}

func global(resourceType string) unitspec.Unit {
	return unitspec.Unit{Provider: "gcp", ResourceType: resourceType, LocationType: "global", Location: "global"}
}

// bindingCase is one provider unit with its enabled scope and neighbours.
type bindingCase struct {
	name     string
	target   unitspec.Unit
	regions  []string
	zones    map[string][]string // GCP planned zones per region
	siblings []unitspec.Unit     // same-account units of the same family elsewhere
	cross    []unitspec.Unit     // GCP global vs regional same-account units
}

func bindingCases() []bindingCase {
	var out []bindingCase
	for _, p := range []struct{ provider, region, sibling string }{{"aws", "us-east-1", "us-west-2"}, {"aliyun", "cn-hangzhou", "cn-shanghai"}} {
		for _, rt := range []string{"instance", "network", "database", "security_group"} {
			out = append(out, bindingCase{
				name:     p.provider + "/" + rt,
				target:   regional(p.provider, rt, p.region),
				regions:  []string{p.region, p.sibling},
				siblings: []unitspec.Unit{regional(p.provider, rt, p.sibling)},
			})
		}
	}
	globals := []unitspec.Unit{global("network"), global("firewall")}
	for _, rt := range []string{"network", "firewall"} {
		out = append(out, bindingCase{
			name:    "gcp/" + rt,
			target:  global(rt),
			regions: []string{"us-central1"},
			cross:   []unitspec.Unit{regional("gcp", "subnet", "us-central1")},
		})
	}
	for _, rt := range []string{"subnet", "database"} {
		out = append(out, bindingCase{
			name:     "gcp/" + rt,
			target:   regional("gcp", rt, "us-central1"),
			regions:  []string{"us-central1", "europe-west1"},
			siblings: []unitspec.Unit{regional("gcp", rt, "europe-west1")},
			cross:    globals,
		})
	}
	out = append(out, bindingCase{
		name:     "gcp/instance",
		target:   zonal("us-central1-a", "us-central1"),
		regions:  []string{"us-central1"},
		zones:    map[string][]string{"us-central1": {"us-central1-a", "us-central1-b"}},
		siblings: []unitspec.Unit{zonal("us-central1-b", "us-central1")},
		cross:    globals,
	})
	return out
}

// plannedUnits mirrors the provider plans for the case's enabled scope.
func (c bindingCase) plannedUnits() []unitspec.Unit {
	var out []unitspec.Unit
	switch c.target.Provider {
	case "aws", "aliyun":
		for _, region := range c.regions {
			for _, rt := range []string{"instance", "network", "database", "security_group"} {
				out = append(out, regional(c.target.Provider, rt, region))
			}
		}
	case "gcp":
		out = append(out, global("network"), global("firewall"))
		for _, region := range c.regions {
			out = append(out, regional("gcp", "subnet", region), regional("gcp", "database", region))
			zones, ok := c.zones[region]
			if !ok {
				zones = []string{region + "-a"}
			}
			for _, z := range zones {
				out = append(out, zonal(z, region))
			}
		}
	}
	return out
}

// counts is how many live and tombstoned rows each table gets.
type counts struct{ targetLive, targetTomb, neighbourLive, neighbourTomb int }

var defaultCounts = counts{2, 2, 1, 1}

// neighbour is one location whose rows must never be read or tombstoned.
type neighbour struct {
	env  *assetstest.Env
	unit unitspec.Unit
}

type fixture struct {
	c          bindingCase
	env, other *assetstest.Env
	target     expected
	neighbours []neighbour
}

var (
	seenAt    = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	deletedAt = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
)

// setupBinding seeds target and neighbour rows with fixed explicit IDs: the
// target unit's tables, sibling locations, the other account at the target
// location and the GCP global/regional counterparts.
func setupBinding(t *testing.T, c bindingCase, n counts) *fixture {
	t.Helper()
	env := assetstest.NewEnv(t, c.target.Provider, c.regions...)
	otherAcc := &models.CloudAccount{Name: "binding-other-account", Provider: c.target.Provider, CloudKeyID: env.Account.CloudKeyID, Enabled: true, EnabledRegions: models.StringArray(c.regions)}
	if c.target.Provider == "gcp" {
		otherAcc.ProjectID = "other-project"
	}
	require.NoError(t, env.DB.Create(otherAcc).Error)
	other := &assetstest.Env{DB: env.DB, Account: otherAcc, Runs: env.Runs}

	fx := &fixture{c: c, env: env, other: other}
	nextID := map[string]uint64{}
	seed := func(e *assetstest.Env, u unitspec.Unit, liveRows, tombRows int) expected {
		var got expected
		for _, d := range unitspec.Descriptors(u.Provider, u.ResourceType) {
			for i := 0; i < liveRows+tombRows; i++ {
				nextID[d.Table]++
				id := 100 + nextID[d.Table]
				row := assetstest.Row{Table: d.Table, ID: id, NativeID: fmt.Sprintf("%s-%d", d.Family, id), Region: u.Region, Zone: u.Zone,
					LastSeenAt: seenAt.Add(time.Duration(id) * time.Second)}
				if i >= liveRows {
					when := deletedAt.Add(time.Duration(id) * time.Second)
					row.DeletedAt = &when
					got.deleted = append(got.deleted, key{d.Table, id})
				} else {
					got.live = append(got.live, key{d.Table, id})
				}
				e.Seed(t, row)
			}
		}
		return got
	}
	fx.target = seed(env, c.target, n.targetLive, n.targetTomb)
	for _, u := range c.siblings {
		seed(env, u, n.neighbourLive, n.neighbourTomb)
		fx.neighbours = append(fx.neighbours, neighbour{env, u})
	}
	seed(other, c.target, n.neighbourLive, n.neighbourTomb)
	fx.neighbours = append(fx.neighbours, neighbour{other, c.target})
	for _, u := range c.cross {
		seed(env, u, n.neighbourLive, n.neighbourTomb)
		fx.neighbours = append(fx.neighbours, neighbour{env, u})
	}
	return fx
}

func (fx *fixture) targetBinding() binding {
	return binding{accountID: fx.env.Account.ID, unit: fx.c.target}
}

// neighbourRows snapshots every neighbour row, full columns.
func (fx *fixture) neighbourRows(t *testing.T) [][]map[string]any {
	t.Helper()
	out := make([][]map[string]any, 0, len(fx.neighbours))
	for _, nb := range fx.neighbours {
		assets := nb.env.Snapshot(t, nb.unit).Assets
		require.NotEmpty(t, assets, "neighbour %s has no rows", unitspec.Element(nb.unit))
		out = append(out, assets)
	}
	return out
}

var errNotUnderTest = errors.New("binding test: unit not under test")

// publishTarget runs the real provider publisher once: the target unit gets
// a complete empty snapshot, every other planned unit fails its fetch. It
// asserts exactly that outcome per unit run, so a fixture that routes a
// fetch to the wrong location (and silently sweeps it empty) fails here.
func (fx *fixture) publishTarget(t *testing.T) {
	t.Helper()
	planned := fx.c.plannedUnits()
	require.Contains(t, planned, fx.c.target)
	others := slices.DeleteFunc(slices.Clone(planned), func(u unitspec.Unit) bool { return u == fx.c.target })
	var engine *assetsync.Engine
	switch fx.c.target.Provider {
	case "aws":
		f := awstest.NewFetcher()
		for _, u := range others {
			f.Fail(u.ResourceType, u.Location, errNotUnderTest)
		}
		engine = awstest.NewEngine(t, fx.env, f)
	case "aliyun":
		f := aliyuntest.NewFetcher()
		for _, u := range others {
			f.Fail(u.ResourceType, u.Location, errNotUnderTest)
		}
		engine = aliyuntest.NewEngine(t, fx.env, f)
	case "gcp":
		f := gcptest.NewFetcher()
		for region, zones := range fx.c.zones {
			f.Zones(region, zones...)
		}
		for _, u := range others {
			f.Fail(u.ResourceType, u.Location, errNotUnderTest)
		}
		engine = gcptest.NewEngine(t, fx.env, f)
	}
	// Other units fail on purpose, so the round reports their failures.
	_ = engine.RunAccount(context.Background(), fx.env.Account.ID, "manual", nil)

	var unitRuns []models.AssetsSyncRun
	require.NoError(t, fx.env.DB.Where("cloud_account_id = ? AND resource_type <> 'planning'", fx.env.Account.ID).Order("id").Find(&unitRuns).Error)
	require.Len(t, unitRuns, len(planned))
	successes := 0
	for _, r := range unitRuns {
		if r.ResourceType == fx.c.target.ResourceType && r.Location == fx.c.target.Location {
			successes++
			require.Equal(t, "success", r.Status, "target run: %s", r.Error)
			require.EqualValues(t, 0, r.ItemsSeen)
			require.EqualValues(t, len(fx.target.live), r.ItemsSoftDeleted, "prune count equals the bound live set")
			continue
		}
		require.Equal(t, "failed", r.Status, "%s/%s", r.ResourceType, r.Location)
	}
	require.Equal(t, 1, successes)
}

func TestPredicateBindingPerProviderUnit(t *testing.T) {
	cases := bindingCases()
	require.Len(t, cases, 13)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := setupBinding(t, c, defaultCounts)
			tx := fx.env.DB
			require.NotEmpty(t, fx.target.live)
			require.NotEmpty(t, fx.target.deleted)
			require.NoError(t, checkBinding(t, tx, fx.targetBinding(), fx.target))
			before := fx.neighbourRows(t)

			fx.publishTarget(t)

			pruned := expected{deleted: append(slices.Clone(fx.target.live), fx.target.deleted...)}
			require.NoError(t, checkBinding(t, tx, fx.targetBinding(), pruned))
			require.Equal(t, before, fx.neighbourRows(t), "neighbour rows unchanged")
		})
	}
}

func TestPredicateBindingEmptySuccessfulSweep(t *testing.T) {
	byName := map[string]bindingCase{}
	for _, c := range bindingCases() {
		byName[c.name] = c
	}
	for _, name := range []string{"aws/network", "aliyun/database", "gcp/instance"} {
		t.Run(name, func(t *testing.T) {
			fx := setupBinding(t, byName[name], counts{0, 0, 1, 1})
			tx := fx.env.DB
			require.NoError(t, checkBinding(t, tx, fx.targetBinding(), expected{}))
			before := fx.neighbourRows(t)

			fx.publishTarget(t)

			require.NoError(t, checkBinding(t, tx, fx.targetBinding(), expected{}))
			require.Equal(t, before, fx.neighbourRows(t), "neighbour rows unchanged")
		})
	}
}

// TestPredicateBindingDetectsSwap is the negative control: a binding bound
// to a neighbouring location must not match the target's expected sets.
func TestPredicateBindingDetectsSwap(t *testing.T) {
	byName := map[string]bindingCase{}
	for _, c := range bindingCases() {
		byName[c.name] = c
	}

	t.Run("gcp instance bound to sibling zone", func(t *testing.T) {
		fx := setupBinding(t, byName["gcp/instance"], defaultCounts)
		sibling := binding{accountID: fx.env.Account.ID, unit: zonal("us-central1-b", "us-central1")}
		require.NotEmpty(t, bindingSet(t, fx.env.DB, sibling, live))
		require.NotEmpty(t, fx.target.live)
		require.NoError(t, checkBinding(t, fx.env.DB, fx.targetBinding(), fx.target))
		require.Error(t, checkBinding(t, fx.env.DB, sibling, fx.target))
	})

	t.Run("aws network bound to sibling region, tombstones only", func(t *testing.T) {
		fx := setupBinding(t, byName["aws/network"], counts{0, 2, 0, 1})
		sibling := binding{accountID: fx.env.Account.ID, unit: regional("aws", "network", "us-west-2")}
		require.Empty(t, fx.target.live)
		require.Empty(t, bindingSet(t, fx.env.DB, sibling, live))
		require.NotEqual(t, bindingSet(t, fx.env.DB, sibling, deleted), sortKeys(fx.target.deleted))
		require.NoError(t, checkBinding(t, fx.env.DB, fx.targetBinding(), fx.target))
		require.Error(t, checkBinding(t, fx.env.DB, sibling, fx.target))
	})

	t.Run("aliyun instance bound to another account", func(t *testing.T) {
		fx := setupBinding(t, byName["aliyun/instance"], defaultCounts)
		swapped := binding{accountID: fx.other.Account.ID, unit: fx.c.target}
		require.NoError(t, checkBinding(t, fx.env.DB, fx.targetBinding(), fx.target))
		require.Error(t, checkBinding(t, fx.env.DB, swapped, fx.target))
	})
}
