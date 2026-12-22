import type { AxiosInstance } from 'axios'
import type { Envelope } from '@/types/api'
import type {
  ComposeApp, ComposeAppCreateRequest, ComposeEnvChange, ComposeAppListQuery, ComposeAppListResponse,
  ComposeAppUpdateRequest, ComposeDeleteResult, ComposeDeployment, ComposeDeploymentDetail,
  ComposeDeploymentListResponse, ComposeDeployRequest, ComposeEnvKeys, ComposeFiles,
  ComposeRemoveOptions, ComposeStatus, GitComposeDirs,
} from '@/types/docker'

/**
 * Delete runs the teardown synchronously; the server bounds it with
 * TeardownTimeout (3 minutes), so the client waits longer than the default.
 */
export const COMPOSE_DELETE_TIMEOUT_MS = 4 * 60_000

/** Compose application client. Maps 1:1 to /api/v1/docker/compose-apps. */
export function makeDockerComposeAppApi(client: AxiosInstance) {
  const base = '/docker/compose-apps'
  return {
    list: async (params: ComposeAppListQuery = {}) => {
      const r = await client.get<Envelope<ComposeAppListResponse>>(base, { params })
      return r.data.data
    },
    get: async (id: number) => {
      const r = await client.get<Envelope<ComposeApp>>(`${base}/${id}`)
      return r.data.data
    },
    create: async (body: ComposeAppCreateRequest) => {
      const r = await client.post<Envelope<ComposeApp>>(base, body)
      return r.data.data
    },
    update: async (id: number, body: ComposeAppUpdateRequest) => {
      const r = await client.put<Envelope<ComposeApp>>(`${base}/${id}`, body)
      return r.data.data
    },
    remove: async (id: number, options: ComposeRemoveOptions = {}) => {
      const r = await client.delete<Envelope<ComposeDeleteResult>>(`${base}/${id}`, {
        params: options,
        timeout: COMPOSE_DELETE_TIMEOUT_MS,
      })
      return r.data.data
    },
    status: async (id: number) => {
      const r = await client.get<Envelope<ComposeStatus>>(`${base}/${id}/status`)
      return r.data.data
    },
    /** Compose directories at a branch head of a Credentials Git repository. */
    repoDirs: async (repoId: number, branch: string) => {
      const r = await client.get<Envelope<GitComposeDirs>>(`${base}/repo-dirs`, { params: { repo_id: repoId, branch } })
      return r.data.data
    },
    files: async (id: number, ref = 'head') => {
      const r = await client.get<Envelope<ComposeFiles>>(`${base}/${id}/files`, { params: { ref } })
      return r.data.data
    },
    putEnv: async (id: number, change: ComposeEnvChange) => {
      const r = await client.put<Envelope<ComposeEnvKeys>>(`${base}/${id}/env`, change)
      return r.data.data
    },
    deploy: async (id: number, body: ComposeDeployRequest) => {
      const r = await client.post<Envelope<ComposeDeployment>>(`${base}/${id}/deployments`, body)
      return r.data.data
    },
    deployments: async (id: number, params: { page?: number; page_size?: number } = {}) => {
      const r = await client.get<Envelope<ComposeDeploymentListResponse>>(`${base}/${id}/deployments`, { params })
      return r.data.data
    },
    deployment: async (id: number, deploymentId: number) => {
      const r = await client.get<Envelope<ComposeDeploymentDetail>>(`${base}/${id}/deployments/${deploymentId}`)
      return r.data.data
    },
  }
}

export type DockerComposeAppApi = ReturnType<typeof makeDockerComposeAppApi>
