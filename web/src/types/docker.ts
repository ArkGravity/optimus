// Hand-written DTOs mirroring internal/modules/docker/*/dto.go.

export type DockerAuthType = 'ssh_key' | 'password'

export interface DockerHost {
  id: number
  name: string
  description: string
  host: string
  port: number
  socket_path: string
  auth_type: DockerAuthType
  ssh_key_id?: number
  ssh_key_name?: string
  username: string
  host_key_fingerprint?: string
  /** Directory holding the host's compose projects; empty until set or detected by a test. */
  compose_root?: string
  last_checked_at?: string
  last_check_ok?: boolean
  last_check_error?: string
  created_at: string
  updated_at: string
}

export interface DockerHostCreateRequest {
  name: string
  description?: string
  host: string
  port?: number
  socket_path?: string
  auth_type: DockerAuthType
  ssh_key_id?: number
  username?: string
  password?: string
  compose_root?: string
}

export type DockerHostUpdateRequest = Partial<DockerHostCreateRequest>

export interface DockerHostProbeRequest {
  host_id?: number
  host: string
  port?: number
  socket_path?: string
  auth_type: DockerAuthType
  ssh_key_id?: number
  username?: string
  password?: string
  /** Checked instead of the detected <home>/optimus-compose. */
  compose_root?: string
}

export interface DockerHostListQuery {
  page?: number
  page_size?: number
  search?: string
}

export interface DockerHostListResponse {
  items: DockerHost[]
  total: number
  page: number
  page_size: number
}

/** Compose readiness reported by a host probe or test. */
export interface DockerComposeCheck {
  ok: boolean
  /** Directory checked: submitted, stored or detected. */
  root?: string
  version?: string
  message?: string
  message_key?: string
}

export interface DockerHostTestResult {
  ok: boolean
  server_version?: string
  api_version?: string
  message?: string
  checked_at: string
  host_key_fingerprint?: string
  /** Present when the Engine check succeeded. */
  compose?: DockerComposeCheck
}

export interface DockerImage {
  id: string
  short_id: string
  repo_tags: string[]
  dangling: boolean
  size: number
  created: string
}

export interface DockerImageDeleteResponse {
  untagged: string[]
  deleted: string[]
}

export interface DockerImagePruneResponse {
  untagged: string[]
  deleted: string[]
  space_reclaimed: number
}

export interface DockerContainer {
  id: string
  short_id: string
  name: string
  image: string
  image_id: string
  command: string
  state: string
  status: string
  ports: string[]
  created: string
}

export interface DockerContainerDetail {
  id: string
  short_id: string
  name: string
  image: string
  image_id: string
  created?: string
  state: {
    status: string
    running: boolean
    paused: boolean
    restarting: boolean
    oom_killed: boolean
    dead: boolean
    exit_code: number
    error?: string
    health?: string
    started_at?: string
    finished_at?: string
  }
  command: string[]
  restart_policy: { name: string; maximum_retry_count: number }
  restart_count: number
  ports: string[]
  networks: Array<{ name: string; ip_address?: string; ipv6_address?: string; gateway?: string; mac_address?: string }>
  mounts: Array<{ type: string; name?: string; source: string; destination: string; mode?: string; rw: boolean }>
  env: string[]
}

export type DockerContainerAction = 'start' | 'stop' | 'restart'

export interface DockerList<T> {
  items: T[]
  total: number
}

// ---- Compose GitOps (internal/modules/docker/{gitrepo,composeapp,deploy}/dto.go) ----

export type GitAuthType = 'none' | 'ssh_key' | 'token'

export interface GitRepo {
  id: number
  name: string
  description: string
  url: string
  auth_type: GitAuthType
  ssh_key_id?: number
  ssh_key_name?: string
  username: string
  has_token: boolean
  host_key_fingerprint: string
  last_checked_at?: string
  last_check_ok?: boolean
  last_check_error?: string
  created_at: string
  updated_at: string
}

export interface GitRepoCreateRequest {
  name: string
  description?: string
  url: string
  auth_type: GitAuthType
  ssh_key_id?: number
  username?: string
  token?: string
}

export type GitRepoUpdateRequest = Partial<GitRepoCreateRequest>

export interface GitRepoProbeRequest {
  repo_id?: number
  url: string
  auth_type: GitAuthType
  ssh_key_id?: number
  username?: string
  token?: string
}

export interface GitRepoListQuery {
  page?: number
  page_size?: number
  search?: string
}

export interface GitRepoListResponse {
  items: GitRepo[]
  total: number
  page: number
  page_size: number
}

export interface GitRepoTestResult {
  ok: boolean
  message?: string
  branches?: string[]
  default_branch?: string
  checked_at: string
  host_key_fingerprint?: string
}

export interface GitBranches {
  branches: string[]
  default_branch: string
}

export interface GitComposeDirs {
  branch: string
  dirs: string[]
}

export type ComposeRuntimeState = 'not_deployed' | 'deployed' | 'stopped'
export type ComposeLiveStatus = 'synced' | 'out_of_sync' | 'stopped' | 'not_deployed' | 'unknown'
export type ComposeDeployAction = 'up' | 'pull' | 'down'
export type ComposeDeployStatus = 'pending' | 'running' | 'succeeded' | 'failed'

export interface ComposeApp {
  id: number
  name: string
  description: string
  repo_id: number
  repo_name: string
  branch: string
  path: string
  host_id: number
  host_name: string
  project_name: string
  env_keys: string[]
  env_revision: number
  last_deployed_sha: string
  last_deployed_env_revision?: number
  last_deploy_status: ComposeDeployStatus | ''
  runtime_state: ComposeRuntimeState
  ever_deployed: boolean
  created_at: string
  updated_at: string
}

export interface ComposeAppCreateRequest {
  name: string
  description?: string
  repo_id: number
  branch: string
  path?: string
  host_id: number
  project_name: string
}

export type ComposeAppUpdateRequest = Partial<ComposeAppCreateRequest>

export interface ComposeAppListQuery {
  page?: number
  page_size?: number
  search?: string
  repo_id?: number
  host_id?: number
}

export interface ComposeAppListResponse {
  items: ComposeApp[]
  total: number
  page: number
  page_size: number
}

/** Merge change: unset keys are removed, then set keys are written. */
export interface ComposeEnvChange {
  set?: Record<string, string>
  unset?: string[]
}

export interface ComposeEnvKeys {
  keys: string[]
  revision: number
}

export interface ComposeFileEntry {
  path: string
  content: string
}

export interface ComposeFiles {
  ref: string
  sha: string
  path: string
  files: ComposeFileEntry[]
}

export interface ComposeServiceStatus {
  name: string
  expected_image?: string
  images: string[]
  running: number
  total: number
  drift: boolean
}

export interface ComposeLastDeployment {
  id: number
  action: ComposeDeployAction
  status: ComposeDeployStatus
  commit_sha: string
  finished_at?: string
}

/** Reasons behind an out_of_sync or unknown status; mirrors composeapp/status.go. */
export const composeStatusReasons = [
  'new_commit', 'env_changed', 'source_changed', 'runtime_drift',
  'git_unreachable', 'host_unreachable', 'runtime_unknown',
] as const
export type ComposeStatusReason = typeof composeStatusReasons[number]

export interface ComposeStatus {
  status: ComposeLiveStatus
  reasons: ComposeStatusReason[]
  head_sha: string
  deployed_sha: string
  services: ComposeServiceStatus[]
  last_deployment?: ComposeLastDeployment
}

export interface ComposeDeployRequest {
  action: ComposeDeployAction
  commit_sha?: string
  remove_volumes?: boolean
  confirm_project?: string
}

export interface ComposeRemoveOptions {
  mode?: 'teardown' | 'detach'
  remove_volumes?: boolean
  confirm_project?: string
}

export interface ComposeDeleteResult {
  leftover_note: boolean
}

export interface ComposeDeployment {
  id: number
  app_id: number
  action: ComposeDeployAction
  commit_sha: string
  remove_volumes: boolean
  status: ComposeDeployStatus
  error: string
  actor_user_id?: number
  created_at: string
  started_at?: string
  finished_at?: string
}

export interface ComposeDeploymentDetail extends ComposeDeployment {
  output: string
  services: Record<string, string>
  volumes: string[]
  manifest: string[]
}

export interface ComposeDeploymentListResponse {
  items: ComposeDeployment[]
  total: number
  page: number
  page_size: number
}
