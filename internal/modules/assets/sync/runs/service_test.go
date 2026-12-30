package runs

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

type stubListRepo struct {
	items  []Summary
	total  int64
	err    error
	filter ListFilter
}

func (r *stubListRepo) List(_ context.Context, _ scope.Grants, filter ListFilter) (*ListPage, error) {
	r.filter = filter
	if r.err != nil {
		return nil, r.err
	}
	page := &ListPage{Items: r.items, Total: r.total, AsOf: stubAsOf, Page: filter.Page}
	if filter.HasFocus {
		page.Page, page.Focused = 1, ptr(false)
	}
	return page, nil
}

var stubAsOf = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

func TestServiceListDefaultsAndParsesStartedAfterOnce(t *testing.T) {
	repo := &stubListRepo{items: nil, total: 0}
	svc := NewService(repo)
	wantTime := time.Date(2026, 7, 16, 10, 11, 12, 0, time.UTC)
	result, err := svc.List(context.Background(), ListQuery{StartedAfter: wantTime.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if repo.filter.Page != 1 || repo.filter.Size != 20 {
		t.Fatalf("defaults = page %d size %d", repo.filter.Page, repo.filter.Size)
	}
	if repo.filter.StartedAfter == nil || !repo.filter.StartedAfter.Equal(wantTime) {
		t.Fatalf("parsed started_after = %v", repo.filter.StartedAfter)
	}
	if result.Items == nil {
		t.Fatal("Items must encode as an empty array, not null")
	}
	if !result.AsOf.Equal(stubAsOf) {
		t.Fatalf("as_of = %v, want the repository's", result.AsOf)
	}
}

func TestServiceListValidatesAndPassesRoundID(t *testing.T) {
	repo := &stubListRepo{}
	if _, err := NewService(repo).List(context.Background(), ListQuery{RoundID: ptr(uint64(42)), Status: "failed"}); err != nil {
		t.Fatal(err)
	}
	if repo.filter.RoundID != 42 || !repo.filter.HasRoundID || repo.filter.Status != "failed" {
		t.Fatalf("filter = %+v", repo.filter)
	}
	if _, err := NewService(repo).List(context.Background(), ListQuery{RoundID: ptr(uint64(0))}); err != nil {
		t.Fatal(err)
	}
	if repo.filter.RoundID != 0 || !repo.filter.HasRoundID {
		t.Fatalf("explicit zero must stay a round filter: %+v", repo.filter)
	}
	if _, err := NewService(repo).List(context.Background(), ListQuery{}); err != nil {
		t.Fatal(err)
	}
	if repo.filter.HasRoundID {
		t.Fatalf("omitted round_id must not filter: %+v", repo.filter)
	}
	_, err := NewService(repo).List(context.Background(), ListQuery{RoundID: ptr(uint64(math.MaxInt64) + 1)})
	var biz *apperr.BizError
	if !errors.As(err, &biz) || biz.Code != apperr.CodeValidation {
		t.Fatalf("round_id beyond bigint: %#v", err)
	}
}

func TestServiceListValidatesQuery(t *testing.T) {
	tests := []struct {
		name  string
		query ListQuery
	}{
		{"account beyond bigint", ListQuery{AccountID: uint64(math.MaxInt64) + 1}},
		{"invalid resource type", ListQuery{ResourceType: "bucket"}},
		{"invalid status", ListQuery{Status: "done"}},
		{"invalid provider", ListQuery{Provider: "other"}},
		{"invalid location type", ListQuery{LocationType: "other"}},
		{"invalid timestamp", ListQuery{StartedAfter: "2026-07-16"}},
		{"negative page", ListQuery{Page: -1}},
		{"negative size", ListQuery{Size: -1}},
		{"oversize", ListQuery{Size: 201}},
		{"offset overflow", ListQuery{Page: math.MaxInt, Size: 200}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewService(&stubListRepo{}).List(context.Background(), test.query)
			var biz *apperr.BizError
			if !errors.As(err, &biz) || biz.Code != apperr.CodeValidation {
				t.Fatalf("List() error = %#v, want validation BizError", err)
			}
		})
	}
}

func TestServiceListPassesProviderLocationFilters(t *testing.T) {
	repo := &stubListRepo{}
	_, err := NewService(repo).List(context.Background(), ListQuery{Provider: "gcp", LocationType: "zone", Location: "us-central1-a", ResourceType: "subnet"})
	if err != nil {
		t.Fatal(err)
	}
	if repo.filter.Provider != "gcp" || repo.filter.LocationType != "zone" || repo.filter.Location != "us-central1-a" {
		t.Fatalf("scope filters lost: %+v", repo.filter)
	}
}

func TestServiceListAcceptsDocumentedEnums(t *testing.T) {
	for _, resourceType := range []string{"", "instance", "network", "database", "security_group", "subnet", "firewall", "planning"} {
		for _, status := range []string{"", "running", "success", "failed", "skipped"} {
			repo := &stubListRepo{}
			_, err := NewService(repo).List(context.Background(), ListQuery{ResourceType: resourceType, Status: status})
			if err != nil {
				t.Fatalf("resource_type=%q status=%q: %v", resourceType, status, err)
			}
		}
	}
}

func TestServiceListMapsRepositoryError(t *testing.T) {
	secret := errors.New("postgres password=do-not-leak")
	_, err := NewService(&stubListRepo{err: secret}).List(context.Background(), ListQuery{})
	var biz *apperr.BizError
	if !errors.As(err, &biz) || biz.Code != apperr.CodeDBError {
		t.Fatalf("List() error = %#v, want database BizError", err)
	}
	if biz.Message != "database operation failed" || biz.MessageKey != "common.database_error" {
		t.Fatalf("unsafe database error mapping: %#v", biz)
	}
}

func TestFocusRunValidation(t *testing.T) {
	for _, value := range []string{"0", "-1", "x", "9223372036854775808", ""} {
		t.Run(value, func(t *testing.T) {
			repo := &stubListRepo{}
			_, err := NewService(repo).List(context.Background(), ListQuery{FocusRun: ptr(value)})
			var biz *apperr.BizError
			if !errors.As(err, &biz) || biz.Code != apperr.CodeValidation || biz.MessageKey != "common.validation" {
				t.Fatalf("focus_run=%q: %#v, want 40002", value, err)
			}
		})
	}

	repo := &stubListRepo{}
	resp, err := NewService(repo).List(context.Background(), ListQuery{FocusRun: ptr("9223372036854775807"), Page: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !repo.filter.HasFocus || repo.filter.FocusRun != math.MaxInt64 || repo.filter.Page != 3 {
		t.Fatalf("focus not passed: %+v", repo.filter)
	}
	if resp.Page != 1 || resp.Focused == nil || *resp.Focused {
		t.Fatalf("focused response = page %d focused %v", resp.Page, resp.Focused)
	}

	// Without focus, page echoes the request and focused is absent.
	repo = &stubListRepo{}
	resp, err = NewService(repo).List(context.Background(), ListQuery{Page: 3})
	if err != nil {
		t.Fatal(err)
	}
	if repo.filter.HasFocus || resp.Page != 3 || resp.Focused != nil {
		t.Fatalf("unfocused: filter %+v page %d focused %v", repo.filter, resp.Page, resp.Focused)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["focused"]; ok {
		t.Fatalf("focused must be absent without focus_run: %s", raw)
	}
	if fields["page"] != float64(3) {
		t.Fatalf("page = %v, want 3", fields["page"])
	}
}

func ptr[T any](v T) *T { return &v }
