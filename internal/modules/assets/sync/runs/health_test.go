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

// A grant set that reads no account whole must short-circuit before any SQL;
// a nil database would panic otherwise.
func TestRepoHealthFalseScopeRunsNoSQL(t *testing.T) {
	repo := NewRepo(nil)
	for _, g := range []scope.Grants{
		{},
		{Read: []scope.ReadGrant{{AccountID: 1, Families: []scope.Family{scope.FamilyInstance}}}},
		{Actions: []scope.ActionGrant{{AccountID: 1, Action: scope.ActionManage}}},
	} {
		items, total, planning, err := repo.Health(context.Background(), g, HealthFilter{Page: 1, Size: 20}, time.Minute)
		if err != nil || total != 0 || items == nil || len(items) != 0 || planning == nil || len(planning) != 0 {
			t.Fatalf("items=%v total=%d planning=%v err=%v", items, total, planning, err)
		}
	}
}

type stubHealthRepo struct {
	bound  time.Duration
	filter HealthFilter
	err    error
}

func (r *stubHealthRepo) Health(_ context.Context, _ scope.Grants, f HealthFilter, bound time.Duration) ([]HealthItem, int64, []PlanningItem, error) {
	r.filter, r.bound = f, bound
	return nil, 0, nil, r.err
}

func TestServiceHealthPassesBoundAndNormalizesNil(t *testing.T) {
	repo := &stubHealthRepo{}
	svc := NewService(&stubListRepo{}).WithHealth(repo, 20*time.Minute)
	resp, err := svc.Health(context.Background(), HealthQuery{AccountID: 3, State: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	if repo.bound != 20*time.Minute || repo.filter.AccountID != 3 || repo.filter.State != "failed" {
		t.Fatalf("bound=%v filter=%+v", repo.bound, repo.filter)
	}
	if resp.Items == nil || resp.Planning == nil {
		t.Fatalf("nil slices in response: %+v", resp)
	}
}

func TestHandlerHealthDatabaseErrorDoesNotLeak(t *testing.T) {
	router := gin.New()
	router.GET("/sync-health", NewHandler(NewService(&stubListRepo{}).WithHealth(&stubHealthRepo{err: errSecretDB}, time.Minute)).Health)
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
