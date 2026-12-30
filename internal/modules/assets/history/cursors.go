package history

// pageBounds returns the first and last displayed tuples of a page, nil for
// an empty page. Change and timeline pages share it.
func pageBounds(rows []ChangeRow) (first, last *Cursor) {
	if len(rows) == 0 {
		return nil, nil
	}
	f, l := rows[0], rows[len(rows)-1]
	return &Cursor{ObservedAt: f.ObservedAt, ID: f.ID}, &Cursor{ObservedAt: l.ObservedAt, ID: l.ID}
}

// pageCursors encodes the page cursors from its displayed bounds and flags:
// older_cursor is the last displayed tuple when an older row exists,
// newer_cursor the first displayed tuple when a newer row exists inside the
// window. A page without displayed rows has neither.
func pageCursors(first, last *Cursor, hasNewer, hasOlder bool) (older, newer *string) {
	if hasOlder && last != nil {
		s := EncodeCursor(*last)
		older = &s
	}
	if hasNewer && first != nil {
		s := EncodeCursor(*first)
		newer = &s
	}
	return older, newer
}
