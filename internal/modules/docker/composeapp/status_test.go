package composeapp

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func ip(v int) *int { return &v }

func TestComputeStatus(t *testing.T) {
	expected := map[string]string{"web": "nginx:1", "db": "postgres:16"}
	healthy := map[string]actualService{
		"web": {Images: []string{"nginx:1"}, Total: 1, Running: 1},
		"db":  {Images: []string{"postgres:16"}, Total: 1, Running: 1},
	}
	base := statusInput{
		RuntimeState: "deployed", HeadSHA: "aaa", DeployedSHA: "aaa",
		EnvRevision: 2, DeployedEnvRevision: ip(2),
		Expected: expected, Actual: healthy,
	}
	with := func(f func(*statusInput)) statusInput { in := base; f(&in); return in }

	tests := []struct {
		name    string
		in      statusInput
		status  string
		reasons []string
	}{
		{"not deployed", statusInput{RuntimeState: "not_deployed"}, StatusNotDeployed, nil},
		{"synced", base, StatusSynced, nil},
		{"new commit", with(func(i *statusInput) { i.HeadSHA = "bbb" }), StatusOutOfSync, []string{ReasonNewCommit}},
		{"env changed", with(func(i *statusInput) { i.EnvRevision = 3 }), StatusOutOfSync, []string{ReasonEnvChanged}},
		{"env revision never recorded", with(func(i *statusInput) { i.DeployedEnvRevision = nil }), StatusOutOfSync, []string{ReasonEnvChanged}},
		{"missing service", with(func(i *statusInput) {
			i.Actual = map[string]actualService{"web": healthy["web"]}
		}), StatusOutOfSync, []string{ReasonRuntimeDrift}},
		{"image mismatch", with(func(i *statusInput) {
			i.Actual = map[string]actualService{"web": {Images: []string{"nginx:2"}, Total: 1, Running: 1}, "db": healthy["db"]}
		}), StatusOutOfSync, []string{ReasonRuntimeDrift}},
		{"stopped", with(func(i *statusInput) { i.RuntimeState = "stopped"; i.Actual = nil }), StatusStopped, nil},
		{"git error", with(func(i *statusInput) { i.GitErr = true }), StatusUnknown, []string{ReasonGitUnreachable}},
		{"host error", with(func(i *statusInput) { i.HostErr = true }), StatusUnknown, []string{ReasonHostUnreachable}},
		{"corrupt recorded services", with(func(i *statusInput) { i.ExpectedErr = true }), StatusUnknown, []string{ReasonRuntimeUnknown}},
		{"both unreachable", with(func(i *statusInput) { i.GitErr, i.HostErr = true, true }), StatusUnknown,
			[]string{ReasonGitUnreachable, ReasonHostUnreachable}},
		{"both changed", with(func(i *statusInput) { i.HeadSHA = "bbb"; i.EnvRevision = 9 }), StatusOutOfSync,
			[]string{ReasonNewCommit, ReasonEnvChanged}},
		{"source changed", with(func(i *statusInput) { i.SourceChanged = true }), StatusOutOfSync,
			[]string{ReasonSourceChanged}},
		{"source changed while stopped", with(func(i *statusInput) { i.SourceChanged = true; i.RuntimeState = "stopped" }),
			StatusStopped, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, reasons := computeStatus(tc.in)
			require.Equal(t, tc.status, status)
			require.Equal(t, tc.reasons, reasons)
		})
	}
}
