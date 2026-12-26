package errors

// Code is the business-level numeric error code returned in response envelope.
type Code int

const (
	CodeOK Code = 0

	// 1xxxx system-level
	CodeInternal     Code = 10001
	CodeDBError      Code = 10002
	CodeTimeout      Code = 10003
	CodeUnauthorized Code = 10004 // generic auth failure (used internally)

	// 4xxxx client errors (mirror HTTP 4xx)
	CodeBadRequest           Code = 40001
	CodeValidation           Code = 40002
	CodeInvalidCredentials   Code = 40101
	CodeTokenInvalid         Code = 40102
	CodeTokenExpired         Code = 40103
	CodeRefreshTokenReplay   Code = 40104
	CodeAccountDisabled      Code = 40105
	CodeForbidden            Code = 40301
	CodePermissionDenied     Code = 40302
	CodeNotFound             Code = 40401
	CodeConflict             Code = 40901
	CodeUserAlreadyExists    Code = 40902
	CodeRoleAlreadyExists    Code = 40903
	CodeMenuAlreadyExists    Code = 40904
	CodeBuiltinRoleImmutable Code = 40905
	CodeCannotDeleteSelf     Code = 40906
	CodeCannotDeleteAdmin    Code = 40907
	CodeRateLimited          Code = 42901

	// 5xxxx server business errors
	CodeSeedFailed      Code = 50001
	CodePermRegistryErr Code = 50002

	// 41xxx k8s runtime — runtime failures reaching or talking to apiserver.
	// Distinct from 40xxx client errors because they encode upstream-dependency
	// state, not malformed/unauthorized client requests. See docs/architecture/kubernetes.md.
	CodeClusterUnreachable    Code = 41101 // network/timeout reaching apiserver
	CodeAPIServerForbidden    Code = 41103 // kubeconfig user's RBAC denies the call
	CodeAPIServerUnauthorized Code = 41104 // kubeconfig credentials expired/invalid
	CodeAPIServerOther        Code = 41105 // generic apiserver StatusError
	CodeLogUnavailable        Code = 41202 // pod log unavailable (pending/init/no previous)

	// 42xxx Helm applications domain — chart repo upstream + helm release runtime.
	// Distinct from 40xxx mirror because these encode upstream-helm/registry
	// dependency state, not malformed client requests. See docs/architecture/applications.md.
	//
	// 42001-42099 apps generic
	CodeAppsApplicationInUse            Code = 42001 // delete blocked: helm release still present
	CodeAppsChartRepoInUse              Code = 42002 // delete blocked: still referenced by application(s)
	CodeAppsReleaseNameDuplicate        Code = 42003 // (cluster_id,namespace,release_name) collision in DB
	CodeAppsApplicationOnDeletedCluster Code = 42004 // referenced cluster is soft-deleted

	// 42101-42199 chart repo upstream
	CodeAppsRepoUnreachable   Code = 42101 // network/DNS/TLS failure
	CodeAppsRepoUnauthorized  Code = 42102 // 401/403 from OCI or HTTP repo
	CodeAppsRepoChartNotFound Code = 42103 // chart name or version missing
	CodeAppsRepoInvalidIndex  Code = 42104 // HTTP repo index.yaml parse failure
	CodeAppsRepoOCIError      Code = 42105 // OCI manifest/blob fetch error
	CodeAppsRepoOther         Code = 42199 // other upstream error

	// 42201-42299 helm release runtime
	CodeAppsReleaseAlreadyExists   Code = 42201 // install: release already exists
	CodeAppsReleaseNotFound        Code = 42202 // upgrade/rollback/uninstall/status: helm secret missing
	CodeAppsReleaseHistoryTooShort Code = 42203 // rollback target revision missing
	CodeAppsReleaseStillPresent    Code = 42204 // application delete blocked: helm secret still exists
	CodeAppsReleaseInvalidValues   Code = 42205 // values yaml parse error / not a map
	CodeAppsReleaseOther           Code = 42299 // other helm SDK error

	// 43xxx Inventory domain — cloud asset discovery + AWS SDK runtime.
	// See docs/architecture/inventory.md. 43001-43099 cloud-account domain; 43100-43199 sync/AWS.
	// Provider-neutral asset collection failures.
	CodeAssetsUnauthorized     Code = 43201
	CodeAssetsForbidden        Code = 43202
	CodeAssetsUnreachable      Code = 43203
	CodeAssetsThrottled        Code = 43204
	CodeAssetsConfig           Code = 43205
	CodeAssetsPartial          Code = 43206
	CodeAssetsAPIDisabled      Code = 43207
	CodeAssetsOther            Code = 43208
	CodeAssetsIdentityMismatch Code = 43209
	// The cloud API answered, but its response failed local validation.
	CodeAssetsUnexpectedResponse Code = 43210
	// A sync run expired before it was finalised. Stored on runs only, never
	// returned as an API error.
	CodeAssetsInterrupted Code = 43211

	// 43001-43099 cloud account / domain
	CodeAssetsCloudAccountInUse        Code = 43001 // cloudkey delete blocked: referenced by CloudAccount
	CodeAssetsCloudAccountNotFound     Code = 43002
	CodeAssetsCloudAccountNameConflict Code = 43003
	CodeAssetsRegionInvalid            Code = 43004 // invalid explicit provider region selection
	CodeAssetsProviderUnsupported      Code = 43005 // provider is not AWS, Aliyun or GCP
	CodeAssetsCloudAccountDisabled     Code = 43006 // manual sync on enabled=false account
	CodeAssetsCloudKeyNotFound         Code = 43008 // Create/Update references missing cloudkey_id
	CodeAssetsVPCNotFound              Code = 43009 // /vpcs/{id}/subnets row lookup miss
	// Manual sync not queued for a caller without account detail access: the
	// account is disabled or a sync is running, deliberately not distinguished.
	CodeAssetsSyncUnavailable Code = 43010
	// (43007 reserved)

	// 43100-43199 sync / AWS
	CodeAssetsSyncBusy        Code = 43101 // manual sync invoked while account lock held
	CodeAssetsAWSUnauthorized Code = 43102 // AuthFailure / InvalidClientTokenId / SignatureDoesNotMatch / ExpiredToken
	CodeAssetsAWSForbidden    Code = 43103 // UnauthorizedOperation / AccessDenied
	CodeAssetsAWSUnreachable  Code = 43104 // ctx deadline / DNS / net error / RequestCanceled
	CodeAssetsAWSThrottled    Code = 43105 // Throttling / RequestLimitExceeded after SDK retries
	CodeAssetsAWSOther        Code = 43106 // any other API error
	CodeAssetsAWSConfig       Code = 43107 // config.LoadDefaultConfig failed

	// 44xxx Docker domain. 44001-44099 host metadata; 44100-44199 SSH/Engine runtime.
	CodeDockerHostInUse            Code = 44001 // ssh key delete blocked: referenced by live Docker host
	CodeDockerComposeInUse         Code = 44002 // host or git repository delete blocked: referenced by live compose application
	CodeDockerComposeProjectExists Code = 44003 // compose project name already used on the host
	CodeDockerDeploymentBusy       Code = 44004 // another deployment is pending or running for the application
	CodeDockerHostUnreachable      Code = 44101 // TCP/SSH transport, socket or timeout failure
	CodeDockerHostAuthFailed       Code = 44102 // SSH authentication rejected
	CodeDockerEngineError          Code = 44103 // Docker Engine API request failed
	CodeDockerHostConfigInvalid    Code = 44104 // stored host or credential material unusable
	CodeDockerResourceConflict     Code = 44105 // Engine refused: image in use, container running, etc.
	CodeDockerHostKeyMismatch      Code = 44106 // pinned SSH host key differs from the presented key

	// 44200-44299 compose GitOps: remote compose execution (44201-44203 retired).
	CodeDockerComposeInvalid     Code = 44204 // compose file rejected (config error, build, unsafe path, size)
	CodeDockerComposeUnavailable Code = 44205 // docker compose plugin missing on the host
	CodeDockerCommandFailed      Code = 44206 // remote compose command exited non-zero

	// 45xxx Git repositories (credentials). 45001-45099 metadata; 45200-45299
	// Git access. Host key mismatch reuses CodeDockerHostKeyMismatch (44106).
	CodeGitRepoInUse       Code = 45001 // repository delete blocked: referenced by live consumers
	CodeGitRepoSSHKeyInUse Code = 45002 // ssh key delete blocked: referenced by Git repositories
	CodeGitUnreachable     Code = 45201 // Git remote network/TLS/SSH transport failure
	CodeGitAuthFailed      Code = 45202 // Git authentication rejected
	CodeGitRefNotFound     Code = 45203 // branch or revision missing in the repository

	// 46xxx Asset data permissions. 46001-46099 user groups; 46100-46199 data
	// policies.
	CodeUserGroupAlreadyExists    Code = 46001 // a live user group already uses this code
	CodeDataPolicyTargetInvalid   Code = 46101 // policy target account missing or deleted
	CodeDataPolicySubjectInvalid  Code = 46102 // policy subject (user, group, role) missing or deleted
	CodeDataPolicyVersionConflict Code = 46103 // policy changed since the editor opened it (stale expected_updated_at)
)
