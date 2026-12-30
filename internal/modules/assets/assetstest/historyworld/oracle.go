//go:build dbtest

package historyworld

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/query"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// Oracle returns the IDs of the change rows the read rule allows, in display
// order (observed_at DESC, id DESC), for the whole window of f; the cursor,
// direction and size are ignored (see ExpectPage). It shares no code with
// the change-list read: it loads every change row in plain SQL, keeps a row
// when query.Find<Family>(g, key, true) succeeds and applies the window and
// the client filters in Go.
func Oracle(t *testing.T, w *World, g scope.Grants, f history.ListFilter, asOf time.Time) []uint64 {
	t.Helper()
	require.NoError(t, history.NormalizeWindow(&f, asOf))
	var all []models.AssetsChange
	require.NoError(t, w.DB.Raw("SELECT * FROM assets_changes").Scan(&all).Error)
	repo := query.NewRepo(w.DB)
	readable := map[string]bool{}
	var kept []models.AssetsChange
	for _, c := range all {
		key := w.KeyOf(c)
		ok, seen := readable[key]
		if !seen {
			ok = find(t, repo, g, c.Family, key)
			readable[key] = ok
		}
		if ok && matches(c, f) {
			kept = append(kept, c)
		}
	}
	slices.SortFunc(kept, func(a, b models.AssetsChange) int {
		if c := b.ObservedAt.Compare(a.ObservedAt); c != 0 {
			return c
		}
		return compareID(b.ID, a.ID)
	})
	out := make([]uint64, len(kept))
	for i, c := range kept {
		out[i] = c.ID
	}
	return out
}

func compareID(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func find(t *testing.T, repo *query.Repo, g scope.Grants, family, key string) bool {
	t.Helper()
	ctx := context.Background()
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
		t.Fatalf("historyworld: unknown family %q", family)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false
	}
	require.NoError(t, err, key)
	return true
}

func matches(c models.AssetsChange, f history.ListFilter) bool {
	at := c.ObservedAt
	switch {
	case at.Before(f.Since) || at.After(f.Until):
		return false
	case f.Provider != "" && c.Provider != f.Provider:
		return false
	case f.AccountID != 0 && c.CloudAccountID != f.AccountID:
		return false
	case f.Family != "" && c.Family != f.Family:
		return false
	case len(f.Kinds) > 0 && !slices.Contains(f.Kinds, c.Kind):
		return false
	case f.Source != "" && c.Source != f.Source:
		return false
	case f.Region != nil && c.Region != *f.Region:
		return false
	case f.Field != "" && (c.Kind != "updated" || !slices.Contains(c.ChangedFields, f.Field)):
		return false
	}
	return true
}

// Tuple is the keyset tuple of an inserted change row (pruned rows keep
// theirs).
func (w *World) Tuple(id uint64) history.Cursor {
	c, ok := w.Changes[id]
	if !ok {
		panic("historyworld: unknown change id")
	}
	return history.Cursor{ObservedAt: c.ObservedAt, ID: c.ID}
}

func less(a, b history.Cursor) bool {
	if !a.ObservedAt.Equal(b.ObservedAt) {
		return a.ObservedAt.Before(b.ObservedAt)
	}
	return a.ID < b.ID
}

// ExpectPage cuts the page f asks for out of an Oracle result: the first
// page (no cursor) is older with no newer row; older takes the size rows
// below the cursor, newer the size rows above it (still displayed newest
// first); the opposite flag reports any row beyond the displayed boundary. A cursor
// outside the normalized window gives an empty page with both flags false.
func ExpectPage(t *testing.T, w *World, all []uint64, f history.ListFilter, asOf time.Time) (ids []uint64, hasOlder, hasNewer bool) {
	t.Helper()
	require.NoError(t, history.NormalizeWindow(&f, asOf))
	ids = []uint64{}
	if f.Cursor == nil {
		n := min(f.Size, len(all))
		return append(ids, all[:n]...), len(all) > f.Size, false
	}
	if f.CursorOutsideWindow() {
		return ids, false, false
	}
	var below, above []uint64
	for _, id := range all {
		switch tuple := w.Tuple(id); {
		case less(tuple, *f.Cursor):
			below = append(below, id)
		case less(*f.Cursor, tuple):
			above = append(above, id)
		}
	}
	// The flag opposite to the seek reports a row beyond the displayed
	// boundary: the cursor row itself counts when it still exists. An empty
	// page looks beyond the cursor.
	if f.Direction == history.DirectionNewer {
		start := max(0, len(above)-f.Size)
		ids = append(ids, above[start:]...)
		hasOlder = len(below) > 0
		if len(ids) > 0 {
			hasOlder = slices.Index(all, ids[len(ids)-1]) < len(all)-1
		}
		return ids, hasOlder, len(above) > f.Size
	}
	n := min(f.Size, len(below))
	ids = append(ids, below[:n]...)
	hasNewer = len(above) > 0
	if n > 0 {
		hasNewer = slices.Index(all, ids[0]) > 0
	}
	return ids, len(below) > f.Size, hasNewer
}

// GrantCase is one grant shape of the matrix. Family, when set, is the
// client family filter the shape runs with.
type GrantCase struct {
	Name   string
	Grants scope.Grants
	Family string
}

var (
	allFamilies = []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyFirewall, scope.FamilyDatabase}
	prod        = map[string]string{"env": "prod"}
)

// Matrix is the Phase 0 grant matrix over the world's accounts.
func (w *World) Matrix() []GrantCase {
	read := func(rs ...scope.ReadGrant) scope.Grants { return scope.Grants{Read: rs} }
	whole := func(id uint64) scope.ReadGrant {
		return scope.ReadGrant{PolicyID: 100 + id, AccountID: id, Families: allFamilies}
	}
	return []GrantCase{
		{Name: "none", Grants: scope.Grants{}},
		{Name: "one account", Grants: read(scope.ReadGrant{PolicyID: 1, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}})},
		{Name: "all accounts", Grants: read(scope.ReadGrant{PolicyID: 2, AllAccounts: true, Families: allFamilies})},
		{Name: "regional", Grants: read(scope.ReadGrant{PolicyID: 3, AllAccounts: true, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork, scope.FamilyDatabase}, Regions: []string{"eu-west-1", "cn-hangzhou", "europe-west1"}})},
		{Name: "name glob", Grants: read(scope.ReadGrant{PolicyID: 4, AccountID: w.A.ID, Families: allFamilies, NamePattern: "web-*"})},
		{Name: "tag exact", Grants: read(scope.ReadGrant{PolicyID: 5, AllAccounts: true, Families: allFamilies, TagExact: prod})},
		{Name: "tag present", Grants: read(scope.ReadGrant{PolicyID: 6, AccountID: w.B.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyDatabase}, TagPresent: []string{"env"}})},
		{Name: "aliyun database evidence", Grants: read(scope.ReadGrant{PolicyID: 7, AccountID: w.L.ID, Families: []scope.Family{scope.FamilyDatabase}, TagExact: prod})},
		{Name: "whole account", Grants: read(whole(w.A.ID))},
		{Name: "action-only", Grants: scope.Grants{Actions: []scope.ActionGrant{{PolicyID: 8, AllAccounts: true, Action: scope.ActionManage}}}},
		{Name: "irrelevant family", Grants: read(scope.ReadGrant{PolicyID: 9, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyDatabase}}), Family: "vpc"},
		{Name: "split grants cover A", Grants: read(
			scope.ReadGrant{PolicyID: 10, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyInstance, scope.FamilyNetwork}},
			scope.ReadGrant{PolicyID: 11, AccountID: w.A.ID, Families: []scope.Family{scope.FamilyFirewall, scope.FamilyDatabase}})},
		{Name: "whole A plus partial B", Grants: read(whole(w.A.ID), scope.ReadGrant{PolicyID: 12, AccountID: w.B.ID, Families: []scope.Family{scope.FamilyInstance}, Regions: []string{"us-east-1"}})},
		{Name: "system", Grants: scope.System()},
	}
}

// Window returns a filter over W = [Since, Until] with the given size.
func (w *World) Window(size int) history.ListFilter {
	since, until := w.Since, w.Until
	return history.ListFilter{SinceRaw: &since, UntilRaw: &until, Direction: history.DirectionOlder, Size: size}
}
