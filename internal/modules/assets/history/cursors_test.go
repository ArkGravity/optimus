package history

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPageCursorsExactTuples(t *testing.T) {
	at := time.Date(2026, 12, 30, 10, 0, 0, 123456000, time.UTC)
	rows := []ChangeRow{{ID: 9, ObservedAt: at}, {ID: 4, ObservedAt: at.Add(-time.Second)}}
	first, last := pageBounds(rows)
	require.Equal(t, &Cursor{ObservedAt: at, ID: 9}, first)
	require.Equal(t, &Cursor{ObservedAt: at.Add(-time.Second), ID: 4}, last)

	older, newer := pageCursors(first, last, true, true)
	require.Equal(t, EncodeCursor(*last), *older)
	require.Equal(t, EncodeCursor(*first), *newer)

	older, newer = pageCursors(first, last, false, false)
	require.Nil(t, older)
	require.Nil(t, newer)

	older, newer = pageCursors(first, last, true, false)
	require.Nil(t, older, "older_cursor needs an older row")
	require.Equal(t, EncodeCursor(*first), *newer)

	first, last = pageBounds(nil)
	require.Nil(t, first)
	require.Nil(t, last)
	older, newer = pageCursors(first, last, true, true)
	require.Nil(t, older, "an empty page has no displayed tuple")
	require.Nil(t, newer)
}
