package vpc

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/response"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
)

var errSecretDB = errors.New("postgres password=do-not-leak")

type stubRepo struct {
	vpcs        []Summary
	vpcTotal    int64
	vpc         *models.AWSVPC
	subnets     []SubnetSummary
	subnetTotal int64
	listErr     error
	findErr     error
	subnetErr   error
	listFilter  ListFilter
	subFilter   SubnetListFilter
}

func (r *stubRepo) List(_ context.Context, _ scope.Grants, filter ListFilter) ([]Summary, int64, error) {
	r.listFilter = filter
	return r.vpcs, r.vpcTotal, r.listErr
}

func (r *stubRepo) FindByID(_ context.Context, _ scope.Grants, _ uint64) (*models.AWSVPC, error) {
	return r.vpc, r.findErr
}

func (r *stubRepo) ListSubnets(_ context.Context, _ scope.Grants, filter SubnetListFilter) ([]SubnetSummary, int64, error) {
	r.subFilter = filter
	return r.subnets, r.subnetTotal, r.subnetErr
}

func TestServiceListDefaultsAndReturnsNonNilItems(t *testing.T) {
	repo := &stubRepo{}
	result, err := NewService(repo).List(context.Background(), ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Items == nil || len(result.Items) != 0 {
		t.Fatalf("items = %#v", result.Items)
	}
	if repo.listFilter.Page != 1 || repo.listFilter.Size != 20 {
		t.Fatalf("filter = %#v", repo.listFilter)
	}
}

func TestServiceListValidation(t *testing.T) {
	tests := []ListQuery{
		{AccountID: uint64(math.MaxInt64) + 1},
		{Page: -1, Size: 20},
		{Page: 1, Size: -1},
		{Page: 1, Size: 201},
		{Page: math.MaxInt, Size: 2},
	}
	for _, query := range tests {
		_, err := NewService(&stubRepo{}).List(context.Background(), query)
		assertBizCode(t, err, apperr.CodeValidation)
	}
}

func TestServiceDatabaseErrorsAreSafe(t *testing.T) {
	_, err := NewService(&stubRepo{listErr: errSecretDB}).List(context.Background(), ListQuery{})
	assertSafeDBError(t, err)

	vpc := &models.AWSVPC{ID: 7, CloudAccountID: 2, Region: "us-east-1", VPCID: "vpc-1"}
	_, err = NewService(&stubRepo{vpc: vpc, subnetErr: errSecretDB}).ListSubnetsByVPCRowID(
		context.Background(), 7, SubnetListQuery{},
	)
	assertSafeDBError(t, err)
}

func TestServiceListSubnetsScopesTupleAndDefaults(t *testing.T) {
	vpc := &models.AWSVPC{ID: 7, CloudAccountID: 2, Region: "us-east-1", VPCID: "vpc-1"}
	repo := &stubRepo{vpc: vpc}
	result, err := NewService(repo).ListSubnetsByVPCRowID(context.Background(), 7, SubnetListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Items == nil {
		t.Fatal("items must be an empty JSON array")
	}
	want := SubnetListFilter{CloudAccountID: 2, Region: "us-east-1", VPCID: "vpc-1", Page: 1, Size: 20}
	if repo.subFilter != want {
		t.Fatalf("filter = %#v, want %#v", repo.subFilter, want)
	}
}

func TestServiceListSubnetsNotFoundAndInvalidID(t *testing.T) {
	for _, id := range []uint64{0, uint64(math.MaxInt64) + 1} {
		_, err := NewService(&stubRepo{}).ListSubnetsByVPCRowID(context.Background(), id, SubnetListQuery{})
		assertBizCode(t, err, apperr.CodeValidation)
	}

	_, err := NewService(&stubRepo{findErr: gorm.ErrRecordNotFound}).ListSubnetsByVPCRowID(
		context.Background(), 1, SubnetListQuery{},
	)
	assertBizCode(t, err, apperr.CodeAssetsVPCNotFound)

	_, err = NewService(&stubRepo{findErr: errSecretDB}).ListSubnetsByVPCRowID(
		context.Background(), 1, SubnetListQuery{},
	)
	assertSafeDBError(t, err)
}

func TestServiceSubnetListValidation(t *testing.T) {
	vpc := &models.AWSVPC{ID: 1, CloudAccountID: 2, Region: "us-east-1", VPCID: "vpc-1"}
	for _, query := range []SubnetListQuery{
		{Page: -1, Size: 20},
		{Page: 1, Size: -1},
		{Page: 1, Size: 201},
		{Page: math.MaxInt, Size: 2},
	} {
		_, err := NewService(&stubRepo{vpc: vpc}).ListSubnetsByVPCRowID(context.Background(), 1, query)
		assertBizCode(t, err, apperr.CodeValidation)
	}
}

func assertBizCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	var biz *apperr.BizError
	if !errors.As(err, &biz) || biz.Code != code {
		t.Fatalf("error = %#v, want BizError code %d", err, code)
	}
}

func assertSafeDBError(t *testing.T, err error) {
	t.Helper()
	var biz *apperr.BizError
	if !errors.As(err, &biz) || biz.Code != apperr.CodeDBError {
		t.Fatalf("error = %#v", err)
	}
	if biz.Message != "database operation failed" || biz.MessageKey != "common.database_error" {
		t.Fatalf("unsafe BizError = %#v", biz)
	}
}

// TestSubnetsByVPCRejectsTagParams: the nested subnet list shares ListQuery
// with the VPC list but filters tags only in search, so any of the tag trio
// is a validation error on both the service and the HTTP entry (canonical
// and legacy numeric parents) before reaching the repository.
func TestSubnetsByVPCRejectsTagParams(t *testing.T) {
	repo := &subnetKeyRepo{}
	service := NewService(repo)
	for _, query := range []ListQuery{{TagKey: "env"}, {TagOp: "exists"}, {TagValue: "prod"}, {TagKey: "env", TagOp: "equals", TagValue: "prod"}} {
		_, err := service.ListSubnetsByVPCKey(context.Background(), "gcp:vpc:42", query)
		assertBizCode(t, err, apperr.CodeValidation)
	}
	router := gin.New()
	router.GET("/vpcs/:asset_key/subnets", NewHandler(service).ListSubnets)
	for _, path := range []string{
		"/vpcs/aws:vpc:8/subnets?tag_key=env", "/vpcs/aws:vpc:8/subnets?tag_op=exists", "/vpcs/aws:vpc:8/subnets?tag_value=prod",
		"/vpcs/aws:vpc:8/subnets?tag_key=", "/vpcs/8/subnets?tag_key=env", "/vpcs/8/subnets?tag_op=missing",
	} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		var envelope response.Envelope
		if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != http.StatusBadRequest || envelope.Code != int(apperr.CodeValidation) || envelope.MessageKey != "common.validation" {
			t.Fatalf("%s status=%d envelope=%#v", path, recorder.Code, envelope)
		}
	}
	if repo.calls != 0 {
		t.Fatal("tag parameters reached the subnet repository")
	}
}

// TestServiceListAcceptsTagOperators: the VPC list trims and forwards the tag
// trio and rejects invalid operators.
func TestServiceListAcceptsTagOperators(t *testing.T) {
	repo := &stubRepo{}
	if _, err := NewService(repo).List(context.Background(), ListQuery{TagKey: " env ", TagOp: " missing "}); err != nil {
		t.Fatal(err)
	}
	if repo.listFilter.TagKey != "env" || repo.listFilter.TagOp != "missing" || repo.listFilter.TagValue != "" {
		t.Fatalf("filter = %#v", repo.listFilter)
	}
	if got := repo.listFilter.queryFilter(); got.TagKey != "env" || got.TagOp != "missing" {
		t.Fatalf("query filter = %#v", got)
	}
	for _, query := range []ListQuery{{TagKey: "env", TagOp: "bogus"}, {TagOp: "exists"}, {TagKey: "env", TagOp: "equals", TagValue: "  "}} {
		_, err := NewService(&stubRepo{}).List(context.Background(), query)
		assertBizCode(t, err, apperr.CodeValidation)
	}
}
