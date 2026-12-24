import type { AxiosInstance } from 'axios'
import type { Envelope } from '@/types/api'

export type PolicySubjectType = 'user' | 'group' | 'role'
export type PolicyKind = 'resource_read' | 'account_action'
export type PolicyAccountMode = 'one' | 'all'
export type PolicyFamily = 'instance' | 'network' | 'firewall' | 'database'
export type PolicyAction = 'operate' | 'manage'
export type GrantSource = 'direct' | 'group' | 'role'

export const POLICY_FAMILIES: readonly PolicyFamily[] = ['instance', 'network', 'firewall', 'database']
/** Families that accept region, name and tag conditions. */
export const CONDITION_FAMILIES: readonly PolicyFamily[] = ['instance', 'database']

/**
 * Create, update and preview payload. The server decodes it strictly: unknown
 * fields and non-string tag values are rejected, so send exactly these keys.
 */
export interface PolicyInput {
  name: string
  description: string
  subject_type: PolicySubjectType | ''
  subject_id: number
  kind: PolicyKind
  account_mode: PolicyAccountMode
  cloud_account_id: number | null
  families: PolicyFamily[]
  regions: string[]
  name_pattern: string
  tag_exact: Record<string, string>
  tag_present: string[]
  action: PolicyAction | ''
  confirm_all_accounts: boolean
}

// PolicyUpdateInput adds the updated_at of the version the editor opened;
// the server refuses a stale one with 46103 instead of overwriting.
export interface PolicyUpdateInput extends PolicyInput {
  expected_updated_at: string
}

export interface PolicyView {
  id: number
  name: string
  description: string
  subject_type: PolicySubjectType
  subject_id: number
  subject_name: string
  kind: PolicyKind
  account_mode: PolicyAccountMode
  cloud_account_id: number | null
  account_name: string
  families: PolicyFamily[]
  regions: string[]
  name_pattern: string
  tag_exact: Record<string, string>
  tag_present: string[]
  action: PolicyAction | ''
  created_by: number | null
  created_at: string
  updated_at: string
}

/** Write responses carry the policy only for callers holding system:data_policy:read. */
export type PolicyWriteResult = PolicyView | { id: number }

export interface PolicyListQuery {
  subject_type?: PolicySubjectType
  subject_id?: number
  account_id?: number
  kind?: PolicyKind
}

export interface PolicyAccountOption {
  id: number
  name: string
  provider: string
  enabled_regions: string[]
}

export interface PolicySubjectOption {
  id: number
  name: string
}

export interface PolicyPreviewResult {
  counts: Partial<Record<PolicyFamily, number>>
}

export interface EffectiveGrant {
  policy: PolicyView
  source: GrantSource
  source_name: string
}

export function makeDataPolicyApi(client: AxiosInstance) {
  const base = '/system/data-policies'
  return {
    list: async (params: PolicyListQuery = {}) => {
      const r = await client.get<Envelope<PolicyView[]>>(base, { params })
      return r.data.data
    },
    get: async (id: number) => {
      const r = await client.get<Envelope<PolicyView>>(`${base}/${id}`)
      return r.data.data
    },
    create: async (body: PolicyInput) => {
      const r = await client.post<Envelope<PolicyWriteResult>>(base, body)
      return r.data.data
    },
    update: async (id: number, body: PolicyUpdateInput) => {
      const r = await client.put<Envelope<PolicyWriteResult>>(`${base}/${id}`, body)
      return r.data.data
    },
    remove: async (id: number) => {
      await client.delete<Envelope<unknown>>(`${base}/${id}`)
    },
    accountOptions: async () => {
      const r = await client.get<Envelope<PolicyAccountOption[]>>(`${base}/options/accounts`)
      return r.data.data
    },
    subjectOptions: async (type: PolicySubjectType, q = '') => {
      const r = await client.get<Envelope<PolicySubjectOption[]>>(`${base}/options/subjects`, {
        params: { type, q: q || undefined }
      })
      return r.data.data
    },
    preview: async (body: PolicyInput) => {
      const r = await client.post<Envelope<PolicyPreviewResult>>(`${base}/preview`, body)
      return r.data.data
    },
    effective: async (userId: number) => {
      const r = await client.get<Envelope<EffectiveGrant[]>>(`${base}/effective`, { params: { user_id: userId } })
      return r.data.data
    }
  }
}

export type DataPolicyApi = ReturnType<typeof makeDataPolicyApi>
