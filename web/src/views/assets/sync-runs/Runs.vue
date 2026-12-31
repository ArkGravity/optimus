<template>
  <a-card ref="card">
    <div class="filter-row u-mb-16">
      <!-- A round opened from the rounds page narrows the runs to its head
           and children until the chip is cleared. -->
      <a-tag v-if="roundId !== undefined" data-testid="round-chip" color="blue" class="round-chip">
        {{ t('assets.sync_rounds.round_chip', { id: roundId }) }}
        <button type="button" data-testid="round-chip-clear" class="round-chip-clear" :aria-label="t('assets.sync_rounds.round_chip_clear')" :title="t('assets.sync_rounds.round_chip_clear')" @click="clearRound">
          <CloseOutlined />
        </button>
      </a-tag>
      <a-select data-testid="provider" :value="controller.filters.value.provider" :options="providerOptions" allow-clear :placeholder="t('assets.filters.provider')" :aria-label="t('assets.filters.provider')" @change="onProviderChange" />
      <a-select v-if="controller.canReadAccounts.value" data-testid="account" :value="controller.filters.value.account_id" :options="controller.accountOptions.value" :loading="controller.loadingAccounts.value" allow-clear show-search option-filter-prop="label" :placeholder="t('assets.account.title')" :aria-label="t('assets.account.title')" @change="onAccountChange" />
      <a-input-number v-else data-testid="account-id" :value="controller.filters.value.account_id" :min="1" :precision="0" :placeholder="t('assets.filters.account_id')" :aria-label="t('assets.filters.account_id')" @change="onAccountChange" />
      <a-select data-testid="location-type" :value="filters.location_type" :options="locationOptions" allow-clear :placeholder="t('assets.detail.fields.location_type')" :aria-label="t('assets.detail.fields.location_type')" @change="onLocationTypeChange" />
      <a-input data-testid="location" :value="filters.location" :disabled="filters.location_type === 'global'" allow-clear :placeholder="t('assets.detail.fields.location')" :aria-label="t('assets.detail.fields.location')" @change="onLocationChange" />
      <a-select data-testid="resource-type" :value="filters.resource_type" :options="resourceTypeOptions" allow-clear :placeholder="t('assets.sync.filter.resource_type')" :aria-label="t('assets.sync.filter.resource_type')" @change="onResourceTypeChange" />
      <a-select data-testid="status" :value="filters.status" :options="statusOptions" allow-clear :placeholder="t('assets.sync.filter.status')" :aria-label="t('assets.sync.filter.status')" @change="onStatusChange" />
      <a-date-picker :value="startedAfterInput" show-time allow-clear :placeholder="t('assets.sync.filter.started_after')" @change="onStartedAfterChange" />
      <a-button data-testid="reset-filters" @click="resetFilters">{{ t('common.reset') }}</a-button>
    </div>
    <a-alert v-if="errorMessage" type="error" :message="errorMessage" show-icon class="u-mb-16" />
    <a-alert v-else-if="focusUnavailable" data-testid="focus-unavailable" type="info" :message="t('assets.changes.run_pruned')" show-icon class="u-mb-16" />

    <a-table
      :columns="columns"
      :data-source="items"
      :loading="controller.loading.value"
      :pagination="false"
      row-key="id"
      :custom-row="focusedRow"
      :scroll="{ x: 'max-content' }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
        <template v-else-if="column.key === 'account'">{{ record.cloud_account_name || record.cloud_account_id }}</template>
        <template v-else-if="column.key === 'location'">{{ locationLabel(record, t) }}</template>
        <template v-else-if="column.key === 'started_at'">
          {{ formatTime(record.started_at) }}
          <a-tag v-if="record.id === highlightedRun" color="blue" class="focused-tag">{{ t('assets.sync_runs.focused') }}</a-tag>
        </template>
        <template v-else-if="column.key === 'finished_at'">{{ record.finished_at ? formatTime(record.finished_at) : '—' }}</template>
        <template v-else-if="column.key === 'duration'">{{ formatDuration(record) }}</template>
        <template v-else-if="column.key === 'resource_type'">{{ t(`assets.sync.resource_types.${record.resource_type}`) }}</template>
        <template v-else-if="column.key === 'status'">
          <!-- The derived state: a run past its expiry or reaped reads Interrupted. -->
          <a-tag :color="stateTagColor(record.state)">{{ t(`assets.sync.run_state.${record.state}`) }}</a-tag>
        </template>
        <template v-else-if="column.key === 'trigger'">{{ t(`assets.sync.triggers.${record.trigger}`) }}</template>
        <template v-else-if="column.key === 'error'">
          <a-tooltip v-if="record.error" :title="errorText(record)">
            <button type="button" class="error-code" :aria-label="t('assets.sync.error')">
              {{ record.error_code ?? '—' }}
            </button>
          </a-tooltip>
          <template v-else>—</template>
        </template>
        <template v-else>{{ record[column.dataIndex] ?? '—' }}</template>
      </template>
    </a-table>

    <a-pagination
      class="u-mt-16"
      :current="controller.page.value"
      :page-size="controller.pageSize.value"
      :total="total"
      show-size-changer
      @change="changePage"
    />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, nextTick, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import dayjs from 'dayjs'
import { CloseOutlined } from '@ant-design/icons-vue'
import type { AssetsSyncApi, SyncRunListParams, SyncRunsPage } from '@/api/assets/sync'
import type { AssetsAccountApi } from '@/api/assets/account'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import { useAssetFilters } from '@/hooks/use-asset-filters'
import { usePageState, useScrollClaim } from '@/hooks/usePageState'
import type { LocationType, Provider, SyncRunResourceType, SyncRunState, SyncRunStatus, SyncRunSummary } from '@/types/assets'
import { useListData, locationLabel } from '../components/use-asset-list'
import { providerLabel, providerOptions } from '@/utils/cloud-provider'
import { formatDateTime } from '@/utils/date-time'
import { storedErrorKey } from '../sync-rounds/rounds'

const { t, te } = useI18n()

// Stored run messages are fixed English text; prefer the localized code text.
function errorText(record: SyncRunSummary): string {
  const key = record.error_code ? storedErrorKey(record.error_code) : ''
  return key && te(key) ? t(key) : record.error ?? ''
}
const { has } = usePermission()
const api = inject<AssetsSyncApi>('assetsSyncApi')!
const auth = useAuthStore()
const controller = useAssetFilters({ family: 'instance', canReadAccounts: () => has('assets:account:read'), accountApi: inject<AssetsAccountApi>('assetsAccountApi'), identity: () => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}` })
type SyncFilters = Omit<SyncRunListParams, 'provider' | 'account_id' | 'page' | 'size'>
const filters = ref<SyncFilters>({})
usePageState({ filters }, 'sync-filters')
// round_id lives in the URL (rounds drawer "View runs", Back, reload); the
// other filters stay in memory. A round from the URL starts from default
// filters and the first page so restored filters cannot hide its runs.
const route = useRoute()
const router = useRouter()
// Unlike positiveId, an explicit numeric 0 is kept and sent to the API, which
// answers with no rows instead of silently dropping the filter.
function parseRoundId(value: unknown): number | undefined {
  const raw = (Array.isArray(value) ? value[0] : value)
  const text = typeof raw === 'string' ? raw.trim() : ''
  return /^(0|[1-9]\d{0,15})$/.test(text) && Number.isSafeInteger(Number(text)) ? Number(text) : undefined
}
const roundId = computed(() => parseRoundId(route.query.round_id))
// focus_run (a Run link from Changes or History) lives only in the URL, never
// in sync-filters state. The view keeps its own copy so that dropping the
// focus takes effect on the very next request, before the URL replacement
// lands.
function parseFocusRun(value: unknown): number | undefined {
  const id = parseRoundId(value)
  return id !== undefined && id > 0 ? id : undefined
}
const routeFocusRun = computed(() => parseFocusRun(route.query.focus_run))
const focusRun = ref(routeFocusRun.value)
const highlightedRun = ref<number>()
const focusUnavailable = ref(false)
const card = ref<{ $el?: Element } | null>(null)
// The linked run's scroll takes precedence over the page's scroll restore.
const claimScroll = useScrollClaim()
function resetForRound() { controller.resetFilters(); filters.value = {} }
if (roundId.value !== undefined || focusRun.value !== undefined) resetForRound()
const startedAfterInput = computed(() => filters.value.started_after ? dayjs(filters.value.started_after) : null)
watch(filters, () => { controller.page.value = 1; controller.invalidateRequests() }, { deep: true, flush: 'sync' })
// The focus the current request was built with.
let requestedFocus: number | undefined
const { items, total, errorMessage, reload, onPageChange } = useListData<SyncRunSummary, SyncRunsPage>(controller, () => {
  requestedFocus = focusRun.value
  highlightedRun.value = undefined
  focusUnavailable.value = false
  const params: SyncRunListParams = { ...filters.value, size: controller.pageSize.value }
  // The server ignores page while focusing and answers with the run's page.
  if (requestedFocus === undefined) params.page = controller.page.value
  const { provider, account_id } = controller.filters.value
  if (provider) params.provider = provider
  if (account_id !== undefined) params.account_id = account_id
  if (roundId.value !== undefined) params.round_id = roundId.value
  if (requestedFocus !== undefined) params.focus_run = requestedFocus
  return api.listRuns(params)
}, undefined, undefined, result => {
  // Called only for the current request; a focus cleared since then is ignored.
  if (requestedFocus === undefined || requestedFocus !== focusRun.value) return
  if (Number.isSafeInteger(result.page) && result.page > 0) controller.page.value = result.page
  if (result.focused) {
    highlightedRun.value = requestedFocus
    void nextTick(() => {
      const target = card.value?.$el?.querySelector?.('[data-testid="focused-run"]')
      if (!target) return
      claimScroll()
      target.scrollIntoView({ block: 'center' })
    })
  } else if (result.focused === false) {
    focusUnavailable.value = true
  }
})
function focusedRow(record: SyncRunSummary) {
  return record.id === highlightedRun.value ? { 'data-testid': 'focused-run', class: 'focused-run', 'aria-current': 'true' } : {}
}
watch([roundId, routeFocusRun], ([id, focus], [previousId]) => {
  const roundChanged = id !== previousId
  // The view's own focus replacement: nothing else changed.
  if (!roundChanged && focus === focusRun.value) return
  focusRun.value = focus
  // Another round is another list: it starts from its first page.
  if (roundChanged) controller.page.value = 1
  if ((roundChanged && id !== undefined) || focus !== undefined) resetForRound()
  void reload()
})
// dropFocus removes focus_run from the URL by replacement and supersedes any
// focused request still in flight. Every round, filter, page or size change
// calls it first.
function dropFocus() {
  highlightedRun.value = undefined
  focusUnavailable.value = false
  if (focusRun.value === undefined && route.query.focus_run === undefined) return
  focusRun.value = undefined
  controller.invalidateRequests()
  const query = { ...route.query }
  delete query.focus_run
  void router.replace({ path: route.path, query })
}
function changePage(page: number, size: number) {
  dropFocus()
  onPageChange(page, size)
}
function clearRound() {
  const query = { ...route.query }
  delete query.round_id
  delete query.focus_run
  void router.push({ path: route.path, query })
}
const locationOptions = computed(() => (['global', 'region', 'zone'] as const).map(value => ({ value, label: t(`assets.filters.location.${value}`) })))
const resourceTypeOptions = computed(() => (['planning', 'instance', 'network', 'subnet', 'database', 'security_group', 'firewall'] as const).map(value => ({ value, label: t(`assets.sync.resource_types.${value}`) })))
const statusOptions = computed(() => (['running', 'success', 'failed', 'skipped'] as const).map(value => ({ value, label: t(`assets.sync.run_status.${value}`) })))
const stateColor: Record<SyncRunState, string> = { running: 'blue', interrupted: 'orange', success: 'green', failed: 'red', skipped: 'gold' }
const columns = computed(() => [
  { key: 'started_at', title: t('assets.sync.started_at') },
  { key: 'finished_at', title: t('assets.sync.finished_at') },
  { key: 'duration', title: t('assets.sync.duration') },
  { key: 'provider', title: t('assets.filters.provider'), dataIndex: 'provider' },
  { key: 'account', title: t('assets.account.title') },
  { key: 'location', title: t('assets.detail.fields.location') },
  { key: 'resource_type', title: t('assets.sync.resource_type') },
  { key: 'status', title: t('assets.sync.status') },
  { key: 'items_seen', title: t('assets.sync.items_seen'), dataIndex: 'items_seen' },
  { key: 'items_softdeleted', title: t('assets.sync.items_softdeleted'), dataIndex: 'items_softdeleted' },
  { key: 'trigger', title: t('assets.sync.trigger') },
  // Fixed so the error code stays reachable while the wide table scrolls.
  { key: 'error', title: t('assets.sync.error'), fixed: 'right' as const },
])
function updateFilters(patch: Partial<SyncFilters>) {
  const next = { ...filters.value, ...patch }
  for (const key of Object.keys(next) as Array<keyof SyncFilters>) if (next[key] === undefined || next[key] === '') delete next[key]
  dropFocus()
  filters.value = next
  void reload()
}
function resetScope() { const next = { ...filters.value }; delete next.location_type; delete next.location; filters.value = next }
function resetFilters() {
  dropFocus()
  controller.resetFilters()
  filters.value = {}
  void reload()
}
function onProviderChange(provider: Provider | undefined) { dropFocus(); controller.setFilters({ provider }); resetScope(); void reload() }
function onAccountChange(value: number | string | null | undefined) {
  const id = value == null || value === '' ? undefined : Number(value)
  dropFocus()
  controller.setFilters({ account_id: id !== undefined && Number.isSafeInteger(id) && id > 0 ? id : undefined })
  resetScope(); void reload()
}
function onResourceTypeChange(value: SyncRunResourceType | undefined) { updateFilters({ resource_type: value }) }
function onStatusChange(value: SyncRunStatus | undefined) { updateFilters({ status: value }) }
function onLocationTypeChange(value: LocationType | undefined) { updateFilters({ location_type: value, location: undefined }) }
function onLocationChange(event: Event) { updateFilters({ location: (event.target as HTMLInputElement).value.trim() || undefined }) }
function onStartedAfterChange(value: { toDate?: () => Date } | null) {
  const date = value?.toDate?.()
  updateFilters({ started_after: date && Number.isFinite(date.getTime()) ? date.toISOString() : undefined })
}

function formatTime(value: string) {
  return formatDateTime(value, '—')
}
function stateTagColor(value: SyncRunState) { return stateColor[value] }
function formatDuration(run: SyncRunSummary) {
  if (!run.finished_at) return '—'
  const milliseconds = new Date(run.finished_at).getTime() - new Date(run.started_at).getTime()
  return Number.isFinite(milliseconds) && milliseconds >= 0 ? `${(milliseconds / 1000).toFixed(1)}s` : '—'
}

</script>

<style scoped lang="scss">
.filter-row { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
.filter-row > :deep(.ant-select), .filter-row > :deep(.ant-input-affix-wrapper), .filter-row > :deep(.ant-input-number) { width: 180px; }
.focused-tag { margin-inline-start: 8px; }
:deep(.focused-run) > td { background: var(--ant-color-primary-bg); }
.round-chip { display: inline-flex; align-items: center; gap: 4px; margin-inline-end: 0; }
.round-chip-clear {
  display: inline-flex;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  cursor: pointer;
}
.error-code {
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: help;
  text-decoration: underline dotted;
}
</style>
