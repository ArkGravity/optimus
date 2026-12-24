<template>
  <a-card>
    <div class="filter-row u-mb-16">
      <a-input-search
        v-model:value="searchInput"
        :placeholder="$t('system.users.search_placeholder')"
        style="width: 280px;"
        allow-clear
        @search="onSearch"
        @change="onSearchInputChange"
      />
      <a-select
        v-model:value="statusInput"
        style="width: 140px;"
        :options="statusOptions"
        @change="onStatusChange"
      />
      <a-button v-permission="'system:user:write'" type="primary" @click="openCreate">
        {{ $t('system.users.create') }}
      </a-button>
    </div>

    <a-table
      :columns="columns"
      :data-source="table.items.value"
      :loading="table.loading.value"
      :pagination="false"
      row-key="id"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'status'">
          <a-badge
            :status="record.status === 'enabled' ? 'success' : 'default'"
            :text="record.status === 'enabled' ? $t('system.users.status_enabled') : $t('system.users.status_disabled')"
          />
        </template>
        <template v-else-if="column.key === 'last_login_at'">
          {{ record.last_login_at ? formatTime(record.last_login_at) : '—' }}
        </template>
        <template v-else-if="column.key === 'created_at'">
          {{ formatTime(record.created_at) }}
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-space>
            <a v-permission="'system:user:write'" @click="openEdit(record)">{{ $t('system.users.action_edit') }}</a>
            <a v-permission="'system:user:write'" @click="openRoles(record)">{{ $t('system.users.action_roles') }}</a>
            <a v-permission="'system:data_policy:read'" class="grants-user" @click="openGrants(record)">{{ $t('system.users.action_grants') }}</a>
            <a v-permission="'system:user:reset_pass'" @click="openResetPassword(record)">{{ $t('system.users.action_reset_password') }}</a>
            <a-popconfirm
              :title="record.status === 'enabled' ? $t('confirm.disable_user') : $t('confirm.enable_user')"
              @confirm="toggleStatus(record)"
            >
              <a v-permission="'system:user:write'">
                {{ record.status === 'enabled' ? $t('system.users.action_disable') : $t('system.users.action_enable') }}
              </a>
            </a-popconfirm>
            <a-popconfirm
              :title="$t('confirm.delete_title')"
              :description="$t('confirm.delete_desc')"
              @confirm="remove(record)"
            >
              <a v-permission="'system:user:delete'" :class="{ 'a-disabled': record.username === 'admin' }">
                {{ $t('system.users.action_delete') }}
              </a>
            </a-popconfirm>
          </a-space>
        </template>
      </template>
    </a-table>

    <a-pagination
      class="u-mt-16"
      :current="table.page.value"
      :page-size="table.pageSize.value"
      :total="table.total.value"
      show-size-changer
      @change="table.setPage"
      @show-size-change="(_: number, size: number) => table.setPageSize(size)"
    />

    <UserEditModal v-model:open="editOpen" :initial="editingDetail" @saved="onSaved" />
    <UserRolesModal v-model:open="rolesOpen" :user="rolesUser" @saved="onSaved" />
    <UserResetPasswordModal v-model:open="resetOpen" :user="resetUser" @saved="onSaved" />

    <a-drawer
      :open="grantsOpen"
      :title="grantsUser ? `${$t('system.users.grants_title')} · ${grantsUser.username}` : $t('system.users.grants_title')"
      :width="760"
      @close="closeGrants"
    >
      <a-alert
        v-if="grantsUser?.status === 'disabled'"
        class="grants-disabled-hint u-mb-16"
        type="warning"
        show-icon
        :message="$t('system.users.grants_disabled_hint')"
      />
      <div v-if="grantsUser" class="u-mb-16">
        <a class="grants-direct-link" @click="openDirectPolicies">{{ $t('system.users.grants_direct_link') }}</a>
      </div>
      <a-table
        :columns="grantColumns"
        :data-source="grants"
        :loading="grantsLoading"
        :pagination="false"
        :row-key="(g: EffectiveGrant) => `${g.source}:${g.policy.id}`"
        :locale="{ emptyText: $t('system.users.grants_empty') }"
        size="small"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            {{ record.policy.name }}
          </template>
          <template v-else-if="column.key === 'source'">
            {{ sourceLabel(record.source) }}<template v-if="record.source !== 'direct'"> · {{ record.source_name }}</template>
          </template>
          <template v-else-if="column.key === 'kind'">
            {{ kindLabel(record.policy.kind) }}
          </template>
          <template v-else-if="column.key === 'account'">
            {{ accountLabel(record.policy) }}
          </template>
          <template v-else-if="column.key === 'scope'">
            {{ scopeLabel(record.policy) }}
            <div v-if="conditionsLabel(record.policy)" class="grant-conditions">{{ conditionsLabel(record.policy) }}</div>
          </template>
        </template>
      </a-table>
    </a-drawer>
  </a-card>
</template>

<script setup lang="ts">
import { usePageState } from '@/hooks/usePageState'
import { useRouter } from 'vue-router'
import { computed, inject, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { useTable } from '@/hooks/useTable'
import { isBizError } from '@/utils/http-error'
import UserEditModal from './components/UserEditModal.vue'
import UserRolesModal from './components/UserRolesModal.vue'
import UserResetPasswordModal from './components/UserResetPasswordModal.vue'
import type { UserApi } from '@/api/user'
import type { DataPolicyApi, EffectiveGrant } from '@/api/data-policy'
import { useDataPolicyLabels } from '@/views/system/data-policies/labels'
import type { UserSummary, UserDetail, UserListQuery } from '@/types/api'
import { formatDateTime } from '@/utils/date-time'

const { t } = useI18n()
const userApi = inject<UserApi>('userApi')!
const dataPolicyApi = inject<DataPolicyApi>('dataPolicyApi')!
const router = useRouter()
const { sourceLabel, kindLabel, accountLabel, scopeLabel, conditionsLabel } = useDataPolicyLabels()

type UserFilters = UserListQuery

const searchInput = ref('')
const statusInput = ref<'' | 'enabled' | 'disabled'>('')
const statusOptions = computed(() => [
  { value: '', label: t('system.users.filter_status_all') },
  { value: 'enabled', label: t('system.users.status_enabled') },
  { value: 'disabled', label: t('system.users.status_disabled') }
])

const table = useTable<UserSummary, UserFilters>({
  fetcher: async ({ page, pageSize, filters }) => {
    const r = await userApi.list({
      page,
      page_size: pageSize,
      search: filters?.search || undefined,
      status: filters?.status || undefined
    })
    return { items: r.items, total: r.total }
  }
})

const columns = computed(() => [
  { key: 'username',     title: t('system.users.col_username'),     dataIndex: 'username' },
  { key: 'email',        title: t('system.users.col_email'),        dataIndex: 'email' },
  { key: 'display_name', title: t('system.users.col_display_name'), dataIndex: 'display_name', className: 'u-nowrap' },
  // Short status, timestamp and action cells stay on one line; username and
  // email absorb any remaining width pressure.
  { key: 'status',       title: t('system.users.col_status'), className: 'u-nowrap' },
  { key: 'last_login_at',title: t('system.users.col_last_login'), className: 'u-nowrap' },
  { key: 'created_at',   title: t('system.users.col_created_at'), className: 'u-nowrap' },
  { key: 'actions',      title: t('system.users.col_actions'), className: 'u-nowrap' }
])

const editOpen = ref(false)
const editingDetail = ref<UserDetail | null>(null)
const rolesOpen = ref(false)
const rolesUser = ref<UserDetail | null>(null)
const resetOpen = ref(false)
const resetUser = ref<UserDetail | null>(null)

function onSearch(v: string) { table.setFilters({ search: v || undefined }) }
function onSearchInputChange(e: Event) {
  const target = e.target as HTMLInputElement | null
  if (target && target.value === '') table.setFilters({ search: undefined })
}
function onStatusChange(v: '' | 'enabled' | 'disabled') {
  table.setFilters({ status: v || undefined })
}

function openCreate() {
  editingDetail.value = null
  editOpen.value = true
}
async function openEdit(r: UserSummary) {
  try {
    editingDetail.value = await userApi.get(r.id)
    editOpen.value = true
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  }
}
async function openRoles(r: UserSummary) {
  try {
    rolesUser.value = await userApi.get(r.id)
    rolesOpen.value = true
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  }
}
function openResetPassword(r: UserSummary) {
  resetUser.value = { ...(r as unknown as UserDetail) }
  resetOpen.value = true
}

async function toggleStatus(r: UserSummary) {
  const next = r.status === 'enabled' ? 'disabled' : 'enabled'
  try {
    await userApi.setStatus(r.id, { status: next })
    message.success(t('system.users.status_ok'))
    await table.reload()
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  }
}

async function remove(r: UserSummary) {
  if (r.username === 'admin') return
  try {
    await userApi.remove(r.id)
    message.success(t('system.users.delete_ok'))
    await table.reload()
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  }
}

function onSaved() { table.reload() }

// Effective data policies, gated by system:data_policy:read on the action.
const grantsOpen = ref(false)
const grantsUser = ref<UserSummary | null>(null)
const grants = ref<EffectiveGrant[]>([])
const grantsLoading = ref(false)
let grantsSeq = 0
const grantColumns = computed(() => [
  { key: 'name', title: t('system.data_policies.col_name') },
  { key: 'source', title: t('system.users.grants_col_source'), className: 'u-nowrap' },
  { key: 'kind', title: t('system.data_policies.col_kind'), className: 'u-nowrap' },
  { key: 'account', title: t('system.data_policies.col_account') },
  { key: 'scope', title: t('system.data_policies.col_scope') }
])

async function openGrants(r: UserSummary) {
  const seq = ++grantsSeq
  grantsUser.value = r
  grants.value = []
  grantsOpen.value = true
  grantsLoading.value = true
  try {
    const list = await dataPolicyApi.effective(r.id)
    if (seq === grantsSeq) grants.value = list
  } catch (e) {
    if (seq === grantsSeq) message.error(isBizError(e) ? e.message : t('network.error'))
  } finally {
    if (seq === grantsSeq) grantsLoading.value = false
  }
}
function closeGrants() {
  grantsSeq++
  grantsOpen.value = false
  grantsLoading.value = false
  grants.value = []
}
function openDirectPolicies() {
  const u = grantsUser.value
  if (!u) return
  closeGrants()
  void router.push({
    path: '/system/data-policies',
    query: { subject_type: 'user', subject_id: String(u.id), subject_name: u.username }
  })
}

// Minute precision keeps both timestamp columns compact enough for one line.
const timeFormat: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit'
}
function formatTime(iso: string): string {
  return formatDateTime(iso, iso, timeFormat)
}

onMounted(() => { table.reload() })
usePageState({ searchInput, statusInput })

</script>

<style scoped lang="scss">
.filter-row {
  display: flex;
  gap: 12px;
  align-items: center;
}
.grant-conditions {
  color: var(--ant-color-text-secondary);
  font-size: 12px;
}
.a-disabled {
  color: var(--ant-color-text-disabled);
  pointer-events: none;
}
</style>
