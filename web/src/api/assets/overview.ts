import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type { AssetsOverview, Provider } from '@/types/assets'

export interface OverviewParams {
  provider?: Provider
}

export function makeAssetsOverviewApi(client: AxiosInstance) {
  return {
    // The route rejects an explicit empty provider with 40002, so an absent
    // provider is never sent as a parameter.
    get: async (params: OverviewParams = {}): Promise<AssetsOverview> => {
      const sent: OverviewParams = params.provider ? { provider: params.provider } : {}
      const response = await client.get<Envelope<AssetsOverview>>('/assets/overview', { params: sent })
      return response.data.data
    },
  }
}

export type AssetsOverviewApi = ReturnType<typeof makeAssetsOverviewApi>
