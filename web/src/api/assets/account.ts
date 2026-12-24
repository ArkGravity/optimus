import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type {
  CloudAccountDetail,
  CloudAccountSummary,
  CloudAccountWriteResult,
  CreateCloudAccountRequest,
  ListResponse,
  UpdateCloudAccountRequest,
  Provider,
  RegionOptionsResponse,
} from '@/types/assets'

export interface AssetsAccountListParams {
  q?: string
  provider?: Provider
  enabled?: boolean
  page?: number
  size?: number
}

// An existing account is addressed by ID only: the server then uses its stored
// key, provider and project and checks manage on that account.
export type RegionOptionsParams =
  | { account_id: number }
  | { provider: Provider; cloudkey_id: number; project_id?: string }

export function makeAssetsAccountApi(client: AxiosInstance) {
  const base = '/assets/cloud-accounts'

  return {
    regionOptions: async (params: RegionOptionsParams) => {
      const response = await client.get<Envelope<RegionOptionsResponse>>(`${base}/region-options`, { params })
      return response.data.data
    },
    list: async (params: AssetsAccountListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<CloudAccountSummary>>>(base, { params })
      return response.data.data
    },
    get: async (id: number) => {
      const response = await client.get<Envelope<CloudAccountDetail>>(`${base}/${id}`)
      return response.data.data
    },
    create: async (request: CreateCloudAccountRequest) => {
      const response = await client.post<Envelope<CloudAccountWriteResult>>(base, request)
      return response.data.data
    },
    update: async (id: number, request: UpdateCloudAccountRequest) => {
      const response = await client.put<Envelope<CloudAccountWriteResult>>(`${base}/${id}`, request)
      return response.data.data
    },
    remove: async (id: number) => {
      const response = await client.delete<Envelope<{ id: number }>>(`${base}/${id}`)
      return response.data.data
    },
    triggerSync: async (id: number) => {
      const response = await client.post<Envelope<{ queued: boolean; started_at: string }>>(`${base}/${id}/sync`)
      return response.data.data
    },
  }
}

export type AssetsAccountApi = ReturnType<typeof makeAssetsAccountApi>
