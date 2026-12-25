package runs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestValidateHealthQuery(t *testing.T) {
	bad := []HealthQuery{
		{ResourceType: "planning"},
		{ResourceType: "bucket"},
		{State: "planned"},
		{State: "bogus"},
		{Provider: "azure"},
		{Size: 201},
		{Page: -1},
		{AccountID: 1 << 63},
	}
	for _, q := range bad {
		if _, err := validateHealthQuery(q); err == nil {
			t.Fatalf("%+v: expected validation error", q)
		} else {
			var appErr *apperr.BizError
			if !errors.As(err, &appErr) || appErr.Code != apperr.CodeValidation {
				t.Fatalf("%+v: err=%v, want CodeValidation", q, err)
			}
		}
	}
	f, err := validateHealthQuery(HealthQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if f.Page != 1 || f.Size != 20 {
		t.Fatalf("defaults = %+v", f)
	}
	for _, state := range []string{"ok", "empty", "failed", "running", "interrupted"} {
		if _, err := validateHealthQuery(HealthQuery{State: state, ResourceType: "instance", Provider: "gcp", Size: 200}); err != nil {
			t.Fatalf("state %s: %v", state, err)
		}
	}
}

// A grant set that reads no account whole must short-circuit before any data
// SQL; a nil database would panic otherwise. as_of comes from the clock.
func TestRepoHealthFalseScopeRunsNoSQL(t *testing.T) {
	asOf := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	repo := NewRepo(nil)
	repo.clock = func(context.Context) (time.Time, error) { return asOf, nil }
	for _, g := range []scope.Grants{
		{},
		{Read: []scope.ReadGrant{{AccountID: 1, Families: []scope.Family{scope.FamilyInstance}}}},
		{Actions: []scope.ActionGrant{{AccountID: 1, Action: scope.ActionManage}}},
	} {
		page, err := repo.Health(context.Background(), g, HealthFilter{Page: 1, Size: 20})
		if err != nil || page.Total != 0 || page.Items == nil || len(page.Items) != 0 || page.Planning == nil || len(page.Planning) != 0 || !page.AsOf.Equal(asOf) {
			t.Fatalf("page=%+v err=%v", page, err)
		}
		list, err := repo.List(context.Background(), g, ListFilter{Page: 1, Size: 20})
		if err != nil || list.Total != 0 || list.Items == nil || len(list.Items) != 0 || !list.AsOf.Equal(asOf) {
			t.Fatalf("list=%+v err=%v", list, err)
		}
	}
}

type stubHealthRepo struct {
	filter HealthFilter
	err    error
}

func (r *stubHealthRepo) Health(_ context.Context, _ scope.Grants, f HealthFilter) (*HealthPage, error) {
	r.filter = f
	if r.err != nil {
		return nil, r.err
	}
	return &HealthPage{AsOf: stubAsOf}, nil
}

func TestServiceHealthPassesFilterAndNormalizesNil(t *testing.T) {
	repo := &stubHealthRepo{}
	svc := NewService(&stubListRepo{}).WithHealth(repo)
	resp, err := svc.Health(context.Background(), HealthQuery{AccountID: 3, State: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	if repo.filter.AccountID != 3 || repo.filter.State != "failed" {
		t.Fatalf("filter=%+v", repo.filter)
	}
	if resp.Items == nil || resp.Planning == nil {
		t.Fatalf("nil slices in response: %+v", resp)
	}
	if !resp.AsOf.Equal(stubAsOf) {
		t.Fatalf("as_of = %v", resp.AsOf)
	}
}

func TestHandlerHealthDatabaseErrorDoesNotLeak(t *testing.T) {
	router := gin.New()
	router.GET("/sync-health", NewHandler(NewService(&stubListRepo{}).WithHealth(&stubHealthRepo{err: errSecretDB})).Health)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sync-health", nil))
	if recorder.Code != http.StatusInternalServerError || contains(recorder.Body.String(), errSecretDB.Error()) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sync-health?resource_type=planning", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
