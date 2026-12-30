<template>
  <div class="changes-page">
    <a-card>
      <div class="changes-bar">
        <!-- The picker always shows the frozen bounds themselves; presets are
             actions, never a label inferred from the span, so a historical
             or bookmarked window is never presented as a recent one. -->
        <span class="changes-window" role="group" :aria-label="t('assets.changes.filters.window')">
          <a-button
            v-for="preset in windowPresets" :key="preset" :data-testid="`changes-window-${preset}`" @click="setWindow(preset)"
          >{{ t(`assets.changes.window.${preset}`) }}</a-button>
        </span>
        <span class="changes-control changes-control--range">
          <a-range-picker
            :value="rangeValue" show-time :aria-label="t('assets.changes.window.custom')" @change="setRange"
          />
        </span>
        <span class="changes-control">
          <a-select
            data-testid="changes-provider" :value="state.provider" :options="providerOptions" allow-clear
            :placeholder="t('assets.filters.provider')" :aria-label="t('assets.filters.provider')" @change="setProvider"
          />
        </span>
        <span class="changes-control">
          <a-select
            v-if="canReadAccounts" data-testid="changes-account" :value="state.account_id"
            :options="accountSelectOptions" :loading="loadingAccounts" allow-clear show-search option-filter-prop="label"
            :placeholder="t('assets.account.title')" :aria-label="t('assets.account.title')" @change="setAccount"
          />
          <a-input
            v-else data-testid="changes-account-id" :value="accountDraft" inputmode="numeric"
            :placeholder="t('assets.filters.account_id')" :aria-label="t('assets.filters.account_id')"
            @change="onAccountInput" @press-enter="applyAccount" @blur="applyAccount"
          />
        </span>
        <span class="changes-control">
          <a-select
            data-testid="changes-family" :value="state.family" :options="familyOptions" allow-clear
            :placeholder="t('assets.changes.filters.family')" :aria-label="t('assets.changes.filters.family')" @change="setFamily"
          />
        </span>
        <span class="changes-control changes-control--wide">
          <a-select
            data-testid="changes-kind" mode="multiple" :value="selectedKinds" :options="kindOptions" allow-clear max-tag-count="responsive"
            :placeholder="t('assets.changes.filters.kind')" :aria-label="t('assets.changes.filters.kind')" @change="setKinds"
          />
        </span>
        <span class="changes-control">
          <a-select
            data-testid="changes-source" :value="state.source" :options="sourceOptions" allow-clear
            :placeholder="t('assets.changes.filters.source')" :aria-label="t('assets.changes.filters.source')" @change="setSource"
          />
        </span>
        <span class="changes-control">
          <a-input
            data-testid="changes-region" :value="regionDraft" allow-clear
            :placeholder="t('assets.filters.region')" :aria-label="t('assets.filters.region')"
            @change="onRegionInput" @press-enter="applyRegion" @blur="applyRegion"
          />
        </span>
        <span class="changes-control">
          <a-select
            data-testid="changes-field" :value="state.field" :options="fieldOptions" allow-clear :disabled="!fieldOptions.length"
            :placeholder="t('assets.changes.filters.field')" :aria-label="t('assets.changes.filters.field')" @change="setField"
          />
        </span>
      </div>
      <p v-if="accountError" class="changes-range-error" data-testid="changes-account-error">{{ t('assets.changes.account_invalid') }}</p>
      <p v-if="rangeError" class="changes-range-error" data-testid="changes-range-error">{{ t(`assets.changes.window.${rangeError}`) }}</p>
    </a-card>

    <!-- The facts panel carries the recording state, including "Recording is
         disabled"; it is shown there only. -->
    <HistoryFacts v-if="facts" :history="facts" mode="list" />

    <a-alert v-if="error" data-testid="changes-error" type="error" show-icon :message="error" />
    <a-card v-else>
      <!-- An empty first page speaks for the window; an empty seek only for
           its page, since earlier pages may still hold rows. -->
      <a-empty v-if="loaded && !loading && items.length === 0" :description="t(seek ? 'assets.changes.empty.page' : 'assets.changes.empty.list')" />
      <a-table
        v-else
        :columns="columns" :data-source="items" :loading="loading" :pagination="false"
        row-key="id" size="small" :scroll="{ x: 'max-content' }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'observed_at'">{{ formatDateTime(record.observed_at, '—') }}</template>
          <template v-else-if="column.key === 'kind'">{{ t(`assets.changes.kind.${record.kind}`) }}</template>
          <template v-else-if="column.key === 'asset'">
            <RouterLink :to="assetLink(record)">{{ record.native_id || record.asset_key }}</RouterLink>
            <span v-if="record.name" class="changes-asset-name">{{ record.name }}</span>
            <a-tag v-if="record.asset_deleted" class="changes-deleted">{{ t('assets.changes.deleted') }}</a-tag>
          </template>
          <template v-else-if="column.key === 'family'">{{ t(`assets.changes.family.${record.family}`) }}</template>
          <template v-else-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
          <template v-else-if="column.key === 'account'">{{ record.cloud_account_name || record.cloud_account_id }}</template>
          <template v-else-if="column.key === 'region'">{{ record.region || t('assets.filters.location.global') }}</template>
          <template v-else-if="column.key === 'change'"><ChangeDiff :item="record" /></template>
          <template v-else-if="column.key === 'evidence_source'">{{ t(`assets.changes.evidence.${record.evidence}`) }} / {{ t(`assets.changes.source.${record.source}`) }}</template>
          <template v-else-if="column.key === 'run'">
            <RouterLink v-if="record.sync" :to="runLink(record.sync)">#{{ record.sync.run_id }}</RouterLink>
            <span v-else>—</span>
          </template>
        </template>
      </a-table>
      <div class="changes-paging">
        <a-button v-if="seek" data-testid="changes-first" :disabled="loading" @click="goFirst">{{ t('assets.changes.paging.first') }}</a-button>
        <a-button data-testid="changes-newer" :disabled="!newerCursor || loading" @click="goPage('newer')">{{ t('assets.changes.paging.newer') }}</a-button>
        <a-button data-testid="changes-older" :disabled="!olderCursor || loading" @click="goPage('older')">{{ t('assets.changes.paging.older') }}</a-button>
        <span class="changes-control changes-control--size">
          <a-select
            data-testid="changes-size" :value="state.size ?? DEFAULT_SIZE" :options="sizeOptions"
            :aria-label="t('assets.changes.page_size')" @change="setSize"
          />
        </span>
      </div>
    </a-card>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter, type LocationQuery } from 'vue-router'
import dayjs, { type Dayjs } from 'dayjs'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsHistoryApi, ChangeListParams, PageDirection } from '@/api/assets/history'
import { useAccountChoices } from '@/hooks/use-asset-filters'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import type { ChangeFamily, ChangeItem, ChangeSource, ChangeSyncRef, HistoryFacts as Facts, Provider } from '@/types/assets'
import { providerLabel, providerOptions } from '@/utils/cloud-provider'
import { formatDateTime } from '@/utils/date-time'
import { isBizError } from '@/utils/http-error'
import { assetsScopeKey } from '../scope'
import { searchFromState } from '../components/detail-back'
import ChangeDiff from '../components/ChangeDiff.vue'
import HistoryFacts from '../components/HistoryFacts.vue'
import {
  canonicalWindowQuery, changeFamilies, fieldsFor, isAccountID, MAX_WINDOW_MS, presetWindow, readChangesQuery,
  uiKinds, uiSources, windowPresets, writeFilters, type WindowPreset,
} from './url-state'

const CHANGES_PATH = '/assets/inventory/changes'
const DEFAULT_SIZE = 50
const CODE_VALIDATION = 40002
// The scope summary names policy families; network covers VPCs and subnets.
const scopeFamily: Record<ChangeFamily, string> = { instance: 'instance', vpc: 'network', subnet: 'network', firewall: 'firewall', database: 'database' }
const detailRoute: Record<ChangeFamily, string> = {
  instance: 'assets.instances.detail', vpc: 'assets.vpcs.detail', subnet: 'assets.subnets.detail',
  firewall: 'assets.firewalls.detail', database: 'assets.databases.detail',
}

const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { has } = usePermission()
const api = inject<AssetsHistoryApi>('assetsHistoryApi')!
const accountApi = inject<AssetsAccountApi | undefined>('assetsAccountApi', undefined)
const scope = inject(assetsScopeKey, ref(null))
const canReadAccounts = computed(() => has('assets:account:read'))

// The URL is the only state: every filter, the window, cursor and direction.
const state = computed(() => readChangesQuery(route.query))
const identity = () => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`
function keyOf(params: ChangeListParams) { return JSON.stringify([params, identity()]) }
const requestKey = computed(() => keyOf(state.value))

// Navigation: paging pushes, so Back returns to the previous page; filter,
// window and size changes replace the current entry, as does the window
// normalization.
function setFilters(patch: Partial<ChangeListParams>) { void router.replace({ path: route.path, query: writeFilters(route.query, patch) }) }

// Window. A preset counts back from the server's clock, estimated from the
// last as_of, so the bounds stay within its accepted range; choosing one
// again re-resolves it and drops the cursor. The picker shows the frozen
// bounds and edits them as a custom range.
let serverOffset = 0
const rangeError = ref<'too_long' | 'not_positive'>()
const rangeValue = computed<[Dayjs, Dayjs] | undefined>(() => (state.value.since && state.value.until ? [dayjs(state.value.since), dayjs(state.value.until)] : undefined))
function setWindow(value: WindowPreset) {
  rangeError.value = undefined
  setFilters(presetWindow(value, new Date(Date.now() + serverOffset).toISOString()))
}
function setRange(value: [Dayjs, Dayjs] | null | undefined) {
  if (!value?.[0] || !value[1]) return
  const since = value[0].toISOString()
  const until = value[1].toISOString()
  const span = Date.parse(until) - Date.parse(since)
  // The server accepts 0 < until − since ≤ 31 days; refuse anything else
  // before asking.
  if (span > MAX_WINDOW_MS) { rangeError.value = 'too_long'; return }
  if (span <= 0) { rangeError.value = 'not_positive'; return }
  rangeError.value = undefined
  setFilters({ since, until })
}

// Filters.
const familyOptions = computed(() => {
  const families = scope.value?.families ?? []
  return changeFamilies.filter(family => families.includes(scopeFamily[family])).map(value => ({ value, label: t(`assets.changes.family.${value}`) }))
})
const kindOptions = computed(() => uiKinds.map(value => ({ value, label: t(`assets.changes.kind.${value}`) })))
const sourceOptions = computed(() => uiSources.map(value => ({ value, label: t(`assets.changes.source.${value}`) })))
const fieldOptions = computed(() => fieldsFor(state.value.family).map(value => ({ value, label: t(`assets.changes.field.${value}`) })))
const selectedKinds = computed(() => (state.value.kind ? state.value.kind.split(',') : []))
const sizeOptions = [20, 50, 100].map(value => ({ value, label: String(value) }))

function setProvider(value: Provider | undefined) {
  // Accounts belong to a provider: a provider change drops the account.
  setFilters(value === state.value.provider ? { provider: value } : { provider: value || undefined, account_id: undefined })
}
// Account IDs stay decimal strings from the controls to the URL and the
// request. The selector's options are strings too, so a bookmarked ID that
// matches no option is shown verbatim, never rounded; a numeric value is
// accepted only while it is a safe integer, so a rounded one is refused.
const accountError = ref(false)
function setAccount(value: number | string | null | undefined) {
  if (typeof value === 'number' && !Number.isSafeInteger(value)) { accountError.value = true; return }
  const id = value == null ? '' : String(value).trim()
  if (id !== '' && !isAccountID(id)) { accountError.value = true; return }
  accountError.value = false
  setFilters({ account_id: id || undefined })
}
// The typed ID is a raw text draft, validated as typed and committed on
// Enter or blur, so no numeric control coerces it into another account.
const accountDraft = ref<string>()
watch(() => state.value.account_id, value => { accountDraft.value = value }, { immediate: true })
function onAccountInput(event: Event) { accountDraft.value = (event.target as HTMLInputElement).value }
function applyAccount() {
  const value = accountDraft.value?.trim() ?? ''
  if (value === (state.value.account_id ?? '')) { accountError.value = false; return }
  setAccount(value)
}
function setFamily(value: ChangeFamily | undefined) { setFilters({ family: value || undefined }) }
function setKinds(value: string[] | undefined) {
  const chosen = uiKinds.filter(kind => (value ?? []).includes(kind))
  setFilters({ kind: chosen.length ? chosen.join(',') : undefined })
}
function setSource(value: ChangeSource | undefined) { setFilters({ source: value || undefined }) }
function setField(value: string | undefined) { setFilters({ field: value || undefined }) }
function setSize(value: number) { setFilters({ size: value === DEFAULT_SIZE ? undefined : value }) }

const regionDraft = ref<string>()
watch(() => state.value.region, value => { regionDraft.value = value }, { immediate: true })
function onRegionInput(event: Event) { regionDraft.value = (event.target as HTMLInputElement).value }
function applyRegion() {
  const value = regionDraft.value?.trim() || undefined
  if (value !== state.value.region) setFilters({ region: value })
}

// Accounts for the selector, for account readers only; a resource-only
// reader types the numeric ID and no account request is sent.
const { accountOptions, loadingAccounts } = useAccountChoices({
  accountApi, canReadAccounts, provider: () => state.value.provider, identity,
})
// API IDs beyond the safe integer range are already rounded by JSON parsing
// and cannot name their account; they are not offered.
const accountSelectOptions = computed(() => accountOptions.value
  .filter(option => Number.isSafeInteger(option.value))
  .map(option => ({ label: option.label, value: String(option.value) })))

// The page.
const items = ref<ChangeItem[]>([])
const olderCursor = ref<string | null>(null)
const newerCursor = ref<string | null>(null)
const facts = ref<Facts>()
const loading = ref(false)
const loaded = ref(false)
// Whether the shown page answered a cursor request.
const seek = ref(false)
const error = ref<string>()

function goPage(direction: PageDirection) {
  const cursor = direction === 'older' ? olderCursor.value : newerCursor.value
  if (!cursor) return
  const query: LocationQuery = { ...route.query, cursor, direction }
  void router.push({ path: route.path, query })
}
// The first page of the same filters and frozen window: only the cursor
// fields go. A stale cursor page (both seeks empty) always has this exit.
function goFirst() {
  const query: LocationQuery = { ...route.query }
  delete query.cursor
  delete query.direction
  void router.push({ path: route.path, query })
}

// One generation token for the view: any newer request (filters, window,
// cursor, identity) drops every earlier response.
let generation = 0
let alive = true
// The key a window replacement leads to; its response is already shown.
let settledKey: string | undefined

async function load() {
  const token = ++generation
  const sent = state.value
  const current = () => alive && token === generation
  loading.value = true
  error.value = undefined
  try {
    const result = await api.listChanges(sent)
    if (!current()) return
    serverOffset = Date.parse(result.as_of) - Date.now()
    items.value = result.items
    seek.value = !!sent.cursor
    olderCursor.value = result.older_cursor
    newerCursor.value = result.newer_cursor
    facts.value = result.history
    loaded.value = true
    // Freeze the window: missing or noncanonical bounds become the server's
    // echoed strings, by replace. The response answers that window, so the
    // replaced URL is not requested again.
    const replacement = canonicalWindowQuery(route.query, result.window)
    if (replacement) {
      // Only a replacement that changes the request is answered here; one
      // that parses to the same request (spacing, repeated keys) triggers no
      // watcher run, so a settled key would linger and skip a later load.
      const next = keyOf(readChangesQuery(replacement))
      if (next !== requestKey.value) settledKey = next
      void router.replace({ path: route.path, query: replacement })
    }
  } catch (cause) {
    if (!current()) return
    items.value = []
    olderCursor.value = null
    newerCursor.value = null
    if (isBizError(cause) && cause.code === CODE_VALIDATION) {
      const key = cause.messageKey
      error.value = key && te(key) ? t(key) : t('common.validation')
    } else {
      error.value = t('network.error')
    }
  } finally {
    if (current()) loading.value = false
  }
}

watch(requestKey, (key) => {
  // Only this section's own URL drives requests.
  if (route.path !== CHANGES_PATH) return
  if (key === settledKey) { settledKey = undefined; return }
  settledKey = undefined
  rangeError.value = undefined
  accountError.value = false
  void load()
}, { immediate: true })
onBeforeUnmount(() => { alive = false; generation += 1 })

function assetLink(record: ChangeItem) {
  return { name: detailRoute[record.family], params: { id: record.asset_key }, state: { [searchFromState]: route.fullPath } }
}
function runLink(sync: ChangeSyncRef) {
  return `/assets/sync/runs?round_id=${sync.round_id}&focus_run=${sync.run_id}`
}

const columns = computed(() => [
  { key: 'observed_at', title: t('assets.changes.columns.observed_at') },
  { key: 'kind', title: t('assets.changes.columns.kind') },
  { key: 'asset', title: t('assets.changes.columns.asset') },
  { key: 'family', title: t('assets.changes.columns.family') },
  { key: 'provider', title: t('assets.changes.columns.provider') },
  { key: 'account', title: t('assets.changes.columns.account') },
  { key: 'region', title: t('assets.changes.columns.region') },
  { key: 'change', title: t('assets.changes.columns.change') },
  { key: 'evidence_source', title: t('assets.changes.columns.evidence_source') },
  { key: 'run', title: t('assets.changes.columns.run') },
])
</script>

<style scoped>
.changes-page { display: flex; flex-direction: column; gap: 12px; }
.changes-bar { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
.changes-window { display: inline-flex; gap: 8px; }
.changes-control { flex: 0 0 168px; width: 168px; }
.changes-control--wide { flex-basis: 260px; width: 260px; }
.changes-control--range { flex-basis: 380px; width: 380px; }
.changes-control--size { flex-basis: 96px; width: 96px; }
.changes-control :deep(.ant-select),
.changes-control :deep(.ant-picker),
.changes-control :deep(.ant-input),
.changes-control :deep(.ant-input-affix-wrapper),
.changes-control :deep(.ant-input-number) { width: 100%; }
.changes-range-error { margin: 8px 0 0; color: var(--ant-color-error); }
.changes-asset-name { margin-left: 8px; color: var(--ant-color-text-secondary); }
.changes-deleted { margin-left: 8px; }
.changes-paging { display: flex; gap: 8px; justify-content: flex-end; align-items: center; margin-top: 16px; }
</style>
