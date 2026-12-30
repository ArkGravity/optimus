//go:build dbtest

package history_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestChangeListPageSequenceBothDirections(t *testing.T) {
	w := historyworld.Build(t)
	f := w.Window(7)
	all := historyworld.Oracle(t, w, scope.System(), f, time.Now())
	require.Len(t, all, historyworld.ReadableInWindow)

	// walk checks every page and the reversed return walk against the oracle.
	pages := walk(t, w, scope.System(), f, "system")
	require.Len(t, pages, 22)
	require.Len(t, pages[21], 3)

	// The flags of the forward pages, re-read directly.
	f.Cursor = nil
	for i := range pages {
		page, _ := list(t, w.DB, scope.System(), f)
		require.Equal(t, pages[i], ids(page))
		require.Equal(t, i > 0, page.HasNewer, "page %d HasNewer", i+1)
		require.Equal(t, i < 21, page.HasOlder, "page %d HasOlder", i+1)
		f.Cursor = tupleOf(page.Rows[len(page.Rows)-1])
	}
	for _, p := range pages {
		for i := 1; i < len(p); i++ {
			a, b := w.Tuple(p[i-1]), w.Tuple(p[i])
			require.True(t, a.ObservedAt.After(b.ObservedAt) || (a.ObservedAt.Equal(b.ObservedAt) && a.ID > b.ID), "rows stay descending inside a page")
		}
	}
}

// drain pages from f in its direction until the far end and returns the
// rows in display order, checking each page against the oracle.
func drain(t *testing.T, w *historyworld.World, g scope.Grants, f history.ListFilter) []uint64 {
	t.Helper()
	all := historyworld.Oracle(t, w, g, f, time.Now())
	var pages [][]uint64
	for i := 0; ; i++ {
		require.Less(t, i, 100)
		page := checkPage(t, w, g, all, f, "drain")
		pages = append(pages, ids(page))
		more := page.HasOlder
		if f.Direction == history.DirectionNewer {
			more = page.HasNewer
		}
		if !more {
			break
		}
		if f.Direction == history.DirectionNewer {
			f.Cursor = tupleOf(page.Rows[0])
		} else {
			f.Cursor = tupleOf(page.Rows[len(page.Rows)-1])
		}
	}
	if f.Direction == history.DirectionNewer {
		for i, j := 0, len(pages)-1; i < j; i, j = i+1, j-1 {
			pages[i], pages[j] = pages[j], pages[i]
		}
	}
	var out []uint64
	for _, p := range pages {
		out = append(out, p...)
	}
	return out
}

func requireUnique(t *testing.T, ids []uint64) {
	t.Helper()
	seen := map[uint64]bool{}
	for _, id := range ids {
		require.False(t, seen[id], "duplicate row %d", id)
		seen[id] = true
	}
}

func TestChangeListCursorOfPrunedRowContinues(t *testing.T) {
	w := historyworld.Build(t)
	g := scope.System()
	f := w.Window(7)
	all := historyworld.Oracle(t, w, g, f, time.Now())
	pruned := all[3*7-1] // the last row of page 3
	require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE id = ?", pruned).Error)
	remaining := historyworld.Oracle(t, w, g, f, time.Now())
	require.Len(t, remaining, len(all)-1)

	f.Cursor = &history.Cursor{ObservedAt: w.Tuple(pruned).ObservedAt, ID: pruned}
	older := drain(t, w, g, f)
	f.Direction = history.DirectionNewer
	newer := drain(t, w, g, f)
	got := append(append([]uint64{}, newer...), older...)
	requireUnique(t, got)
	require.Equal(t, remaining, got, "the pruned tuple still splits the sequence exactly")
	require.Equal(t, all[3*7:], older)
	require.Equal(t, all[:3*7-1], newer)
}

func TestChangeListPruneBetweenPagesNeverDuplicates(t *testing.T) {
	w := historyworld.Build(t)
	g := scope.System()
	f := w.Window(7)
	original := historyworld.Oracle(t, w, g, f, time.Now())
	var seen []uint64
	prunedAhead := map[uint64]bool{}
	for i := 0; ; i++ {
		require.Less(t, i, 100)
		page, _ := list(t, w.DB, g, f)
		require.LessOrEqual(t, len(page.Rows), 7)
		seen = append(seen, ids(page)...)
		if !page.HasOlder {
			break
		}
		last := page.Rows[len(page.Rows)-1]
		f.Cursor = tupleOf(last)
		// Prune one row ahead of the walk (alternately the next row and a
		// later one) and one row behind it.
		var ahead []uint64
		for _, id := range historyworld.Oracle(t, w, g, f, time.Now()) {
			if tu := w.Tuple(id); tu.ObservedAt.Before(last.ObservedAt) || (tu.ObservedAt.Equal(last.ObservedAt) && id < last.ID) {
				ahead = append(ahead, id)
			}
		}
		if len(ahead) > 0 {
			target := ahead[min(len(ahead)-1, (i%2)*4)]
			prunedAhead[target] = true
			require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE id = ?", target).Error)
		}
		require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE id = ?", page.Rows[0].ID).Error)
	}
	requireUnique(t, seen)
	var want []uint64
	for _, id := range original {
		if !prunedAhead[id] {
			want = append(want, id)
		}
	}
	require.Equal(t, want, seen, "pages only get shorter")
}

func TestChangeListCursorOutsideWindowEmpty(t *testing.T) {
	w := historyworld.Build(t)
	session, logs := captured(w.DB)
	below := &history.Cursor{ObservedAt: w.Since.Add(-time.Second), ID: 1}
	above := &history.Cursor{ObservedAt: w.Until.Add(time.Second), ID: 1}
	for name, c := range map[string]struct {
		cursor    *history.Cursor
		direction history.Direction
	}{
		"older below since": {below, history.DirectionOlder},
		"newer below since": {below, history.DirectionNewer},
		"older above until": {above, history.DirectionOlder},
		"newer above until": {above, history.DirectionNewer},
	} {
		t.Run(name, func(t *testing.T) {
			logs.take()
			f := w.Window(7)
			f.Cursor, f.Direction = c.cursor, c.direction
			page, _ := list(t, session, scope.System(), f)
			require.Equal(t, history.ChangePage{Rows: []history.ChangeRow{}, Seek: c.cursor}, page)
			older, newer := page.CursorTuples()
			require.Nil(t, older)
			require.Nil(t, newer)
			require.Empty(t, naming(logs.take(), historyTables()...), "no SQL runs for a cursor outside the window")
		})
	}
}

func TestChangeListInclusiveBounds(t *testing.T) {
	w := historyworld.Build(t)
	since := w.Tuple(w.Boundary).ObservedAt
	until := w.Tie
	f := history.ListFilter{SinceRaw: &since, UntilRaw: &until, Direction: history.DirectionOlder, Size: 100}
	got := walk(t, w, scope.System(), f, "bounds")
	var flat []uint64
	for _, p := range got {
		flat = append(flat, p...)
	}
	require.Contains(t, flat, w.Boundary, "a row at exactly since is returned")
	tied := 0
	for _, id := range flat {
		if w.Tuple(id).ObservedAt.Equal(until) {
			tied++
		}
	}
	require.Equal(t, historyworld.TieRows, tied, "rows at exactly until are returned")
}

func TestChangeListEmptyCursorPageKeepsItsWayBack(t *testing.T) {
	w := historyworld.Build(t)
	g := scope.System()
	f := w.Window(7)
	all := historyworld.Oracle(t, w, g, f, time.Now())
	for range 2 {
		page, _ := list(t, w.DB, g, f)
		f.Cursor, _ = page.CursorTuples()
		require.NotNil(t, f.Cursor)
	}
	third, _ := list(t, w.DB, g, f)
	require.Equal(t, all[14:21], ids(third))
	olderCursor, _ := third.CursorTuples()
	require.NotNil(t, olderCursor)

	// Every row older than older_cursor is pruned before the next request.
	require.NoError(t, w.DB.Exec("DELETE FROM assets_changes WHERE (observed_at, id) < (?, ?)", olderCursor.ObservedAt, olderCursor.ID).Error)
	f.Cursor = olderCursor
	empty, _ := list(t, w.DB, g, f)
	require.Empty(t, empty.Rows)
	require.False(t, empty.HasOlder)
	require.True(t, empty.HasNewer)
	older, newer := empty.CursorTuples()
	require.Nil(t, older)
	require.Equal(t, olderCursor, newer, "the empty page hands back its request tuple as newer_cursor")

	f.Cursor, f.Direction = newer, history.DirectionNewer
	back, _ := list(t, w.DB, g, f)
	// The seek tuple is the last row of page 3, so the newer page is the
	// seven rows strictly above it.
	require.Equal(t, all[13:20], ids(back), "newer_cursor leads back to the rows above the empty page")
	remaining := historyworld.Oracle(t, w, g, f, time.Now())
	want, wantOlder, wantNewer := historyworld.ExpectPage(t, w, remaining, f, time.Now())
	require.Equal(t, want, ids(back))
	require.Equal(t, wantOlder, back.HasOlder)
	require.Equal(t, wantNewer, back.HasNewer)
	require.True(t, back.HasNewer)
	require.True(t, back.HasOlder, "the seek row itself remains older")
}

func TestChangeListCursorRowCountsBeyondPage(t *testing.T) {
	w := historyworld.Build(t)
	g := scope.System()
	f := w.Window(3)
	all := historyworld.Oracle(t, w, g, f, time.Now())
	// The cursor rows are the newest and the oldest rows: only the cursor row
	// itself lies beyond the page, and it still sets the opposite flag.
	newest, oldest := w.Tuple(all[0]), w.Tuple(all[len(all)-1])
	f.Cursor = &newest
	older := checkPage(t, w, g, all, f, "older from the newest row")
	require.True(t, older.HasNewer)
	_, newer := older.CursorTuples()
	require.Equal(t, all[1], newer.ID)
	require.True(t, w.Tuple(all[1]).ObservedAt.Equal(newer.ObservedAt))

	f.Cursor, f.Direction = &oldest, history.DirectionNewer
	page := checkPage(t, w, g, all, f, "newer from the oldest row")
	require.True(t, page.HasOlder)
	back, _ := page.CursorTuples()
	f.Cursor, f.Direction = back, history.DirectionOlder
	last := checkPage(t, w, g, all, f, "older back to the oldest row")
	require.Equal(t, []uint64{all[len(all)-1]}, ids(last))
}
