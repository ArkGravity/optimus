import type { AxiosInstance } from 'axios'

import type { Envelope } from '@/types/api'
import type {
  SecurityGroupSummary,
  SecurityGroupDetail,
  DatabaseSummary,
  InstanceSummary,
  ListResponse,
  SubnetDetail,
  SubnetSummary,
  VPCSummary,
  AssetKey,
  Provider,
  TagOp,
  FirewallSummary,
  FirewallDetail,
  AssetFamily,
  RelatedResponse,
  TimelineFamily,
} from '@/types/assets'

// The plural route segment of each singular family; the one mapping used by
// requests and links.
export const familySegment: Record<AssetFamily, TimelineFamily> = {
  instance: 'instances',
  vpc: 'vpcs',
  subnet: 'subnets',
  firewall: 'firewalls',
  database: 'databases',
}

export interface ResourceListParams {
  provider?: Provider
  project_id?: string
  zone?: string
  account_id?: number
  region?: string
  q?: string
  include_deleted?: boolean
  page?: number
  size?: number
}

export interface SecurityGroupListParams extends ResourceListParams { vpc_id?: string }

// Tag filters of the family lists, standalone subnets included; the nested
// subnet list refuses them.
export interface TagFilterParams {
  tag_key?: string
  tag_op?: TagOp
  tag_value?: string
}

// A relation drill-down on a family list: both fields or neither, a tuple of
// the drill-down matrix (views/assets/components/relation-filter.ts).
export interface RelationListParams {
  related_to?: AssetKey
  relation?: string
}

export interface InstanceListParams extends ResourceListParams, TagFilterParams, RelationListParams {
  ip?: string
  state?: string
  vpc_id?: string
}

export interface VPCListParams extends ResourceListParams, TagFilterParams {}

export interface FirewallListParams extends ResourceListParams, TagFilterParams, RelationListParams { network_ref?: string }
export interface ResourceDetailParams { include_deleted?: boolean }

export interface DatabaseListParams extends ResourceListParams, TagFilterParams, RelationListParams {
  engine?: string
  status?: string
}

export interface SubnetListParams {
  q?: string
  include_deleted?: boolean
  page?: number
  size?: number
}

// The standalone subnet list rejects explicit empty values, so empty, null
// and undefined parameters are omitted.
function present<T extends object>(params: T): Partial<T> {
  const out: Partial<T> = {}
  for (const [key, value] of Object.entries(params) as [keyof T, T[keyof T]][]) {
    if (value === undefined || value === null || value === '') continue
    out[key] = value
  }
  return out
}

export function makeAssetsResourceApi(client: AxiosInstance) {
  async function get<T>(family: string, key: AssetKey | number, params?: ResourceDetailParams): Promise<T> {
    const path = `/assets/${family}/${encodeURIComponent(String(key))}`
    const response = params
      ? await client.get<Envelope<T>>(path, { params })
      : await client.get<Envelope<T>>(path)
    return response.data.data
  }
  return {
    getInstance: (key: AssetKey | number, params?: ResourceDetailParams) => get<InstanceSummary>('instances', key, params),
    getVPC: (key: AssetKey | number, params?: ResourceDetailParams) => get<VPCSummary>('vpcs', key, params),
    getDatabase: (key: AssetKey | number, params?: ResourceDetailParams) => get<DatabaseSummary>('databases', key, params),
    getSubnet: (key: AssetKey | number, params?: ResourceDetailParams) => get<SubnetDetail>('subnets', key, params),
    // Every subnet, orphans included; account_id=0 means all accounts here.
    listStandaloneSubnets: async (params: ResourceListParams & TagFilterParams & RelationListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<SubnetSummary>>>('/assets/subnets', { params: present(params) })
      return response.data.data
    },
    getFirewall: (key: AssetKey | number, params?: ResourceDetailParams) => get<FirewallDetail>('firewalls', key, params),
    listFirewalls: async (params: FirewallListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<FirewallSummary>>>('/assets/firewalls', { params })
      return response.data.data
    },
    listSecurityGroups: async (params: SecurityGroupListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<SecurityGroupSummary>>>('/assets/security-groups', { params })
      return response.data.data
    },
    getSecurityGroup: async (id: number) => {
      const response = await client.get<Envelope<SecurityGroupDetail>>(`/assets/security-groups/${id}`)
      return response.data.data
    },
    listInstances: async (params: InstanceListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<InstanceSummary>>>('/assets/instances', { params })
      return response.data.data
    },
    listVPCs: async (params: VPCListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<VPCSummary>>>('/assets/vpcs', { params })
      return response.data.data
    },
    listSubnets: async (vpcRowID: AssetKey | number, params?: SubnetListParams) => {
      const path = `/assets/vpcs/${encodeURIComponent(String(vpcRowID))}/subnets`
      const response = params
        ? await client.get<Envelope<ListResponse<SubnetSummary>>>(path, { params })
        : await client.get<Envelope<ListResponse<SubnetSummary>>>(path)
      return response.data.data
    },
    // One-hop relationships of a live source; the request carries no params.
    getRelated: async (family: AssetFamily, key: AssetKey | number) => {
      const response = await client.get<Envelope<RelatedResponse>>(`/assets/${familySegment[family]}/${encodeURIComponent(String(key))}/related`)
      return response.data.data
    },
    listDatabases: async (params: DatabaseListParams = {}) => {
      const response = await client.get<Envelope<ListResponse<DatabaseSummary>>>('/assets/databases', { params })
      return response.data.data
    },
  }
}

export type AssetsResourceApi = ReturnType<typeof makeAssetsResourceApi>
