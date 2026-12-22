// ---- Git repositories (internal/modules/credentials/gitrepo/dto.go) ----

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
