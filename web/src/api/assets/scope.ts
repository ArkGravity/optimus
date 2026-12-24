import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type { AssetsScopeSummary } from '@/types/assets'

export function makeAssetsScopeApi(client: AxiosInstance) {
  return {
    get: async () => {
      const response = await client.get<Envelope<AssetsScopeSummary>>('/assets/scope')
      return response.data.data
    },
  }
}

export type AssetsScopeApi = ReturnType<typeof makeAssetsScopeApi>
