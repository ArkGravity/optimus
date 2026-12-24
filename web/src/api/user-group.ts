import type { AxiosInstance } from 'axios'
import type { Envelope } from '@/types/api'

export interface UserGroupSummary {
  id: number
  code: string
  name: string
  description: string
  member_count: number
  created_at: string
  updated_at: string
}

export interface UserGroupMember {
  id: number
  username: string
  display_name: string
}

export interface UserGroupDetail extends UserGroupSummary {
  members: UserGroupMember[]
}

export interface UserGroupCreateRequest {
  code: string
  name: string
  description: string
}

export interface UserGroupUpdateRequest {
  name?: string
  description?: string
}

export interface UserGroupSetMembersRequest {
  user_ids: number[]
}

/**
 * Write responses carry the full detail only when the caller also holds
 * system:user_group:read; otherwise they are {id}. Callers re-read the list
 * or detail instead of reading detail fields from a write response.
 */
export type UserGroupWriteResult = UserGroupDetail | { id: number }

export function makeUserGroupApi(client: AxiosInstance) {
  const base = '/system/user-groups'
  return {
    list: async () => {
      const r = await client.get<Envelope<UserGroupSummary[]>>(base)
      return r.data.data
    },
    get: async (id: number) => {
      const r = await client.get<Envelope<UserGroupDetail>>(`${base}/${id}`)
      return r.data.data
    },
    create: async (body: UserGroupCreateRequest) => {
      const r = await client.post<Envelope<UserGroupWriteResult>>(base, body)
      return r.data.data
    },
    update: async (id: number, body: UserGroupUpdateRequest) => {
      const r = await client.put<Envelope<UserGroupWriteResult>>(`${base}/${id}`, body)
      return r.data.data
    },
    setMembers: async (id: number, body: UserGroupSetMembersRequest) => {
      const r = await client.put<Envelope<UserGroupWriteResult>>(`${base}/${id}/members`, body)
      return r.data.data
    },
    remove: async (id: number) => {
      await client.delete<Envelope<unknown>>(`${base}/${id}`)
    }
  }
}

export type UserGroupApi = ReturnType<typeof makeUserGroupApi>
