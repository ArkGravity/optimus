//go:build dbtest

package history_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

// list runs one change-list read in its own ReadTx and returns the page
// with the transaction's as_of.
func list(t *testing.T, gdb *gorm.DB, g scope.Grants, f history.ListFilter) (history.ChangePage, time.Time) {
	t.Helper()
	repo := history.NewRepo(gdb)
	var page history.ChangePage
	var asOf time.Time
	require.NoError(t, repo.ReadTx(context.Background(), func(tx *gorm.DB, at time.Time) error {
		asOf = at
		var err error
		page, err = repo.ListChangesTx(context.Background(), tx, g, at, f)
		return err
	}))
	return page, asOf
}

func ids(p history.ChangePage) []uint64 {
	out := make([]uint64, len(p.Rows))
	for i, r := range p.Rows {
		out[i] = r.ID
	}
	return out
}

func tupleOf(r history.ChangeRow) *history.Cursor {
	return &history.Cursor{ObservedAt: r.ObservedAt, ID: r.ID}
}

// checkPage reads the page f asks for and compares IDs and both flags with
// the slice of the oracle result all.
func checkPage(t *testing.T, w *historyworld.World, g scope.Grants, all []uint64, f history.ListFilter, label string) history.ChangePage {
	t.Helper()
	got, asOf := list(t, w.DB, g, f)
	want, older, newer := historyworld.ExpectPage(t, w, all, f, asOf)
	require.Equal(t, want, ids(got), label)
	require.Equal(t, older, got.HasOlder, label+": HasOlder")
	require.Equal(t, newer, got.HasNewer, label+": HasNewer")
	return got
}

// walk pages f older from the first page to the last, then back with newer
// from the last page's first tuple to page one, comparing every page with
// the oracle. It returns the forward pages and checks that the reversed
// return walk equals them.
func walk(t *testing.T, w *historyworld.World, g scope.Grants, f history.ListFilter, label string) [][]uint64 {
	t.Helper()
	all := historyworld.Oracle(t, w, g, f, time.Now())
	f.Cursor, f.Direction = nil, history.DirectionOlder
	var forward [][]uint64
	var last history.ChangePage
	for i := 0; ; i++ {
		require.Less(t, i, 200, label+": runaway walk")
		last = checkPage(t, w, g, all, f, label)
		forward = append(forward, ids(last))
		if !last.HasOlder {
			break
		}
		f.Cursor = tupleOf(last.Rows[len(last.Rows)-1])
	}
	var flat []uint64
	for _, p := range forward {
		flat = append(flat, p...)
	}
	require.Equal(t, all, append([]uint64{}, flat...), label+": forward walk covers the oracle")
	if len(last.Rows) == 0 {
		return forward
	}
	back := [][]uint64{ids(last)}
	f.Direction = history.DirectionNewer
	page := last
	for page.HasNewer {
		require.Less(t, len(back), 200, label+": runaway return walk")
		f.Cursor = tupleOf(page.Rows[0])
		page = checkPage(t, w, g, all, f, label+" (newer)")
		back = append(back, ids(page))
	}
	for i, j := 0, len(back)-1; i < j; i, j = i+1, j-1 {
		back[i], back[j] = back[j], back[i]
	}
	require.Equal(t, forward, back, label+": the reversed return walk equals the forward walk")
	return forward
}

// captureLogger keeps the interpolated SQL of every statement.
type captureLogger struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *captureLogger) LogMode(logger.LogLevel) logger.Interface { return c }
func (c *captureLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, sql)
	c.mu.Unlock()
}
func (c *captureLogger) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

// captured returns a session of gdb whose statements land in the logger.
func captured(gdb *gorm.DB) (*gorm.DB, *captureLogger) {
	c := &captureLogger{Interface: logger.Discard}
	return gdb.Session(&gorm.Session{Logger: c}), c
}

// naming returns the statements that mention any of the names.
func naming(sqls []string, names ...string) []string {
	var out []string
	for _, s := range sqls {
		for _, n := range names {
			if strings.Contains(s, n) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}
