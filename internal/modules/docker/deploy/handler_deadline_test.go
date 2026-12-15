package deploy

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
)

// deadlineWriter records the write deadline set through http.ResponseController.
type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *deadlineWriter) SetWriteDeadline(t time.Time) error {
	w.deadline = t
	return nil
}

func TestHandler_DeleteExtendsWriteDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := newFixture(t)
	r := gin.New()
	r.DELETE("/apps/:id", NewHandler(f.r).HandleDeleteApp())

	w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	start := time.Now()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/apps/7?mode=detach", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.False(t, w.deadline.IsZero(), "the delete handler must extend the write deadline")
	require.True(t, w.deadline.After(start.Add(compose.TeardownTimeout)),
		"deadline %v must outlive the teardown budget", w.deadline.Sub(start))
}
