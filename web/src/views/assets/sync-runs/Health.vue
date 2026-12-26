<template>
  <a-card>
    <div class="filter-row u-mb-16">
      <a-select
        data-testid="health-provider" :value="state.provider" :options="providerOptions" allow-clear
        :placeholder="t('assets.filters.provider')" :aria-label="t('assets.filters.provider')" @change="setProvider"
      />
      <a-select
        v-if="canReadAccounts" data-testid="health-account" :value="state.account_id" :options="accountOptions"
        :loading="loadingAccounts" allow-clear show-search option-filter-prop="label"
        :placeholder="t('assets.account.title')" :aria-label="t('assets.account.title')" @change="setAccount"
      />
      <a-input-number
        v-else data-testid="health-account-id" :value="state.account_id" :min="1" :precision="0"
        :placeholder="t('assets.filters.account_id')" :aria-label="t('assets.filters.account_id')" @change="setAccount"
      />
      <a-select
        data-testid="health-resource-type" :value="state.resource_type" :options="resourceTypeOptions" allow-clear
        :placeholder="t('assets.sync.filter.resource_type')" :aria-label="t('assets.sync.filter.resource_type')" @change="setResourceType"
      />
      <a-select
        data-testid="health-state" :value="state.state" :options="stateOptions" allow-clear
        :placeholder="t('assets.sync_health.filter.state')" :aria-label="t('assets.sync_health.filter.state')" @change="setState"
      />
      <a-button data-testid="health-reset" @click="resetFilters">{{ t('common.reset') }}</a-button>
    </div>

    <a-alert
      v-for="entry in banners" :key="entry.cloud_account_id" data-testid="planning-banner"
      type="warning" show-icon class="u-mb-16" :message="bannerText(entry)"
    />
    <!-- A failed load is no evidence of an empty history: show the error
         with a retry instead of the table and its empty text. -->
    <a-alert v-if="failed" data-testid="health-error" type="error" :message="t('network.error')" show-icon class="u-mb-16">
      <template #action>
        <a-button size="small" data-testid="health-retry" @click="load">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>

    <a-table
      v-else
      :columns="columns" :data-source="rows" :loading="loading" :pagination="false" row-key="key"
      :locale="{ emptyText }" :scroll="{ x: 'max-content' }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'account'">{{ record.cloud_account_name || record.cloud_account_id }}</template>
        <template v-else-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
        <template v-else-if="column.key === 'resource_type'">{{ t(`assets.sync.resource_types.${record.resource_type}`) }}</template>
        <template v-else-if="column.key === 'location'">{{ locationLabel(record, t) }}</template>
        <template v-else-if="column.key === 'state'">
          <a-tag :color="stateColor[record.state as HealthState]">{{ t(`assets.sync_health.state.${record.state}`) }}</a-tag>
        </template>
        <template v-else-if="column.key === 'last_attempt'">
          {{ formatTime(record.last_attempt.started_at) }}
          <a-tooltip v-if="record.last_attempt.error_code != null" :title="errorText(record.last_attempt.error_code)">
            <span class="error-code">{{ record.last_attempt.error_code }}</span>
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'last_success'">
          {{ record.last_success ? formatTime(record.last_success.finished_at) : t('assets.sync_health.never') }}
        </template>
        <template v-else-if="column.key === 'items_seen'">{{ record.last_success ? record.last_success.items_seen : '—' }}</template>
        <template v-else>{{ record[column.dataIndex] ?? '—' }}</template>
      </template>
    </a-table>

    <a-pagination
      v-if="!failed" class="u-mt-16" :current="state.page" :page-size="state.size" :total="total" show-size-changer
      @change="onPageChange"
    />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter, type LocationQuery } from 'vue-router'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsSyncApi, SyncHealthParams } from '@/api/assets/sync'
import { useAccountChoices } from '@/hooks/use-asset-filters'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import type { HealthItem, HealthResourceType, HealthState, PlanningItem, Provider } from '@/types/assets'
import { providerLabel, providerOptions } from '@/utils/cloud-provider'
import { formatDateTime } from '@/utils/date-time'
import { locationLabel } from '../components/use-asset-list'
import { storedErrorKey } from '../sync-rounds/rounds'

// URL-owned health state; only well-formed values are read.
interface HealthUrlState {
  account_id?: number
  provider?: Provider
  resource_type?: HealthResourceType
  state?: HealthState
  page: number
  size: number
}

const DEFAULT_SIZE = 20
const providers = providerOptions.map(option => option.value as string)
// Planning is reported in its own array, never as a unit resource type.
const resourceTypes: HealthResourceType[] = ['instance', 'network', 'subnet', 'database', 'security_group', 'firewall']
const states: HealthState[] = ['ok', 'empty', 'failed', 'running', 'interrupted']
const stateColor: Record<HealthState, string> = { ok: 'green', empty: 'default', failed: 'red', running: 'blue', interrupted: 'orange' }

const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { has } = usePermission()
const api = inject<AssetsSyncApi>('assetsSyncApi')!
const accountApi = inject<AssetsAccountApi | undefined>('assetsAccountApi', undefined)
const canReadAccounts = computed(() => has('assets:account:read'))

function text(value: LocationQuery[string] | undefined): string | undefined {
  const raw = Array.isArray(value) ? value[0] : value
  return raw?.trim() || undefined
}
function positive(value: string | undefined): number | undefined {
  return value && /^[1-9]\d{0,15}$/.test(value) && Number.isSafeInteger(Number(value)) ? Number(value) : undefined
}
function readQuery(query: LocationQuery): HealthUrlState {
  const out: HealthUrlState = { page: positive(text(query.page)) ?? 1, size: DEFAULT_SIZE }
  const size = positive(text(query.size))
  if (size && size <= 200) out.size = size
  const account = positive(text(query.account_id))
  if (account) out.account_id = account
  const provider = text(query.provider)
  if (provider && providers.includes(provider)) out.provider = provider as Provider
  const resourceType = text(query.resource_type)
  if (resourceType && resourceTypes.includes(resourceType as HealthResourceType)) out.resource_type = resourceType as HealthResourceType
  const value = text(query.state)
  if (value && states.includes(value as HealthState)) out.state = value as HealthState
  return out
}

const state = computed(() => readQuery(route.query))

// Every change goes through the URL; the route watcher loads.
function navigate(next: HealthUrlState) {
  const query: Record<string, string> = { view: 'health' }
  for (const key of ['provider', 'account_id', 'resource_type', 'state'] as const) {
    if (next[key] !== undefined) query[key] = String(next[key])
  }
  if (next.page !== 1) query.page = String(next.page)
  if (next.size !== DEFAULT_SIZE) query.size = String(next.size)
  void router.push({ path: route.path, query })
}
function patch(values: Partial<HealthUrlState>) { navigate({ ...state.value, ...values, page: 1 }) }
function setProvider(value: Provider | undefined) {
  // Account options are per provider; a provider change clears the account.
  patch({ provider: value || undefined, account_id: value === state.value.provider ? state.value.account_id : undefined })
}
function setAccount(value: number | string | null | undefined) {
  const id = value == null || value === '' ? undefined : Number(value)
  patch({ account_id: id !== undefined && Number.isSafeInteger(id) && id > 0 ? id : undefined })
}
function setResourceType(value: HealthResourceType | undefined) { patch({ resource_type: value || undefined }) }
function setState(value: HealthState | undefined) { patch({ state: value || undefined }) }
function resetFilters() { navigate({ page: 1, size: state.value.size }) }
function onPageChange(page: number, size: number) {
  navigate({ ...state.value, page: size !== state.value.size ? 1 : page, size })
}

const items = ref<HealthItem[]>([])
const planning = ref<PlanningItem[]>([])
const total = ref(0)
const loading = ref(false)
const failed = ref(false)
// Empty-state text is chosen only after a successful load.
const loaded = ref(false)
let generation = 0
let alive = true

const rows = computed(() => items.value.map(item => ({ ...item, key: `${item.cloud_account_id}|${item.resource_type}|${item.location_type}|${item.location}` })))
// Only failed or interrupted planning attempts need attention.
const banners = computed(() => planning.value.filter(entry => entry.state === 'failed' || entry.state === 'interrupted'))
// "No visible sync records" only when neither units nor planning are visible.
const emptyText = computed(() => {
  if (!loaded.value) return ''
  return items.value.length === 0 && planning.value.length === 0
    ? t('assets.sync_health.empty_records')
    : t('assets.sync_health.empty_units')
})

function params(): SyncHealthParams {
  const s = state.value
  const out: SyncHealthParams = {}
  for (const key of ['provider', 'account_id', 'resource_type', 'state'] as const) {
    if (s[key] !== undefined) Object.assign(out, { [key]: s[key] })
  }
  out.page = s.page
  out.size = s.size
  return out
}

// Each load takes a new generation; responses of earlier filters, pages or
// identities are dropped.
async function load() {
  const token = ++generation
  const current = () => alive && token === generation
  items.value = []
  planning.value = []
  total.value = 0
  failed.value = false
  loaded.value = false
  loading.value = true
  try {
    const result = await api.getSyncHealth(params())
    if (!current()) return
    items.value = result.items
    planning.value = result.planning
    total.value = result.total
    loaded.value = true
  } catch {
    if (current()) failed.value = true
  } finally {
    if (current()) loading.value = false
  }
}

// Accounts for the selector, for account readers only.
const { accountOptions, loadingAccounts } = useAccountChoices({
  accountApi, canReadAccounts, provider: () => state.value.provider,
  identity: () => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`,
})

watch([() => JSON.stringify(state.value), () => auth.user?.id, () => auth.permissions.join('|')], () => { void load() }, { immediate: true })
onBeforeUnmount(() => { alive = false; generation += 1 })

const resourceTypeOptions = computed(() => resourceTypes.map(value => ({ value, label: t(`assets.sync.resource_types.${value}`) })))
const stateOptions = computed(() => states.map(value => ({ value, label: t(`assets.sync_health.state.${value}`) })))
const columns = computed(() => [
  { key: 'account', title: t('assets.account.title') },
  { key: 'provider', title: t('assets.filters.provider') },
  { key: 'resource_type', title: t('assets.sync.resource_type') },
  { key: 'location', title: t('assets.detail.fields.location') },
  { key: 'state', title: t('assets.sync_health.state_label') },
  { key: 'last_attempt', title: t('assets.sync_health.last_attempt') },
  { key: 'last_success', title: t('assets.sync_health.last_success') },
  { key: 'items_seen', title: t('assets.sync.items_seen') },
])

function formatTime(value: string | null | undefined) { return formatDateTime(value ?? '', '—') }
// A known collection code reads through the shared error locale; any other
// code is still labelled as a code.
function errorText(code: number) {
  const key = storedErrorKey(code)
  return te(key) ? t(key) : t('assets.sync_health.error_code', { code })
}
function bannerText(entry: PlanningItem) {
  // A failed attempt is dated by its finish (falling back to its start); an
  // interrupted one never finished, so it is dated by its start.
  const at = formatTime(entry.state === 'failed' ? entry.finished_at ?? entry.started_at : entry.started_at)
  const message = t('assets.sync_health.planning_failed', { time: at })
  const account = entry.cloud_account_name || String(entry.cloud_account_id)
  return entry.error_code != null
    ? t('assets.sync_health.planning_banner_code', { account, message, code: errorText(entry.error_code) })
    : t('assets.sync_health.planning_banner', { account, message })
}
</script>

<style scoped lang="scss">
.filter-row { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
.filter-row > :deep(.ant-select), .filter-row > :deep(.ant-input-number) { width: 180px; }
.error-code { margin-left: 8px; color: var(--ant-color-error, #ff4d4f); cursor: help; text-decoration: underline dotted; }
</style>
