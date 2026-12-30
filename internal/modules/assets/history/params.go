package history

import (
	"encoding/base64"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/changes"
)

const (
	defaultListSize     = 50
	defaultTimelineSize = 20
	maxSize             = 100

	defaultSpan = 7 * 24 * time.Hour
	maxSpan     = 31 * 24 * time.Hour
	maxSkew     = 5 * time.Minute
)

// Cursor tuples are bounded to 0001-01-01 .. 9999-12-31 UTC.
var (
	minCursorMicros = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
	maxCursorMicros = time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC).UnixMicro()
)

var (
	providers = []string{"aws", "aliyun", "gcp"}
	families  = []string{"instance", "vpc", "subnet", "firewall", "database"}
	sources   = []string{"sync", "scope_change", "account_delete"}
	// kinds is in canonical order; ParseKinds returns this order.
	kinds = []string{"first_seen", "updated", "missing_sweep", "reappeared", "scope_removed", "account_deleted"}
)

// Direction is the keyset seek direction relative to the cursor.
type Direction string

const (
	DirectionOlder Direction = "older"
	DirectionNewer Direction = "newer"
)

// Cursor is the (observed_at, id) keyset tuple of one change row.
type Cursor struct {
	ObservedAt time.Time
	ID         uint64
}

// EncodeCursor returns unpadded base64url of "<unix micros>.<id>".
func EncodeCursor(c Cursor) string {
	raw := strconv.FormatInt(c.ObservedAt.UnixMicro(), 10) + "." + strconv.FormatUint(c.ID, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeCursor accepts only the canonical encoding produced by EncodeCursor,
// with micros inside 0001-01-01 .. 9999-12-31 UTC and id in 1..MaxInt64.
func DecodeCursor(s string) (Cursor, error) {
	invalid := validation("invalid cursor")
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) == 0 {
		return Cursor{}, invalid
	}
	microsRaw, idRaw, ok := strings.Cut(string(b), ".")
	if !ok {
		return Cursor{}, invalid
	}
	micros, err := strconv.ParseInt(microsRaw, 10, 64)
	if err != nil || micros < minCursorMicros || micros > maxCursorMicros {
		return Cursor{}, invalid
	}
	id, err := strconv.ParseUint(idRaw, 10, 64)
	if err != nil || id == 0 || id > math.MaxInt64 {
		return Cursor{}, invalid
	}
	c := Cursor{ObservedAt: time.UnixMicro(micros).UTC(), ID: id}
	// Reject non-canonical spellings ("01", "+1", "1.05") so one tuple has
	// exactly one cursor string.
	if EncodeCursor(c) != s {
		return Cursor{}, invalid
	}
	return c, nil
}

// ParseKinds parses a comma list of change kinds, deduplicated and in
// canonical order. Unknown or empty elements are a validation error.
func ParseKinds(raw string) ([]string, error) {
	seen := map[string]bool{}
	for _, k := range strings.Split(raw, ",") {
		if !slices.Contains(kinds, k) {
			return nil, validation("invalid kind")
		}
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for _, k := range kinds {
		if seen[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

// ListFilter is the validated change-list request.
type ListFilter struct {
	SinceRaw, UntilRaw *time.Time // explicit bounds, UTC µs
	Since, Until       time.Time  // effective, set by NormalizeWindow

	Provider, Family, Source, Field string
	AccountID                       uint64
	Kinds                           []string
	Region                          *string // "global" → ""

	Cursor    *Cursor
	Direction Direction
	Size      int
}

// CursorOutsideWindow reports whether the cursor tuple lies outside the
// inclusive effective window. Such a request returns an empty page with
// both cursors null, before any SQL runs. Call it after NormalizeWindow.
func (f ListFilter) CursorOutsideWindow() bool {
	if f.Cursor == nil {
		return false
	}
	at := f.Cursor.ObservedAt
	return at.Before(f.Since) || at.After(f.Until)
}

// ParseListQuery validates every present parameter; absent ones take their
// defaults. The window is completed by NormalizeWindow once as_of is known.
func ParseListQuery(q ListQuery) (ListFilter, error) {
	f := ListFilter{Direction: DirectionOlder, Size: defaultListSize}
	var err error
	if f.SinceRaw, err = parseInstant(q.Since, "invalid since"); err != nil {
		return ListFilter{}, err
	}
	if f.UntilRaw, err = parseInstant(q.Until, "invalid until"); err != nil {
		return ListFilter{}, err
	}
	if f.Provider, err = parseEnum(q.Provider, providers, "invalid provider"); err != nil {
		return ListFilter{}, err
	}
	if q.AccountID != nil {
		id, err := strconv.ParseUint(*q.AccountID, 10, 64)
		if err != nil || id == 0 || id > math.MaxInt64 {
			return ListFilter{}, validation("invalid account_id")
		}
		f.AccountID = id
	}
	if f.Family, err = parseEnum(q.Family, families, "invalid family"); err != nil {
		return ListFilter{}, err
	}
	if q.Kind != nil {
		if f.Kinds, err = ParseKinds(*q.Kind); err != nil {
			return ListFilter{}, err
		}
	}
	if f.Source, err = parseEnum(q.Source, sources, "invalid source"); err != nil {
		return ListFilter{}, err
	}
	if q.Region != nil {
		region := *q.Region
		switch region {
		case "":
			return ListFilter{}, validation("invalid region")
		case "global":
			region = ""
		}
		f.Region = &region
	}
	if q.Field != nil {
		// field requires family and must be one of its Projection v1 fields.
		if f.Family == "" || !slices.Contains(changes.Fields(f.Family), *q.Field) {
			return ListFilter{}, validation("invalid field")
		}
		f.Field = *q.Field
	}
	if f.Cursor, f.Direction, f.Size, err = parsePaging(q.Cursor, q.Direction, q.Size, defaultListSize); err != nil {
		return ListFilter{}, err
	}
	return f, nil
}

// NormalizeWindow sets the effective window: a missing until is as_of, a
// missing since is the effective until − 7 days. The window must satisfy
// since < until, until − since ≤ 31 days and until ≤ as_of + 5 minutes.
func NormalizeWindow(f *ListFilter, asOf time.Time) error {
	asOf = asOf.UTC().Truncate(time.Microsecond)
	f.Until = asOf
	if f.UntilRaw != nil {
		f.Until = *f.UntilRaw
	}
	f.Since = f.Until.Add(-defaultSpan)
	if f.SinceRaw != nil {
		f.Since = *f.SinceRaw
	}
	switch {
	case !f.Since.Before(f.Until):
		return validation("since must be before until")
	case f.Until.Sub(f.Since) > maxSpan:
		return validation("window exceeds 31 days")
	case f.Until.After(asOf.Add(maxSkew)):
		return validation("until is in the future")
	}
	return nil
}

// TimelineParams is the validated timeline request.
type TimelineParams struct {
	Cursor    *Cursor
	Direction Direction
	Size      int
}

// ParseTimelineQuery validates the timeline paging parameters (size default
// 20, 1..100; direction default older).
func ParseTimelineQuery(q TimelineQuery) (TimelineParams, error) {
	c, d, size, err := parsePaging(q.Cursor, q.Direction, q.Size, defaultTimelineSize)
	if err != nil {
		return TimelineParams{}, err
	}
	return TimelineParams{Cursor: c, Direction: d, Size: size}, nil
}

// parsePaging validates the shared cursor, direction and size parameters.
func parsePaging(cursor, direction, size *string, defaultSize int) (*Cursor, Direction, int, error) {
	var c *Cursor
	if cursor != nil {
		decoded, err := DecodeCursor(*cursor)
		if err != nil {
			return nil, "", 0, err
		}
		c = &decoded
	}
	d := DirectionOlder
	if direction != nil {
		switch Direction(*direction) {
		case DirectionOlder, DirectionNewer:
			d = Direction(*direction)
		default:
			return nil, "", 0, validation("invalid direction")
		}
	}
	n := defaultSize
	if size != nil {
		v, err := strconv.ParseUint(*size, 10, 64)
		if err != nil || v < 1 || v > maxSize {
			return nil, "", 0, validation("invalid size")
		}
		n = int(v)
	}
	return c, d, n, nil
}

// parseInstant parses an RFC 3339 bound, normalized to UTC and truncated to
// microseconds. Absent is nil.
func parseInstant(raw *string, message string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, *raw)
	if err != nil {
		return nil, validation(message)
	}
	t = t.UTC().Truncate(time.Microsecond)
	return &t, nil
}

// parseEnum returns "" when absent and the value when it is allowed.
func parseEnum(raw *string, allowed []string, message string) (string, error) {
	if raw == nil {
		return "", nil
	}
	if !slices.Contains(allowed, *raw) {
		return "", validation(message)
	}
	return *raw, nil
}

func validation(message string) error {
	return apperr.New(apperr.CodeValidation, "common.validation", message)
}
