package history

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

func requireValidation(t *testing.T, err error, msgAndArgs ...any) {
	t.Helper()
	require.Error(t, err, msgAndArgs...)
	be, ok := apperr.AsBiz(err)
	require.True(t, ok, "%v", err)
	require.Equal(t, apperr.CodeValidation, be.Code, msgAndArgs...)
	require.Equal(t, "common.validation", be.MessageKey, msgAndArgs...)
}

func sp(s string) *string { return &s }

func rawCursor(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestCursorRoundTrip(t *testing.T) {
	cases := []Cursor{
		{ObservedAt: time.Date(2026, 12, 29, 10, 0, 0, 123456000, time.UTC), ID: 1},
		{ObservedAt: time.Date(2026, 12, 29, 10, 0, 0, 999999000, time.UTC), ID: math.MaxInt64},
		{ObservedAt: time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC), ID: 7},
	}
	for _, c := range cases {
		s := EncodeCursor(c)
		require.NotContains(t, s, "=")
		require.NotContains(t, s, "+")
		require.NotContains(t, s, "/")
		got, err := DecodeCursor(s)
		require.NoError(t, err, s)
		require.True(t, c.ObservedAt.Equal(got.ObservedAt), "%v != %v", c.ObservedAt, got.ObservedAt)
		require.Equal(t, time.UTC, got.ObservedAt.Location())
		require.Equal(t, c.ID, got.ID)
	}

	// Encoding truncates to microseconds.
	got, err := DecodeCursor(EncodeCursor(Cursor{ObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 1999, time.UTC), ID: 3}))
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 1000, time.UTC), got.ObservedAt)

	// Pre-epoch and first microsecond of year 1 are valid tuples.
	got, err = DecodeCursor(rawCursor("-1.5"))
	require.NoError(t, err)
	require.Equal(t, time.Date(1969, 12, 31, 23, 59, 59, 999999000, time.UTC), got.ObservedAt)
	require.Equal(t, uint64(5), got.ID)
	require.Equal(t, rawCursor("-1.5"), EncodeCursor(got))

	got, err = DecodeCursor(rawCursor("-62135596800000000.5"))
	require.NoError(t, err)
	require.Equal(t, time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), got.ObservedAt)
	require.Equal(t, rawCursor("-62135596800000000.5"), EncodeCursor(got))
}

func TestDecodeCursorMalformed(t *testing.T) {
	beyond := strconv.FormatInt(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro(), 10)
	require.Contains(t, base64.URLEncoding.EncodeToString([]byte("1.55")), "=")
	_, err := DecodeCursor(rawCursor("1.55"))
	require.NoError(t, err, "unpadded control")
	for _, s := range []string{
		"",
		"!!",
		base64.URLEncoding.EncodeToString([]byte("1.55")), // padded "MS41NQ=="
		rawCursor("abc"),
		rawCursor("1.0"),
		rawCursor("1.-5"),
		rawCursor("1.5.6"),
		rawCursor("1.9223372036854775808"),
		rawCursor("-62135596800000001.5"),
		rawCursor(beyond + ".5"),
		rawCursor("01.5"),
		rawCursor("+1.5"),
		rawCursor("1.05"),
		rawCursor(".5"),
		rawCursor("1."),
	} {
		_, err := DecodeCursor(s)
		require.Error(t, err, s)
	}
}

func TestParseKinds(t *testing.T) {
	got, err := ParseKinds("updated,first_seen,updated")
	require.NoError(t, err)
	require.Equal(t, []string{"first_seen", "updated"}, got)

	got, err = ParseKinds("account_deleted")
	require.NoError(t, err)
	require.Equal(t, []string{"account_deleted"}, got)

	got, err = ParseKinds("account_deleted,scope_removed,reappeared,missing_sweep,updated,first_seen")
	require.NoError(t, err)
	require.Equal(t, []string{"first_seen", "updated", "missing_sweep", "reappeared", "scope_removed", "account_deleted"}, got)

	for _, raw := range []string{"deleted", "updated,,first_seen", ",", ""} {
		_, err := ParseKinds(raw)
		requireValidation(t, err, raw)
	}
}

func TestParseListQueryPresence(t *testing.T) {
	f, err := ParseListQuery(ListQuery{})
	require.NoError(t, err)
	require.Equal(t, 50, f.Size)
	require.Equal(t, uint64(0), f.AccountID)
	require.Equal(t, DirectionOlder, f.Direction)
	require.Nil(t, f.Cursor)
	require.Nil(t, f.Kinds)
	require.Nil(t, f.Region)
	require.Nil(t, f.SinceRaw)
	require.Nil(t, f.UntilRaw)

	for s, want := range map[string]int{"1": 1, "100": 100} {
		f, err := ParseListQuery(ListQuery{Size: sp(s)})
		require.NoError(t, err, s)
		require.Equal(t, want, f.Size)
	}
	for _, s := range []string{"0", "101", "-1", "x", ""} {
		_, err := ParseListQuery(ListQuery{Size: sp(s)})
		requireValidation(t, err, "size="+s)
	}

	for _, s := range []string{"0", "-3", "9223372036854775808", "x", ""} {
		_, err := ParseListQuery(ListQuery{AccountID: sp(s)})
		requireValidation(t, err, "account_id="+s)
	}
	f, err = ParseListQuery(ListQuery{AccountID: sp("9223372036854775807")})
	require.NoError(t, err)
	require.Equal(t, uint64(math.MaxInt64), f.AccountID)

	f, err = ParseListQuery(ListQuery{Direction: sp("newer")})
	require.NoError(t, err)
	require.Equal(t, DirectionNewer, f.Direction)
	for _, s := range []string{"sideways", "", "OLDER"} {
		_, err := ParseListQuery(ListQuery{Direction: sp(s)})
		requireValidation(t, err, "direction="+s)
	}

	c := Cursor{ObservedAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), ID: 9}
	f, err = ParseListQuery(ListQuery{Cursor: sp(EncodeCursor(c))})
	require.NoError(t, err)
	require.Equal(t, &c, f.Cursor)
	_, err = ParseListQuery(ListQuery{Cursor: sp("!!")})
	requireValidation(t, err, "cursor")

	for _, s := range []string{"yesterday", "", "2026-12-29"} {
		_, err := ParseListQuery(ListQuery{Since: sp(s)})
		requireValidation(t, err, "since="+s)
		_, err = ParseListQuery(ListQuery{Until: sp(s)})
		requireValidation(t, err, "until="+s)
	}
	_, err = ParseListQuery(ListQuery{Kind: sp("bogus")})
	requireValidation(t, err, "kind")
}

func TestParseListQueryRules(t *testing.T) {
	for name, q := range map[string]ListQuery{
		"provider azure":          {Provider: sp("azure")},
		"provider empty":          {Provider: sp("")},
		"family bucket":           {Family: sp("bucket")},
		"source manual":           {Source: sp("manual")},
		"field without family":    {Field: sp("status")},
		"field on vpc":            {Field: sp("status"), Family: sp("vpc")},
		"field of other family":   {Field: sp("engine_version"), Family: sp("instance")},
		"region empty":            {Region: sp("")},
		"field empty with family": {Field: sp(""), Family: sp("instance")},
	} {
		_, err := ParseListQuery(q)
		requireValidation(t, err, name)
	}

	f, err := ParseListQuery(ListQuery{Region: sp("global")})
	require.NoError(t, err)
	require.Equal(t, sp(""), f.Region)

	f, err = ParseListQuery(ListQuery{Region: sp("eu-west-1")})
	require.NoError(t, err)
	require.Equal(t, sp("eu-west-1"), f.Region)

	f, err = ParseListQuery(ListQuery{
		Provider: sp("gcp"), Family: sp("database"), Field: sp("engine_version"),
		Source: sp("account_delete"), Kind: sp("updated"),
	})
	require.NoError(t, err)
	require.Equal(t, "gcp", f.Provider)
	require.Equal(t, "database", f.Family)
	require.Equal(t, "engine_version", f.Field)
	require.Equal(t, "account_delete", f.Source)
	require.Equal(t, []string{"updated"}, f.Kinds)

	for _, p := range []string{"aws", "aliyun", "gcp"} {
		_, err := ParseListQuery(ListQuery{Provider: sp(p)})
		require.NoError(t, err, p)
	}
	for _, fam := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		_, err := ParseListQuery(ListQuery{Family: sp(fam)})
		require.NoError(t, err, fam)
	}
	for _, s := range []string{"sync", "scope_change", "account_delete"} {
		_, err := ParseListQuery(ListQuery{Source: sp(s)})
		require.NoError(t, err, s)
	}
}

func TestParseTimelineQuery(t *testing.T) {
	p, err := ParseTimelineQuery(TimelineQuery{})
	require.NoError(t, err)
	require.Equal(t, TimelineParams{Direction: DirectionOlder, Size: 20}, p)

	p, err = ParseTimelineQuery(TimelineQuery{Size: sp("100"), Direction: sp("newer")})
	require.NoError(t, err)
	require.Equal(t, 100, p.Size)
	require.Equal(t, DirectionNewer, p.Direction)

	for _, s := range []string{"0", "101"} {
		_, err := ParseTimelineQuery(TimelineQuery{Size: sp(s)})
		requireValidation(t, err, "size="+s)
	}
	for _, s := range []string{"!!", rawCursor("1.0"), ""} {
		_, err := ParseTimelineQuery(TimelineQuery{Cursor: sp(s)})
		requireValidation(t, err, "cursor="+s)
	}
	_, err = ParseTimelineQuery(TimelineQuery{Direction: sp("up")})
	requireValidation(t, err, "direction")

	c := Cursor{ObservedAt: time.Date(2026, 12, 1, 0, 0, 0, 5000, time.UTC), ID: 2}
	p, err = ParseTimelineQuery(TimelineQuery{Cursor: sp(EncodeCursor(c))})
	require.NoError(t, err)
	require.Equal(t, &c, p.Cursor)
}

var asOf = time.Date(2026, 12, 29, 10, 0, 0, 123456000, time.UTC)

func parseWindow(t *testing.T, since, until *string) (ListFilter, error) {
	t.Helper()
	f, err := ParseListQuery(ListQuery{Since: since, Until: until})
	require.NoError(t, err)
	return f, NormalizeWindow(&f, asOf)
}

func rfc(t time.Time) *string { s := t.Format(time.RFC3339Nano); return &s }

func TestNormalizeWindowDefaults(t *testing.T) {
	const week = 7 * 24 * time.Hour
	f, err := parseWindow(t, nil, nil)
	require.NoError(t, err)
	require.Equal(t, asOf, f.Until)
	require.Equal(t, asOf.Add(-week), f.Since)
	require.Nil(t, f.SinceRaw)
	require.Nil(t, f.UntilRaw)

	until := asOf.Add(-48 * time.Hour)
	f, err = parseWindow(t, nil, rfc(until))
	require.NoError(t, err)
	require.Equal(t, until, f.Until)
	require.Equal(t, until.Add(-week), f.Since)

	since := asOf.Add(-3 * time.Hour)
	f, err = parseWindow(t, rfc(since), nil)
	require.NoError(t, err)
	require.Equal(t, asOf, f.Until)
	require.Equal(t, since, f.Since)

	// A since-only window older than 31 days is still checked.
	_, err = parseWindow(t, rfc(asOf.Add(-32*24*time.Hour)), nil)
	requireValidation(t, err)
}

func TestNormalizeWindowRules(t *testing.T) {
	const month = 31 * 24 * time.Hour
	until := asOf.Add(-time.Hour)

	_, err := parseWindow(t, rfc(until), rfc(until))
	requireValidation(t, err, "since == until")
	_, err = parseWindow(t, rfc(until), rfc(until.Add(-time.Microsecond)))
	requireValidation(t, err, "since > until")

	_, err = parseWindow(t, rfc(until.Add(-month)), rfc(until))
	require.NoError(t, err, "exactly 31 d")
	_, err = parseWindow(t, rfc(until.Add(-month-time.Microsecond)), rfc(until))
	requireValidation(t, err, "31 d + 1 µs")

	_, err = parseWindow(t, nil, rfc(asOf.Add(5*time.Minute)))
	require.NoError(t, err, "as_of + 5 min")
	_, err = parseWindow(t, nil, rfc(asOf.Add(5*time.Minute+time.Microsecond)))
	requireValidation(t, err, "as_of + 5 min + 1 µs")
}

func TestNormalizeWindowOffsetAndNanos(t *testing.T) {
	f, err := ParseListQuery(ListQuery{Until: sp("2026-12-29T12:00:00.1234567+02:00")})
	require.NoError(t, err)
	want := time.Date(2026, 12, 29, 10, 0, 0, 123456000, time.UTC)
	require.Equal(t, want, *f.UntilRaw)
	require.NoError(t, NormalizeWindow(&f, asOf))
	require.Equal(t, want, f.Until)
	require.Equal(t, time.UTC, f.Until.Location())
	require.Equal(t, time.UTC, f.Since.Location())
}

// Ruling X1: a cursor tuple outside the inclusive window yields an empty
// page; callers check this before any SQL.
func TestCursorOutsideWindow(t *testing.T) {
	f, err := parseWindow(t, nil, nil)
	require.NoError(t, err)
	require.False(t, f.CursorOutsideWindow(), "no cursor")
	for at, outside := range map[time.Time]bool{
		f.Since:                        false,
		f.Until:                        false,
		f.Since.Add(time.Hour):         false,
		f.Since.Add(-time.Microsecond): true,
		f.Until.Add(time.Microsecond):  true,
		time.Date(1969, 12, 31, 23, 59, 59, 999999000, time.UTC): true,
	} {
		f.Cursor = &Cursor{ObservedAt: at, ID: 1}
		require.Equal(t, outside, f.CursorOutsideWindow(), at)
	}
}

func TestInstantMarshalsSixDigits(t *testing.T) {
	loc := time.FixedZone("x", 2*3600)
	b, err := json.Marshal(Instant(time.Date(2026, 12, 29, 12, 0, 0, 100000000, loc)))
	require.NoError(t, err)
	require.Equal(t, `"2026-12-29T10:00:00.100000Z"`, string(b))

	b, err = json.Marshal(struct {
		A *Instant `json:"a"`
	}{})
	require.NoError(t, err)
	require.Equal(t, `{"a":null}`, string(b))

	var back Instant
	require.NoError(t, json.Unmarshal([]byte(`"2026-12-29T10:00:00.100000Z"`), &back))
	require.Equal(t, time.Date(2026, 12, 29, 10, 0, 0, 100000000, time.UTC), time.Time(back))
}

func TestChangeItemJSONShape(t *testing.T) {
	b, err := json.Marshal(ChangeItem{ChangedFields: []string{}})
	require.NoError(t, err)
	s := string(b)
	for _, k := range []string{
		`"changed_fields":[]`, `"before":null`, `"after":null`, `"previous_observed_at":null`,
		`"asset_deleted_at":null`, `"sync":null`, `"observed_at":"0001-01-01T00:00:00.000000Z"`,
	} {
		require.True(t, strings.Contains(s, k), "%s missing %s", s, k)
	}
}
