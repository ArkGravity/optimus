package runs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

func TestHandlerListSuccessEnvelopeAndJSONContract(t *testing.T) {
	repo := &stubListRepo{items: []Summary{{
		ID: 1, CloudAccountID: 2, CloudAccountName: "prod", Region: "us-east-1",
		ResourceType: "instance", StartedAt: time.Date(2026, 7, 16, 10, 0, 0, 0, time.UTC),
		Status: "success", State: "success", ItemsSeen: 3, ItemsSoftDeleted: 2, Trigger: "cron",
	}}, total: 1}
	router := gin.New()
	router.GET("/sync-runs", NewHandler(NewService(repo)).List)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sync-runs?page=1&size=20", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	data := body["data"].(map[string]any)
	item := data["items"].([]any)[0].(map[string]any)
	if item["items_softdeleted"] != float64(2) {
		t.Fatalf("items_softdeleted contract missing: %v", item)
	}
	if _, wrong := item["items_soft_deleted"]; wrong {
		t.Fatalf("unexpected items_soft_deleted key: %v", item)
	}
	if v, ok := item["parent_run_id"]; !ok || v != nil {
		t.Fatalf("parent_run_id must be present and null for a head: %v", item)
	}
	if item["state"] != "success" || data["as_of"] == nil {
		t.Fatalf("state/as_of contract missing: item=%v data=%v", item, data)
	}
}

func TestHandlerListInvalidQueryUsesValidationEnvelope(t *testing.T) {
	router := gin.New()
	router.GET("/sync-runs", NewHandler(NewService(&stubListRepo{})).List)
	for _, path := range []string{
		"/sync-runs?page=not-a-number",
		"/sync-runs?page=0",
		"/sync-runs?size=0",
		"/sync-runs?account_id=9223372036854775808",
		"/sync-runs?resource_type=bucket",
		"/sync-runs?started_after=not-a-date",
		"/sync-runs?focus_run=0",
		"/sync-runs?focus_run=-1",
		"/sync-runs?focus_run=x",
		"/sync-runs?focus_run=9223372036854775808",
		"/sync-runs?focus_run=",
	} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", path, recorder.Code, recorder.Body.String())
		}
		var envelope response.Envelope
		if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Code != int(apperr.CodeValidation) || envelope.MessageKey != "common.validation" {
			t.Fatalf("%s envelope=%#v", path, envelope)
		}
	}
}

type countingRepo struct{ calls int }

func (r *countingRepo) List(context.Context, scope.Grants, ListFilter) (*ListPage, error) {
	r.calls++
	return &ListPage{}, nil
}

func TestHandlerMountRequiresSyncAndResourceReadPermissions(t *testing.T) {
	cases := []struct {
		name      string
		held      map[string]bool
		wantCode  int
		wantCalls int
	}{
		{"both", map[string]bool{"assets:sync:read": true, "assets:resource:read": true}, http.StatusOK, 1},
		{"sync only", map[string]bool{"assets:sync:read": true}, http.StatusForbidden, 0},
		{"resource only", map[string]bool{"assets:resource:read": true}, http.StatusForbidden, 0},
		{"neither", map[string]bool{}, http.StatusForbidden, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &countingRepo{}
			router := gin.New()
			NewHandler(NewService(repo)).Mount(router.Group("/api/v1/assets"), func(code string) gin.HandlerFunc {
				return func(c *gin.Context) {
					if !tc.held[code] {
						c.AbortWithStatus(http.StatusForbidden)
						return
					}
					c.Next()
				}
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/assets/sync-runs", nil))
			if recorder.Code != tc.wantCode || repo.calls != tc.wantCalls {
				t.Fatalf("code=%d calls=%d, want %d/%d", recorder.Code, repo.calls, tc.wantCode, tc.wantCalls)
			}
		})
	}
}

func TestHandlerListDatabaseErrorDoesNotLeak(t *testing.T) {
	router := gin.New()
	router.GET("/sync-runs", NewHandler(NewService(&stubListRepo{err: errSecretDB})).List)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/sync-runs", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder.Body.String() == "" || contains(recorder.Body.String(), errSecretDB.Error()) {
		t.Fatalf("unsafe response: %s", recorder.Body.String())
	}
}

var errSecretDB = &secretError{"postgres password=do-not-leak"}

type secretError struct{ text string }

func (e *secretError) Error() string { return e.text }

func contains(value, part string) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
