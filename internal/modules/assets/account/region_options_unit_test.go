package account

import (
	"testing"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/modules/assets/errs"
)

func TestSafeRegionCatalogErrorKeepsUnexpectedResponse(t *testing.T) {
	biz, ok := apperr.AsBiz(safeRegionCatalogError(errs.UnexpectedResponse()))
	if !ok || biz.Code != errs.CodeAssetsUnexpectedResponse || biz.Message != "cloud API returned an unexpected response" {
		t.Fatalf("biz=%+v ok=%v", biz, ok)
	}
}
