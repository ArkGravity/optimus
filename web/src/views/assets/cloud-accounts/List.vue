<template>
  <a-card>
    <div class="filter-row u-mb-16">
      <a-input-search
        v-model:value="searchInput"
        allow-clear
        :aria-label="t('assets.account.name')"
        :placeholder="t('assets.account.name')"
        style="width: 280px;"
        @search="onSearch"
        @change="onSearchInputChange"
      />
      <a-select
        v-model:value="providerFilter"
        data-testid="provider"
        allow-clear
        :aria-label="t('assets.account.provider')"
        :placeholder="t('assets.account.provider')"
        style="width: 140px;"
        :options="providerOptions"
        @change="onProviderChange"
      />
      <a-select
        v-model:value="enabledFilter"
        allow-clear
        :aria-label="t('assets.account.enabled')"
        :placeholder="t('assets.account.enabled')"
        style="width: 140px;"
        :options="enabledOptions"
        @change="onEnabledChange"
      />
      <a-button data-testid="reset-filters" @click="resetFilters">{{ t('common.reset') }}</a-button>
      <a-button
        v-if="canCreate"
        v-permission="'assets:account:write'"
        data-testid="create-account"
        type="primary"
        @click="openCreate"
      >
        {{ t('assets.account.actions.create') }}
      </a-button>
    </div>

    <a-table
      :columns="columns"
      :data-source="table.items.value"
      :loading="table.loading.value"
      :pagination="false"
      row-key="id"
      :scroll="{ x: 'max-content' }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
        <template v-else-if="record.limited && !limitedVisibleKeys.has(column.key)">—</template>
        <template v-else-if="column.key === 'project_id' || column.key === 'external_account_id'">{{ record[column.key] || t('assets.detail.not_applicable') }}</template>
        <template v-else-if="column.key === 'enabled'">
          <a-tag :color="record.enabled ? 'green' : 'default'">{{ record.enabled ? '✓' : '—' }}</a-tag>
        </template>
        <template v-else-if="column.key === 'last_sync_at'">
          <!-- Health filtered by this account, for whole-account readers who may open sync runs. -->
          <RouterLink v-if="record.last_sync_at && canOpenHealth(record)" :data-testid="`last-sync-${record.id}`" :to="healthLink(record)">
            {{ formatTime(record.last_sync_at) }}
          </RouterLink>
          <template v-else>{{ record.last_sync_at ? formatTime(record.last_sync_at) : '—' }}</template>
        </template>
        <template v-else-if="column.key === 'last_round'">
          <!-- The server sends last_round only to whole-account readers holding both
               sync codes; the link also checks the flag and codes itself, as the
               health link does, so a stale payload cannot link past the route guard. -->
          <RouterLink v-if="record.last_round && canOpenRound(record)" :data-testid="`last-round-${record.id}`" :to="roundLink(record.last_round)">
            <a-tag :color="roundStateColor[record.last_round.state as RoundState] ?? 'default'">
              {{ t(`assets.sync_rounds.state.${record.last_round.state}`) }}
            </a-tag>
            <span class="round-coverage">{{ coveragePercent(record.last_round.coverage) }}</span>
          </RouterLink>
          <template v-else>—</template>
        </template>
        <template v-else-if="column.key === 'last_sync_status'">
          <a-tag v-if="record.last_sync_status" :color="statusColor(record.last_sync_status)">
            {{ t(`assets.sync.run_status.${record.last_sync_status}`) }}
          </a-tag>
          <template v-else>—</template>
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-space>
            <a-button
              v-if="record.can_sync"
              v-permission="'assets:account:write'"
              :data-testid="`sync-${record.id}`"
              type="link"
              :disabled="store.syncInFlight[record.id]"
              :aria-label="t('assets.account.actions.sync_now')"
              @click="syncNow(record)"
            >{{ t('assets.account.actions.sync_now') }}</a-button>
            <a-button
              v-if="record.can_manage"
              v-permission="'assets:account:write'"
              :data-testid="`edit-${record.id}`"
              type="link"
              @click="openEdit(record)"
            >{{ t('assets.account.actions.edit') }}</a-button>
            <a-popconfirm v-if="record.can_manage" :title="t('assets.account.delete_confirm', { name: record.name })" @confirm="remove(record)">
              <a
                v-permission="'assets:account:delete'"
                :data-testid="`delete-${record.id}`"
                class="danger"
              >{{ t('assets.account.actions.delete') }}</a>
            </a-popconfirm>
          </a-space>
        </template>
        <template v-else>{{ record[column.dataIndex] }}</template>
      </template>
    </a-table>

    <a-pagination
      class="u-mt-16"
      :current="table.page.value"
      :page-size="table.pageSize.value"
      :total="table.total.value"
      show-size-changer
      @change="onPageChange"
    />

    <Form :open="formOpen" :editing="editing" @close="closeForm" @saved="onSaved" />
  </a-card>
</template>

<script setup lang="ts">
import { usePageState } from '@/hooks/usePageState'
import { computed, inject, onBeforeUnmount, onMounted, ref, type Ref } from 'vue'
import { message } from 'ant-design-vue'
import { RouterLink } from 'vue-router'
import type { AssetsAccountApi, AssetsAccountListParams } from '@/api/assets/account'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAssetsStore } from '@/stores/assets'
import { canViewSyncHistory, type CloudAccountDetail, type CloudAccountLastRound, type CloudAccountSummary, type Provider, type RoundState } from '@/types/assets'
import { canOpenSection, type SectionAccess } from '@/utils/section-access'
import { bizErrorText, isBizError } from '@/utils/http-error'
import Form from './Form.vue'
import { assetsScopeKey } from '../scope'
import { syncRoundsSection, syncRunsSection } from '../sections'
import { roundStateColor } from '../sync-rounds/rounds'
import { formatDateTime } from '@/utils/date-time'
import { providerLabel, providerOptions } from '@/utils/cloud-provider'

const accountApi = inject<AssetsAccountApi>('assetsAccountApi')!
const { t, te } = useI18n()
const store = useAssetsStore()
const { has } = usePermission()
const scope = inject(assetsScopeKey, ref(null) as Ref<null>)
// Creating needs manage on all accounts; an unknown scope never offers it.
// The pinned actions column is omitted when the caller holds no action permission.
const showActions = computed(() => has('assets:account:write') || has('assets:account:delete'))
const canCreate = computed(() => scope.value?.can_create_account === true)
// Limited rows carry only id, name, provider and the capability flags, so
// every other column (including future ones) renders a dash.
const limitedVisibleKeys = new Set(['provider', 'name', 'actions'])
const searchInput = ref('')
const enabledFilter = ref<boolean | undefined>()
const providerFilter = ref<Provider | undefined>()
const formOpen = ref(false)
const editing = ref<CloudAccountDetail | null>(null)
const ACCOUNT_NOT_FOUND = 43002
let editGeneration = 0
let listGeneration = 0
let alive = true

const enabledOptions = computed(() => [
  { value: true, label: t('assets.account.enabled') },
  { value: false, label: t('system.users.status_disabled') },
])
// Account filters retain the existing workspace keys. Responses and request
// ownership belong only to this mounted list.
const table = {
  page: ref(1), pageSize: ref(20), filters: ref<AssetsAccountListParams>({}),
  items: ref<CloudAccountSummary[]>([]), total: ref(0), loading: ref(false),
  reload: loadAccounts, setFilters: setTableFilters, setPage: setTablePage, setPageSize: setTablePageSize,
}
usePageState({ page: table.page, pageSize: table.pageSize, filters: table.filters }, 'table')
async function loadAccounts() {
  const generation = ++listGeneration
  const owns = () => alive && generation === listGeneration
  table.loading.value = true
  table.items.value = []
  table.total.value = 0
  const filters = table.filters.value
  try {
    const result = await accountApi.list({ page: table.page.value, size: table.pageSize.value, q: filters.q || undefined, enabled: filters.enabled, provider: filters.provider })
    if (!owns()) return
    table.items.value = result.items
    table.total.value = result.total
  } catch (error) {
    if (owns()) throw error
  } finally {
    if (owns()) table.loading.value = false
  }
}
async function setTableFilters(patch: Partial<AssetsAccountListParams>) {
  table.filters.value = { ...table.filters.value, ...patch }
  table.page.value = 1
  await loadAccounts()
}
async function setTablePage(page: number) { table.page.value = page; await loadAccounts() }
async function setTablePageSize(size: number) { table.pageSize.value = size; table.page.value = 1; await loadAccounts() }
const columns = computed(() => [
  { key: 'provider', title: t('assets.account.provider'), dataIndex: 'provider' },
  { key: 'name', title: t('assets.account.name'), dataIndex: 'name' },
  { key: 'project_id', title: t('assets.account.project_id'), dataIndex: 'project_id' },
  { key: 'external_account_id', title: t('assets.account.external_account_id'), dataIndex: 'external_account_id' },
  { key: 'scope_revision', title: t('assets.account.scope_revision'), dataIndex: 'scope_revision' },
  { key: 'cloudkey_name', title: t('assets.account.cloudkey'), dataIndex: 'cloudkey_name' },
  { key: 'regions_count', title: t('assets.account.regions'), dataIndex: 'regions_count' },
  { key: 'enabled', title: t('assets.account.enabled') },
  { key: 'last_sync_at', title: t('assets.cloud_accounts.latest_run') },
  { key: 'last_sync_status', title: t('assets.cloud_accounts.latest_status') },
  { key: 'last_round', title: t('assets.sync_rounds.round') },
  // Fixed so Sync now, Edit and Delete stay in view while the table scrolls.
  ...(showActions.value ? [{ key: 'actions', title: '', width: 240, fixed: 'right' as const }] : []),
])

function showError(error: unknown) {
  message.error(isBizError(error) ? bizErrorText(error, t, te) : t('network.error'))
}
async function runTableAction(action: () => Promise<unknown>) {
  try {
    await action()
  } catch (error) {
    showError(error)
  }
}
async function reloadTable() { await runTableAction(() => table.reload()) }
async function onSearch(value: string) { await runTableAction(() => table.setFilters({ q: value || undefined })) }
async function onSearchInputChange(event: Event) {
  const target = event.target as HTMLInputElement | null
  if (target?.value === '') await runTableAction(() => table.setFilters({ q: undefined }))
}
async function onEnabledChange(value: boolean | undefined) {
  await runTableAction(() => table.setFilters({ enabled: value }))
}
async function onProviderChange(value: Provider | undefined) { await runTableAction(() => table.setFilters({ provider: value })) }
async function resetFilters() {
  searchInput.value = ''
  providerFilter.value = undefined
  enabledFilter.value = undefined
  table.filters.value = {}
  table.page.value = 1
  await reloadTable()
}
async function onPageChange(page: number, size = table.pageSize.value) {
  if (size !== table.pageSize.value) await runTableAction(() => table.setPageSize(size))
  else await runTableAction(() => table.setPage(page))
}
function openCreate() { editGeneration++; editing.value = null; formOpen.value = true }
function closeForm() { editGeneration++; formOpen.value = false; editing.value = null }
async function openEdit(account: CloudAccountSummary) {
  const generation = ++editGeneration
  try {
    const result = await accountApi.get(account.id)
    if (!alive || generation !== editGeneration) return
    editing.value = result
    formOpen.value = true
  } catch (error) {
    if (!alive || generation !== editGeneration) return
    showError(error)
    // The account is gone or no longer visible: drop the stale row.
    if (isBizError(error) && error.code === ACCOUNT_NOT_FOUND) await reloadTable()
  }
}
async function onSaved() { closeForm(); await reloadTable() }

async function syncNow(account: CloudAccountSummary) {
  if (store.syncInFlight[account.id]) return
  store.markSyncStarted(account.id)
  window.setTimeout(() => store.clearSyncStarted(account.id), 30_000)
  try {
    await accountApi.triggerSync(account.id)
    // Short-lived and keyed: rapid clicks across accounts replace one toast instead of stacking.
    message.success({ content: t('assets.account.sync_queued'), key: 'assets-sync-queued', duration: 1.5 })
  } catch (error) {
    showError(error)
  }
}

async function remove(account: CloudAccountSummary) {
  try {
    await accountApi.remove(account.id)
    message.success(t('assets.account.deleted'))
    await table.reload()
  } catch (error) {
    showError(error)
  }
}
function statusColor(status: string) {
  return ({ success: 'green', failed: 'red', running: 'blue', skipped: 'gold' } as Record<string, string>)[status] ?? 'default'
}
function formatTime(value: string) { return formatDateTime(value) }
// The server flag (whole-account read) and the codes of the section linked to.
function canOpenHistory(account: CloudAccountSummary, section: SectionAccess) { return canViewSyncHistory(account) && canOpenSection(section, has) }
function canOpenHealth(account: CloudAccountSummary) { return canOpenHistory(account, syncRunsSection) }
function canOpenRound(account: CloudAccountSummary) { return canOpenHistory(account, syncRoundsSection) }
function healthLink(account: CloudAccountSummary) {
  return { path: '/assets/sync/runs', query: { view: 'health', account_id: String(account.id) } }
}

function roundLink(round: CloudAccountLastRound) {
  return { path: '/assets/sync/rounds', query: { round: String(round.round_id) } }
}
function coveragePercent(coverage: number | null) {
  return coverage == null ? '—' : `${Math.floor(coverage * 100)}%`
}

onMounted(reloadTable)
onBeforeUnmount(() => { alive = false; editGeneration++; listGeneration++; table.loading.value = false })
usePageState({ searchInput, enabledFilter, providerFilter })

</script>

<style scoped lang="scss">
.filter-row { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
.round-coverage { color: var(--ant-color-text-secondary); }
.danger { color: var(--ant-color-error, #ff4d4f); }
</style>
