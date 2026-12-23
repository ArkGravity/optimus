package errs

import (
	"errors"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"

	infraerrors "github.com/ArkGravity/optimus/internal/infra/errors"
)

// Diagnosis is payload-free context for operator logs. It never reaches API
// responses or sync-run rows: Site is a source location fixed at build time,
// NativeCode is a filtered provider error code and Status an HTTP status.
type Diagnosis struct {
	Site       string
	NativeCode string
	Status     int
}

// Diagnosed wraps a fixed-text provider error with a Diagnosis. Its Error text
// is the wrapped error's fixed text.
type Diagnosed struct {
	err       *infraerrors.BizError
	diagnosis Diagnosis
}

func (e *Diagnosed) Error() string { return e.err.Error() }
func (e *Diagnosed) Unwrap() error { return e.err }

var nativeCode = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// UnexpectedResponse reports a cloud response that failed local validation,
// recording the caller's <dir>/<file>.go:<line> as the diagnosis site.
func UnexpectedResponse() error {
	site := ""
	if _, file, line, ok := runtime.Caller(1); ok {
		site = filepath.Base(filepath.Dir(file)) + "/" + filepath.Base(file) + ":" + strconv.Itoa(line)
	}
	return &Diagnosed{err: ProviderError(CodeAssetsUnexpectedResponse), diagnosis: Diagnosis{Site: site}}
}

// WithNative attaches a provider SDK error code and HTTP status to a fixed-text
// error. Native codes outside a conservative charset are dropped.
func WithNative(err *infraerrors.BizError, native string, status int) error {
	if !nativeCode.MatchString(native) {
		native = ""
	}
	return &Diagnosed{err: err, diagnosis: Diagnosis{NativeCode: native, Status: status}}
}

// DiagnosisOf returns the first Diagnosis in err's chain.
func DiagnosisOf(err error) (Diagnosis, bool) {
	var diagnosed *Diagnosed
	if errors.As(err, &diagnosed) {
		return diagnosed.diagnosis, true
	}
	return Diagnosis{}, false
}
