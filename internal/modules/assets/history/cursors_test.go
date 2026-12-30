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

	older, newer := pageCursors(first, last, nil, true, true)
	require.Equal(t, EncodeCursor(*last), *older)
	require.Equal(t, EncodeCursor(*first), *newer)

	older, newer = pageCursors(first, last, nil, false, false)
	require.Nil(t, older)
	require.Nil(t, newer)

	older, newer = pageCursors(first, last, nil, true, false)
	require.Nil(t, older, "older_cursor needs an older row")
	require.Equal(t, EncodeCursor(*first), *newer)

	first, last = pageBounds(nil)
	require.Nil(t, first)
	require.Nil(t, last)
	older, newer = pageCursors(first, last, nil, true, true)
	require.Nil(t, older, "an empty page without a seek has no cursor")
	require.Nil(t, newer)

	seek := &Cursor{ObservedAt: at, ID: 5}
	older, newer = pageCursors(nil, nil, seek, true, false)
	require.Nil(t, older)
	require.Equal(t, EncodeCursor(*seek), *newer, "an empty page hands out its seek for a set flag")
	older, newer = pageCursors(nil, nil, seek, false, true)
	require.Equal(t, EncodeCursor(*seek), *older)
	require.Nil(t, newer)
	first, last = pageBounds(rows)
	older, newer = pageCursors(first, last, seek, true, true)
	require.Equal(t, EncodeCursor(Cursor{ObservedAt: at, ID: 9}), *newer, "displayed rows win over the seek")
	require.Equal(t, EncodeCursor(Cursor{ObservedAt: at.Add(-time.Second), ID: 4}), *older)
}
