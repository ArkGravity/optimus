package runs

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestValidateRoundsQuery(t *testing.T) {
	f, err := validateRoundsQuery(RoundsQuery{})
	require.NoError(t, err)
	require.Equal(t, RoundsFilter{Skipped: true, Page: 1, Size: 20}, f, "skipped defaults to true")

	no := false
	f, err = validateRoundsQuery(RoundsQuery{Skipped: &no, Latest: true, State: RoundStatePartial, Provider: "gcp", Size: 200})
	require.NoError(t, err)
	require.Equal(t, RoundsFilter{Provider: "gcp", State: "partial", Latest: true, Page: 1, Size: 200}, f)

	for _, state := range []string{RoundStateLegacy, RoundStateSkipped, RoundStatePlanning, RoundStatePlanningInterrupted,
		RoundStatePlanningFailed, RoundStateRunning, RoundStateComplete, RoundStatePartial} {
		_, err := validateRoundsQuery(RoundsQuery{State: state})
		require.NoError(t, err, state)
	}

	bad := map[string]RoundsQuery{
		"state":         {State: "ok"},
		"provider":      {Provider: "azure"},
		"size 201":      {Size: 201},
		"size negative": {Size: -1},
		"page negative": {Page: -1},
		"account range": {AccountID: uint64(math.MaxInt64) + 1},
	}
	for name, q := range bad {
		_, err := validateRoundsQuery(q)
		var ae *apperr.BizError
		require.True(t, errors.As(err, &ae), name)
		require.Equal(t, apperr.CodeValidation, ae.Code, name)
	}
}

type stubRoundsRepo struct {
	page   *RoundsPage
	detail *RoundDetail
	err    error
	calls  int
}

func (r *stubRoundsRepo) Rounds(context.Context, scope.Grants, RoundsFilter) (*RoundsPage, error) {
	r.calls++
	return r.page, r.err
}

func (r *stubRoundsRepo) Round(context.Context, scope.Grants, uint64) (*RoundDetail, error) {
	r.calls++
	return r.detail, r.err
}

func (r *stubRoundsRepo) RoundSummary(context.Context, scope.Grants, string) (*RoundSummary, error) {
	r.calls++
	return &RoundSummary{}, r.err
}

func TestServiceRoundsZeroGrantsUsesClockOnly(t *testing.T) {
	repo := &stubRoundsRepo{}
	svc := NewService(nil).WithRounds(repo)
	asOf := time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC)
	svc.now = func(context.Context) (time.Time, error) { return asOf, nil }

	page, err := svc.Rounds(context.Background(), RoundsQuery{})
	require.NoError(t, err)
	require.Zero(t, repo.calls, "zero grants never reach the repository")
	require.Equal(t, asOf, page.AsOf)
	require.NotNil(t, page.Items)
	require.Zero(t, page.Total)

	_, err = svc.Round(context.Background(), 1)
	var ae *apperr.BizError
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apperr.CodeNotFound, ae.Code)
	require.Zero(t, repo.calls)
}

func TestServiceRoundNotFoundAndErrors(t *testing.T) {
	ctx := scope.WithGrants(context.Background(), scope.System())
	repo := &stubRoundsRepo{err: ErrRoundNotFound}
	svc := NewService(nil).WithRounds(repo)
	_, err := svc.Round(ctx, 7)
	var ae *apperr.BizError
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apperr.CodeNotFound, ae.Code)

	repo.err = errors.New("boom")
	_, err = svc.Round(ctx, 7)
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apperr.CodeDBError, ae.Code)
	_, err = svc.Rounds(ctx, RoundsQuery{})
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apperr.CodeDBError, ae.Code)

	_, err = svc.Round(ctx, uint64(math.MaxInt64)+1)
	require.True(t, errors.As(err, &ae))
	require.Equal(t, apperr.CodeNotFound, ae.Code)
}

func TestRoundFinishedAt(t *testing.T) {
	started := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	finished := started.Add(time.Minute)
	closed := started.Add(2 * time.Minute)
	expires := started.Add(16 * time.Minute)
	ptr := func(t time.Time) *time.Time { return &t }
	cases := []struct {
		name string
		head roundHeadRow
		want *time.Time
	}{
		{"skipped", roundHeadRow{Status: "skipped", FinishedAt: ptr(started), ClosedAt: ptr(started), RoundVersion: ptr16(1)}, ptr(started)},
		{"failed", roundHeadRow{Status: "failed", FinishedAt: ptr(finished), ClosedAt: ptr(closed), RoundVersion: ptr16(1)}, ptr(finished)},
		{"interrupted", roundHeadRow{Status: "failed", ErrorCode: 43211, FinishedAt: ptr(finished), ClosedAt: ptr(closed), RoundVersion: ptr16(1)}, ptr(finished)},
		{"closed", roundHeadRow{Status: "success", FinishedAt: ptr(finished), ClosedAt: ptr(closed), RoundVersion: ptr16(1)}, ptr(closed)},
		{"open expired", roundHeadRow{Status: "success", FinishedAt: ptr(finished), Expired: true, Expiry: expires, RoundVersion: ptr16(1)}, ptr(expires)},
		{"running expired", roundHeadRow{Status: "running", Expired: true, Expiry: expires, RoundVersion: ptr16(1)}, ptr(expires)},
		{"open", roundHeadRow{Status: "success", FinishedAt: ptr(finished), Expiry: expires, RoundVersion: ptr16(1)}, nil},
		{"planning", roundHeadRow{Status: "running", Expiry: expires, RoundVersion: ptr16(1)}, nil},
		{"legacy success", roundHeadRow{Status: "success", FinishedAt: ptr(finished), Expired: true, Expiry: expires}, ptr(finished)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := tc.head.item()
			if tc.want == nil {
				require.Nil(t, item.FinishedAt)
				raw, err := json.Marshal(item)
				require.NoError(t, err)
				var m map[string]any
				require.NoError(t, json.Unmarshal(raw, &m))
				require.Contains(t, m, "finished_at")
				require.Nil(t, m["finished_at"], "null, not an omitted key")
				require.Contains(t, m, "coverage")
				require.Contains(t, m, "close_reason")
				require.Contains(t, m["planning"].(map[string]any), "error_code")
			} else {
				require.NotNil(t, item.FinishedAt)
				require.True(t, tc.want.Equal(*item.FinishedAt), "%v != %v", tc.want, item.FinishedAt)
			}
		})
	}
}

func ptr16(v int16) *int16 { return &v }

// roundsDerive reads the as_of roundsCTE rendered with, so the two cannot
// disagree (T9 minor 2).
func TestRoundsDeriveUsesTheCTEAsOf(t *testing.T) {
	r := &Repo{}
	require.Panics(t, func() { r.roundsDerive(&sqlBuf{}, "src") })
	q := r.roundsCTE(atClock, roundsSource{readable: "TRUE"})
	require.NotPanics(t, func() { r.roundsDerive(q, "src") })
	require.Contains(t, q.b.String(), "as_of AS MATERIALIZED")
	require.Contains(t, q.b.String(), "(SELECT t FROM as_of)")
	require.Same(t, q.at, q.clone().at)
}
