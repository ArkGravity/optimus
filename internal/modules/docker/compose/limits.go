package compose

import "time"

// Size and time limits for the Compose GitOps pipeline.
const (
	// MaxPackBytes caps the total size of a packed project.
	MaxPackBytes = 10 << 20
	// MaxFileBytes caps a single packed file.
	MaxFileBytes = 2 << 20
	// MaxFiles caps the number of packed files.
	MaxFiles = 500
	// MaxOutputBytes caps persisted deployment output.
	MaxOutputBytes = 64 << 10

	// DeploymentTimeout bounds one whole deployment.
	DeploymentTimeout = 10 * time.Minute
	// CommandTimeout bounds the version and config commands.
	CommandTimeout = 60 * time.Second
	// GitTimeout bounds one Git operation.
	GitTimeout = 60 * time.Second
	// TeardownTimeout bounds the synchronous delete teardown.
	TeardownTimeout = 3 * time.Minute
)
