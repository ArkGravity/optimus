package errs

import (
	"context"
	"errors"
	"strings"
	"testing"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
)

func TestUnexpectedResponseCarriesFixedTextAndSite(t *testing.T) {
	err := UnexpectedResponse()
	biz, ok := apperr.AsBiz(err)
	if !ok || biz.Code != CodeAssetsUnexpectedResponse || biz.MessageKey != KeyUnexpectedResponse || err.Error() != biz.Error() {
		t.Fatalf("biz=%+v ok=%v err=%v", biz, ok, err)
	}
	d, ok := DiagnosisOf(errors.Join(err, context.Canceled))
	if !ok || !strings.HasPrefix(d.Site, "errs/diagnosis_test.go:") || d.NativeCode != "" || d.Status != 0 {
		t.Fatalf("diagnosis=%+v ok=%v", d, ok)
	}
}

func TestWithNativeKeepsOnlySafeNativeCodes(t *testing.T) {
	for raw, want := range map[string]string{
		"InvalidParameter.PageSize":      "InvalidParameter.PageSize",
		"":                               "",
		"has space":                      "",
		"secret=AKIA0123456789/signed?x": "",
		strings.Repeat("A", 65):          "",
	} {
		err := WithNative(ProviderError(CodeAssetsConfig), raw, 400)
		biz, _ := apperr.AsBiz(err)
		d, ok := DiagnosisOf(err)
		if biz.Code != CodeAssetsConfig || !ok || d.NativeCode != want || d.Status != 400 || d.Site != "" {
			t.Fatalf("raw=%q biz=%+v diagnosis=%+v", raw, biz, d)
		}
	}
	if _, ok := DiagnosisOf(ProviderError(CodeAssetsConfig)); ok {
		t.Fatal("plain provider error must not report a diagnosis")
	}
}

func TestProviderErrorUnexpectedResponseText(t *testing.T) {
	biz := ProviderError(CodeAssetsUnexpectedResponse)
	if biz.Code != 43210 || biz.Message != "cloud API returned an unexpected response" || apperr.HTTPStatus(biz.Code) != 502 {
		t.Fatalf("biz=%+v status=%d", biz, apperr.HTTPStatus(biz.Code))
	}
}
