package composeapp

// Status values.
const (
	StatusSynced      = "synced"
	StatusOutOfSync   = "out_of_sync"
	StatusStopped     = "stopped"
	StatusNotDeployed = "not_deployed"
	StatusUnknown     = "unknown"
)

// Status reasons.
const (
	ReasonNewCommit    = "new_commit"
	ReasonEnvChanged   = "env_changed"
	ReasonRuntimeDrift = "runtime_drift"
	// ReasonSourceChanged means repo_id, branch or path differ from the source
	// of the delivered files.
	ReasonSourceChanged   = "source_changed"
	ReasonGitUnreachable  = "git_unreachable"
	ReasonHostUnreachable = "host_unreachable"
	// ReasonRuntimeUnknown means the recorded services could not be read, so
	// the runtime cannot be compared.
	ReasonRuntimeUnknown = "runtime_unknown"
)

// actualService summarizes the containers of one compose service.
type actualService struct {
	Images  []string
	Total   int
	Running int
}

// statusInput carries everything computeStatus needs, so the decision is pure.
type statusInput struct {
	RuntimeState         string
	GitErr, HostErr      bool
	HeadSHA, DeployedSHA string
	EnvRevision          int
	DeployedEnvRevision  *int
	// SourceChanged marks a repository, branch or path edit since delivery.
	SourceChanged bool
	// Expected maps service to image from the last successful deployment.
	Expected map[string]string
	// ExpectedErr marks the recorded services as unreadable.
	ExpectedErr bool
	// Actual maps service to the containers currently on the host.
	Actual map[string]actualService
}

// computeStatus derives the live status and its reasons. Stopped and
// not-deployed applications skip the runtime comparison.
func computeStatus(in statusInput) (string, []string) {
	switch in.RuntimeState {
	case "not_deployed", "":
		return StatusNotDeployed, nil
	case "stopped":
		return StatusStopped, nil
	}
	if in.GitErr || in.HostErr || in.ExpectedErr {
		var reasons []string
		if in.GitErr {
			reasons = append(reasons, ReasonGitUnreachable)
		}
		if in.HostErr {
			reasons = append(reasons, ReasonHostUnreachable)
		}
		if in.ExpectedErr {
			reasons = append(reasons, ReasonRuntimeUnknown)
		}
		return StatusUnknown, reasons
	}
	var reasons []string
	if in.HeadSHA != in.DeployedSHA {
		reasons = append(reasons, ReasonNewCommit)
	}
	if in.DeployedEnvRevision == nil || *in.DeployedEnvRevision != in.EnvRevision {
		reasons = append(reasons, ReasonEnvChanged)
	}
	if in.SourceChanged {
		reasons = append(reasons, ReasonSourceChanged)
	}
	if runtimeDrift(in.Expected, in.Actual) {
		reasons = append(reasons, ReasonRuntimeDrift)
	}
	if len(reasons) == 0 {
		return StatusSynced, nil
	}
	return StatusOutOfSync, reasons
}

// runtimeDrift reports a drifting expected service. Extra services are ignored.
func runtimeDrift(expected map[string]string, actual map[string]actualService) bool {
	for n, want := range expected {
		a, ok := actual[n]
		if serviceDrift(want, a, ok) {
			return true
		}
	}
	return false
}

// serviceDrift reports a missing service (no container at all) or a container
// whose image differs from the recorded one.
func serviceDrift(want string, a actualService, present bool) bool {
	if !present || a.Total == 0 {
		return true
	}
	if want == "" {
		return false
	}
	for _, img := range a.Images {
		if img != want {
			return true
		}
	}
	return false
}
