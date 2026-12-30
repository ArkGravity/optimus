//go:build dbtest

// Package historyworld is the shared dbtest world of the history reads: five
// accounts on one database, every public family in two locations, tagged and
// untagged rows, soft-deleted assets, colliding row IDs and change rows in
// real 00028 shapes. It also holds the independent read-rule oracle and the
// grant matrix, so every history gate test (history, subnet) checks the same
// shapes against the same definition.
package historyworld

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/assets/unitspec"
)

// Families are the public families of the change records, in the order the
// world seeds them.
var Families = []string{"instance", "vpc", "subnet", "firewall", "database"}

// Layout counts. ReadableInWindow is the number of change rows System()
// reads inside [Since, Until]; RecentReadable of them, all on account A,
// lie inside the last six days before Until.
const (
	ReadableInWindow = 150
	TieRows          = 40
	RecentReadable   = ReadableInWindow - coreRows - TieRows - 1
	coreRows         = 48 // 12 per live account
	hiddenEdge       = 10 // deleted-account rows at each end of the window
	hiddenAround     = 9  // deleted-account rows on each side of the boundary row
)

// Asset is one seeded asset row.
type Asset struct {
	Provider, Family, Table string
	AccountID, ID           uint64
	Name, Region, Zone      string
	Tagged, Deleted         bool
	// Evidence is set on the Aliyun database whose tags were observed.
	Evidence bool
}

// Key is the asset key of the row.
func (a Asset) Key() string {
	return resource.AssetKey{Provider: a.Provider, Family: a.Family, ID: a.ID}.String()
}

// World is the seeded database plus the layout facts tests assert against.
type World struct {
	*assetstest.Env
	// A is the Env's account; B a second AWS account; L Aliyun; G GCP; C an
	// AWS account soft-deleted after seeding.
	A, B, L, G, C *models.CloudAccount
	// Since and Until bound the 31-day window W that holds every readable
	// row; Until lies one minute before the world was built.
	Since, Until time.Time
	// Tie is the observed_at shared by TieRows rows across A, B and L.
	Tie time.Time
	// Boundary is the ID of the lone readable row whose neighbours on both
	// sides are hidden deleted-account rows.
	Boundary uint64
	// Assets lists every seeded asset; Changes every inserted change row.
	Assets  []Asset
	Changes map[uint64]models.AssetsChange

	nextID map[string]uint64
	runSeq uint64
}

// KeyOf is the asset key a change row refers to.
func (w *World) KeyOf(c models.AssetsChange) string {
	return resource.AssetKey{Provider: c.Provider, Family: c.Family, ID: c.AssetRowID}.String()
}

// Asset returns the seeded asset of an account by name.
func (w *World) Asset(t *testing.T, accountID uint64, name string) Asset {
	t.Helper()
	for _, a := range w.Assets {
		if a.AccountID == accountID && a.Name == name {
			return a
		}
	}
	t.Fatalf("historyworld: no asset %q on account %d", name, accountID)
	return Asset{}
}

func regionsOf(provider, family string) []string {
	switch provider {
	case "aws":
		return []string{"eu-west-1", "us-east-1"}
	case "aliyun":
		return []string{"cn-hangzhou", "cn-shanghai"}
	}
	if family == "vpc" || family == "firewall" {
		return []string{"", ""} // GCP networks and firewalls are global
	}
	return []string{"europe-west1", "us-central1"}
}

// Build seeds the world on one assetstest database.
//
// Layout inside W = [Since, Until] (31 days):
//   - every asset's first_seen lies before Since (outside W);
//   - 12 core rows per live account spread over W: missing_sweep for four
//     deleted assets, scope_removed for the deleted firewall, updated for
//     two instances and two databases, reappeared for a VPC, a subnet and
//     a firewall;
//   - TieRows updated rows on A, B and L share Tie = Until − 10 days;
//   - the Boundary row on A at Until − 20 days, between hiddenAround
//     account_deleted rows of C on each side;
//   - hiddenEdge account_deleted rows of C at each end of W;
//   - RecentReadable updated rows on A every two hours from Until − 6 days.
func Build(t *testing.T) *World {
	t.Helper()
	env := assetstest.NewEnv(t, "aws", "eu-west-1", "us-east-1")
	w := &World{Env: env, A: env.Account, Changes: map[uint64]models.AssetsChange{}, nextID: map[string]uint64{}, runSeq: 5000}
	w.B = env.AddAccount(t, "aws", "eu-west-1", "us-east-1")
	w.L = env.AddAccount(t, "aliyun", "cn-hangzhou", "cn-shanghai")
	w.G = env.AddAccount(t, "gcp", "europe-west1", "us-central1")
	w.C = env.AddAccount(t, "aws", "eu-west-1", "us-east-1")
	w.Until = time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	w.Since = w.Until.Add(-31 * 24 * time.Hour)
	w.Tie = w.Until.Add(-10 * 24 * time.Hour)

	live := []*models.CloudAccount{w.A, w.B, w.L, w.G}
	for _, acc := range append(live, w.C) {
		w.seedAssets(t, acc)
	}
	// first_seen of every asset, before the window.
	for i, a := range w.Assets {
		w.sync(t, a, "first_seen", w.Since.Add(-24*time.Hour-time.Duration(i)*time.Minute), nil)
	}

	core := 0
	at := func() time.Time {
		v := w.Since.Add(time.Hour + time.Duration(core)*10*time.Hour)
		core++
		return v
	}
	for _, acc := range live {
		letter := w.letter(acc)
		for _, fam := range []string{"instance", "vpc", "subnet", "database"} {
			w.sync(t, w.Asset(t, acc.ID, fmt.Sprintf("web-%s-%s-gone", letter, fam)), "missing_sweep", at(), nil)
		}
		w.scopeRemoved(t, w.Asset(t, acc.ID, fmt.Sprintf("web-%s-firewall-gone", letter)), at())
		w.sync(t, w.Asset(t, acc.ID, fmt.Sprintf("web-%s-instance-1", letter)), "updated", at(), []string{"status"})
		w.sync(t, w.Asset(t, acc.ID, fmt.Sprintf("db-%s-instance-1", letter)), "updated", at(), []string{"addresses"})
		w.sync(t, w.Asset(t, acc.ID, fmt.Sprintf("web-%s-database-1", letter)), "updated", at(), []string{"engine_version"})
		w.sync(t, w.Asset(t, acc.ID, fmt.Sprintf("db-%s-database-1", letter)), "updated", at(), []string{"engine_version"})
		for _, fam := range []string{"vpc", "subnet", "firewall"} {
			w.sync(t, w.Asset(t, acc.ID, fmt.Sprintf("db-%s-%s-2", letter, fam)), "reappeared", at(), nil)
		}
	}
	require.Equal(t, coreRows, core)

	// The tie block: ids interleave across A, B and L.
	tied := []*models.CloudAccount{w.A, w.B, w.L}
	for k := range TieRows {
		acc := tied[k%3]
		w.sync(t, w.updatable(t, acc, k/3), "updated", w.Tie, []string{fieldFor(w.updatable(t, acc, k/3), k)})
	}

	// The boundary row, between hidden rows of the deleted account.
	cAssets := w.accountAssets(w.C.ID)
	cNext := 0
	hidden := func(at time.Time) {
		w.accountDeleted(t, cAssets[cNext%len(cAssets)], at)
		cNext++
	}
	boundaryAt := w.Until.Add(-20 * 24 * time.Hour)
	for k := hiddenAround; k >= 1; k-- {
		hidden(boundaryAt.Add(-time.Duration(k) * time.Minute))
	}
	w.Boundary = w.sync(t, w.Asset(t, w.A.ID, "web-a-instance-1"), "updated", boundaryAt, []string{"status"}).ID
	for k := 1; k <= hiddenAround; k++ {
		hidden(boundaryAt.Add(time.Duration(k) * time.Minute))
	}
	for k := 1; k <= hiddenEdge; k++ {
		hidden(w.Since.Add(time.Duration(k) * time.Minute))
		hidden(w.Until.Add(-time.Duration(k) * time.Minute))
	}

	// The dense recent slice on A.
	for k := range RecentReadable {
		a := w.updatable(t, w.A, k)
		w.sync(t, a, "updated", w.Until.Add(-6*24*time.Hour+time.Duration(k)*2*time.Hour), []string{fieldFor(a, k)})
	}

	require.NoError(t, env.DB.Exec("UPDATE cloud_accounts SET deleted_at = now() WHERE id = ?", w.C.ID).Error)
	return w
}

func (w *World) letter(acc *models.CloudAccount) string {
	switch acc.ID {
	case w.A.ID:
		return "a"
	case w.B.ID:
		return "b"
	case w.L.ID:
		return "l"
	case w.G.ID:
		return "g"
	}
	return "c"
}

// seedAssets seeds, per family, a tagged "web-" and an untagged "db-" row in
// each of two locations plus one tagged, soft-deleted "web-…-gone" row. IDs
// are explicit and count per table from 1, so the same ID recurs across
// tables, families and providers.
func (w *World) seedAssets(t *testing.T, acc *models.CloudAccount) {
	t.Helper()
	letter := w.letter(acc)
	gone := w.Since.Add(-12 * time.Hour)
	for _, fam := range Families {
		table, ok := unitspec.TableOf(acc.Provider, fam)
		require.True(t, ok, "%s/%s", acc.Provider, fam)
		regions := regionsOf(acc.Provider, fam)
		type spec struct {
			name    string
			region  string
			tagged  bool
			deleted bool
		}
		specs := []spec{}
		for i, region := range regions {
			specs = append(specs, spec{fmt.Sprintf("web-%s-%s-%d", letter, fam, i+1), region, true, false},
				spec{fmt.Sprintf("db-%s-%s-%d", letter, fam, i+1), region, false, false})
		}
		specs = append(specs, spec{fmt.Sprintf("web-%s-%s-gone", letter, fam), regions[0], true, true})
		for i, s := range specs {
			w.nextID[table]++
			a := Asset{Provider: acc.Provider, Family: fam, Table: table, AccountID: acc.ID, ID: w.nextID[table], Name: s.name, Region: s.region, Tagged: s.tagged, Deleted: s.deleted}
			raw := map[string]any{"tags": `{}`}
			if s.tagged {
				raw["tags"] = `{"env":"prod"}`
			}
			if table != "aws_databases" { // the AWS database name is its identifier
				raw["name"] = s.name
			}
			if table == "aliyun_databases" && i == 0 {
				raw["tags_observed_at"] = w.Since
				a.Evidence = true
			}
			if acc.Provider == "gcp" && fam == "instance" {
				a.Zone = s.region + "-b"
			}
			row := assetstest.Row{Table: table, ID: a.ID, NativeID: s.name, Region: s.region, Zone: a.Zone, LastSeenAt: w.Since, Raw: raw}
			if s.deleted {
				row.DeletedAt = &gone
			}
			w.SeedFor(t, acc.ID, row)
			w.Assets = append(w.Assets, a)
		}
	}
}

func (w *World) accountAssets(accountID uint64) []Asset {
	var out []Asset
	for _, a := range w.Assets {
		if a.AccountID == accountID {
			out = append(out, a)
		}
	}
	return out
}

// updatable cycles through the live instance and database rows of an
// account, the only families with updated rows.
func (w *World) updatable(t *testing.T, acc *models.CloudAccount, k int) Asset {
	t.Helper()
	letter := w.letter(acc)
	names := []string{}
	for _, fam := range []string{"instance", "database"} {
		for _, prefix := range []string{"web", "db"} {
			for i := 1; i <= 2; i++ {
				names = append(names, fmt.Sprintf("%s-%s-%s-%d", prefix, letter, fam, i))
			}
		}
	}
	return w.Asset(t, acc.ID, names[k%len(names)])
}

func fieldFor(a Asset, k int) string {
	if a.Family == "database" {
		return "engine_version"
	}
	if k%2 == 0 {
		return "status"
	}
	return "addresses"
}

func (w *World) insert(t *testing.T, c models.AssetsChange) models.AssetsChange {
	t.Helper()
	c = w.InsertChange(t, c)
	w.Changes[c.ID] = c
	return c
}

func (w *World) base(a Asset, kind string, at time.Time) models.AssetsChange {
	return models.AssetsChange{CloudAccountID: a.AccountID, Provider: a.Provider, Family: a.Family, AssetRowID: a.ID, NativeID: a.Name,
		Region: a.Region, Kind: kind, ProjectionVersion: 1, ObservedAt: at.UTC().Truncate(time.Microsecond), ScopeRevision: 1}
}

// sync inserts one sync-sourced row with a run and a round.
func (w *World) sync(t *testing.T, a Asset, kind string, at time.Time, fields []string) models.AssetsChange {
	t.Helper()
	c := w.base(a, kind, at)
	c.Evidence, c.Source = "sweep", "sync"
	w.runSeq++
	run, round := w.runSeq, uint64(4000)
	trigger := []string{"cron", "manual"}[w.runSeq%2]
	c.RunID, c.RoundID, c.Trigger = &run, &round, &trigger
	switch kind {
	case "updated":
		c.ChangedFields = models.StringArray(fields)
		c.Before = datatypes.JSON(fmt.Sprintf(`{%q: "before"}`, fields[0]))
		c.After = datatypes.JSON(fmt.Sprintf(`{%q: "after"}`, fields[0]))
		prev := c.ObservedAt.Add(-time.Hour)
		c.PreviousObservedAt = &prev
	case "missing_sweep":
		c.AssetDeletedAt = &c.ObservedAt
	}
	return w.insert(t, c)
}

func (w *World) scopeRemoved(t *testing.T, a Asset, at time.Time) models.AssetsChange {
	t.Helper()
	c := w.base(a, "scope_removed", at)
	c.Evidence, c.Source = "local_scope", "scope_change"
	c.AssetDeletedAt = &c.ObservedAt
	return w.insert(t, c)
}

func (w *World) accountDeleted(t *testing.T, a Asset, at time.Time) models.AssetsChange {
	t.Helper()
	c := w.base(a, "account_deleted", at)
	c.Evidence, c.Source = "local_scope", "account_delete"
	c.AssetDeletedAt = &c.ObservedAt
	return w.insert(t, c)
}
