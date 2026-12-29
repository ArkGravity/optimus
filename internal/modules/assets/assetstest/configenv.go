//go:build dbtest

package assetstest

import (
	"os"
	"strings"
	"testing"
)

// IsolateConfigEnv clears every OPTIMUS_* configuration override of the
// invoking shell for the rest of the test (restored at cleanup), so
// config.Load returns file values and built-in defaults only. The test
// harness variables (OPTIMUS_TEST_*, OPTIMUS_PERF*) are kept; config.Load
// reads no key under those prefixes. Not for parallel tests.
func IsolateConfigEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, "OPTIMUS_") || strings.HasPrefix(k, "OPTIMUS_TEST_") || strings.HasPrefix(k, "OPTIMUS_PERF") {
			continue
		}
		t.Setenv(k, "") // registers the restore
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("assetstest: unset %s: %v", k, err)
		}
	}
}
