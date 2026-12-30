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

// cursorTuples returns the tuples behind the page cursors: older is the
// last displayed tuple when an older row exists, newer the first displayed
// tuple when a newer row exists inside the window. A page without displayed
// rows uses the request cursor seek instead, so a flag that is set always
// comes with a cursor to follow (a pruned in-window tuple is still a valid
// seek point); with no seek either, there is no cursor.
func cursorTuples(first, last, seek *Cursor, hasNewer, hasOlder bool) (older, newer *Cursor) {
	if first == nil || last == nil {
		first, last = seek, seek
	}
	if hasOlder {
		older = last
	}
	if hasNewer {
		newer = first
	}
	return older, newer
}

// pageCursors encodes cursorTuples.
func pageCursors(first, last, seek *Cursor, hasNewer, hasOlder bool) (older, newer *string) {
	o, n := cursorTuples(first, last, seek, hasNewer, hasOlder)
	encode := func(c *Cursor) *string {
		if c == nil {
			return nil
		}
		s := EncodeCursor(*c)
		return &s
	}
	return encode(o), encode(n)
}

// CursorTuples returns the tuples the page's older_cursor and newer_cursor
// encode.
func (p ChangePage) CursorTuples() (older, newer *Cursor) {
	first, last := pageBounds(p.Rows)
	return cursorTuples(first, last, p.Seek, p.HasNewer, p.HasOlder)
}
