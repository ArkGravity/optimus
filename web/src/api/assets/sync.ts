import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type { HealthResourceType, HealthResponse, HealthState, ListResponse, LocationType, Provider, SyncRunResourceType, SyncRunStatus, SyncRunSummary } from '@/types/assets'

export interface SyncRunListParams {
  provider?: Provider
  location_type?: LocationType
  location?: string
  account_id?: number
  resource_type?: SyncRunResourceType
  status?: SyncRunStatus
  started_after?: string
  page?: number
  size?: number
}

export interface SyncHealthParams {
  account_id?: number
  provider?: Provider
  resource_type?: HealthResourceType
  state?: HealthState
  page?: number
  size?: number
}

export function makeAssetsSyncApi(client: AxiosInstance) {
  return {
    listRuns: async (params: SyncRunListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<SyncRunSummary>>>('/assets/sync-runs', { params })
      return response.data.data
    },
    getSyncHealth: async (params: SyncHealthParams = {}) => {
      const response = await client.get<Envelope<HealthResponse>>('/assets/sync-health', { params })
      return response.data.data
    },
  }
}

export type AssetsSyncApi = ReturnType<typeof makeAssetsSyncApi>
