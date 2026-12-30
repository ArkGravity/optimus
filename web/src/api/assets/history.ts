import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type {
  AssetKey,
  ChangeFamily,
  ChangeListResponse,
  ChangeSource,
  Provider,
  TimelineFamily,
  TimelineResponse,
} from '@/types/assets'

export type PageDirection = 'older' | 'newer'

// Inputs of GET /assets/changes. kind is a comma list; account_deleted and
// account_delete are API-only and never offered by the UI.
export interface ChangeListParams {
  since?: string
  until?: string
  provider?: Provider
  // A decimal string from 1 to MaxInt64, sent digit for digit: IDs beyond
  // JavaScript's safe integer range must not be rounded.
  account_id?: string
  family?: ChangeFamily
  kind?: string
  source?: ChangeSource
  region?: string
  field?: string
  cursor?: string
  direction?: PageDirection
  size?: number
}

export interface TimelineParams {
  cursor?: string
  direction?: PageDirection
  size?: number
}

// The history routes reject explicit empty values (region=, size=) with
// 40002, so empty, null and undefined parameters are omitted.
function present<T extends object>(params: T): Partial<T> {
  const out: Partial<T> = {}
  for (const [key, value] of Object.entries(params) as [keyof T, T[keyof T]][]) {
    if (value === undefined || value === null || value === '') continue
    out[key] = value
  }
  return out
}

export function makeAssetsHistoryApi(client: AxiosInstance) {
  return {
    listChanges: async (params: ChangeListParams): Promise<ChangeListResponse> => {
      const response = await client.get<Envelope<ChangeListResponse>>('/assets/changes', { params: present(params) })
      return response.data.data
    },
    getTimeline: async (family: TimelineFamily, key: AssetKey | number, params: TimelineParams = {}): Promise<TimelineResponse> => {
      const path = `/assets/${family}/${encodeURIComponent(String(key))}/changes`
      const response = await client.get<Envelope<TimelineResponse>>(path, { params: present(params) })
      return response.data.data
    },
  }
}

export type AssetsHistoryApi = ReturnType<typeof makeAssetsHistoryApi>
