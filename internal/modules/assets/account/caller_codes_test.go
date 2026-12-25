package account

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A failed permission lookup still trims the response (fail closed) but is no
// longer silent: one warn record without the error text (T9 minor 1).
func TestCallerCodesLookupFailureLogs(t *testing.T) {
	var logs bytes.Buffer
	h := NewHandler(nil)
	h.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	h.SetPermissionLookup(func(context.Context, uint64) ([]string, error) {
		return nil, errors.New("cache backend secret-detail")
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	require.Equal(t, callerCodeFacts{}, h.callerCodes(c))
	require.Contains(t, logs.String(), "assets.account.permission_lookup_failed")
	require.NotContains(t, logs.String(), "secret-detail")
}
