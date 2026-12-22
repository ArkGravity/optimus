import type { AxiosInstance } from 'axios'
import type { Envelope } from '@/types/api'
import type { GitComposeDirs } from '@/types/docker'
import type {
  GitBranches, GitRepo, GitRepoCreateRequest, GitRepoListQuery,
  GitRepoListResponse, GitRepoProbeRequest, GitRepoTestResult, GitRepoUpdateRequest,
} from '@/types/git-repo'

/** Git repository client. Maps 1:1 to /api/v1/docker/git-repos. */
export function makeDockerGitRepoApi(client: AxiosInstance) {
  const base = '/docker/git-repos'
  return {
    list: async (params: GitRepoListQuery = {}) => {
      const r = await client.get<Envelope<GitRepoListResponse>>(base, { params })
      return r.data.data
    },
    get: async (id: number) => {
      const r = await client.get<Envelope<GitRepo>>(`${base}/${id}`)
      return r.data.data
    },
    create: async (body: GitRepoCreateRequest) => {
      const r = await client.post<Envelope<GitRepo>>(base, body)
      return r.data.data
    },
    update: async (id: number, body: GitRepoUpdateRequest) => {
      const r = await client.put<Envelope<GitRepo>>(`${base}/${id}`, body)
      return r.data.data
    },
    remove: async (id: number) => {
      await client.delete<Envelope<null>>(`${base}/${id}`)
    },
    probe: async (body: GitRepoProbeRequest) => {
      const r = await client.post<Envelope<GitRepoTestResult>>(`${base}/probe`, body)
      return r.data.data
    },
    test: async (id: number) => {
      const r = await client.post<Envelope<GitRepoTestResult>>(`${base}/${id}/test`)
      return r.data.data
    },
    retrust: async (id: number) => {
      const r = await client.post<Envelope<GitRepo>>(`${base}/${id}/retrust`)
      return r.data.data
    },
    branches: async (id: number) => {
      const r = await client.get<Envelope<GitBranches>>(`${base}/${id}/branches`)
      return r.data.data
    },
    composeDirs: async (id: number, branch: string) => {
      const r = await client.get<Envelope<GitComposeDirs>>(`${base}/${id}/compose-dirs`, { params: { branch } })
      return r.data.data
    },
  }
}

export type DockerGitRepoApi = ReturnType<typeof makeDockerGitRepoApi>
