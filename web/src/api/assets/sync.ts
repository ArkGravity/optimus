import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type { HealthResourceType, HealthResponse, HealthState, ListResponse, LocationType, Provider, RoundState, SyncRound, SyncRoundDetail, SyncRoundSummary, SyncRunResourceType, SyncRunStatus, SyncRunSummary } from '@/types/assets'

export interface SyncRunListParams {
  provider?: Provider
  location_type?: LocationType
  location?: string
  account_id?: number
  resource_type?: SyncRunResourceType
  status?: SyncRunStatus
  started_after?: string
  // A visible planning head: the head and its child runs.
  round_id?: number
  // A run to locate: the server returns the page holding it and ignores page.
  focus_run?: number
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

export interface SyncRoundListParams {
  account_id?: number
  provider?: Provider
  state?: RoundState
  latest?: boolean
  skipped?: boolean
  page?: number
  size?: number
}

// List responses carry the as_of every derived state was computed at.
// page is the page returned; focused is present only for a focus_run request:
// true when the run is in items, false when it is unavailable and page 1 is returned.
export type SyncRunsPage = ListResponse<SyncRunSummary> & { as_of: string; page: number; focused?: boolean }
export type SyncRoundsPage = ListResponse<SyncRound> & { as_of: string }

export function makeAssetsSyncApi(client: AxiosInstance) {
  return {
    listRuns: async (params: SyncRunListParams = {}) => {
      const response = await client.get<Envelope<SyncRunsPage>>('/assets/sync-runs', { params })
      return response.data.data
    },
    listRounds: async (params: SyncRoundListParams = {}) => {
      const response = await client.get<Envelope<SyncRoundsPage>>('/assets/sync-rounds', { params })
      return response.data.data
    },
    getRound: async (id: number) => {
      const response = await client.get<Envelope<SyncRoundDetail>>(`/assets/sync-rounds/${id}`)
      return response.data.data
    },
    getRoundSummary: async (params: { provider?: Provider } = {}) => {
      const response = await client.get<Envelope<SyncRoundSummary>>('/assets/sync-rounds/summary', { params })
      return response.data.data
    },
    getSyncHealth: async (params: SyncHealthParams = {}) => {
      const response = await client.get<Envelope<HealthResponse>>('/assets/sync-health', { params })
      return response.data.data
    },
  }
}

export type AssetsSyncApi = ReturnType<typeof makeAssetsSyncApi>
