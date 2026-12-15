import type { AxiosInstance } from 'axios'
import type { Envelope } from '@/types/api'
import type {
  DockerHost, DockerHostCreateRequest, DockerHostUpdateRequest,
  DockerHostListQuery, DockerHostListResponse, DockerHostProbeRequest, DockerHostTestResult,
} from '@/types/docker'

/**
 * Probe and test open two SSH connections and run the compose checks; the
 * server allows them 70 seconds, so the client waits longer than the default.
 */
export const HOST_CHECK_TIMEOUT_MS = 75_000

/** Docker host CRUD client. Maps 1:1 to /api/v1/docker/hosts. */
export function makeDockerHostApi(client: AxiosInstance) {
  const base = '/docker/hosts'
  return {
    list: async (params: DockerHostListQuery = {}) => {
      const r = await client.get<Envelope<DockerHostListResponse>>(base, { params })
      return r.data.data
    },
    get: async (id: number) => {
      const r = await client.get<Envelope<DockerHost>>(`${base}/${id}`)
      return r.data.data
    },
    create: async (body: DockerHostCreateRequest) => {
      const r = await client.post<Envelope<DockerHost>>(base, body)
      return r.data.data
    },
    update: async (id: number, body: DockerHostUpdateRequest) => {
      const r = await client.put<Envelope<DockerHost>>(`${base}/${id}`, body)
      return r.data.data
    },
    remove: async (id: number) => {
      await client.delete<Envelope<null>>(`${base}/${id}`)
    },
    probe: async (body: DockerHostProbeRequest) => {
      const r = await client.post<Envelope<DockerHostTestResult>>(`${base}/probe`, body, {
        timeout: HOST_CHECK_TIMEOUT_MS,
      })
      return r.data.data
    },
    test: async (id: number) => {
      const r = await client.post<Envelope<DockerHostTestResult>>(`${base}/${id}/test`, undefined, {
        timeout: HOST_CHECK_TIMEOUT_MS,
      })
      return r.data.data
    },
    /** Forget the pinned SSH host key; the next successful connection pins the key presented. */
    retrust: async (id: number) => {
      await client.post<Envelope<{ ok: boolean }>>(`${base}/${id}/retrust`)
    },
  }
}

export type DockerHostApi = ReturnType<typeof makeDockerHostApi>
