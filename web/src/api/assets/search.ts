import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type { Provider, SearchFamily, SearchResponse, TagOp } from '@/types/assets'

export type { SearchFamily } from '@/types/assets'

// Request inputs of GET /assets/search. q_mode applies only to a non-empty q;
// the response's match is an echo and never a request input.
export interface SearchParams {
  family: SearchFamily
  q?: string
  q_mode?: 'auto' | 'text'
  ip?: string
  cidr?: string
  tag_key?: string
  tag_op?: TagOp
  tag_value?: string
  provider?: Provider
  account_id?: number
  project_id?: string
  region?: string
  page?: number
  size?: number
}

export function makeAssetsSearchApi(client: AxiosInstance) {
  return {
    searchAssets: async (params: SearchParams): Promise<SearchResponse> => {
      const response = await client.get<Envelope<SearchResponse>>('/assets/search', { params })
      return response.data.data
    },
  }
}

export type AssetsSearchApi = ReturnType<typeof makeAssetsSearchApi>
