<template>
  <a-card>
    <div class="filter-row u-mb-16">
      <a-select
        data-testid="rounds-provider" :value="state.provider" :options="providerOptions" allow-clear
        :placeholder="t('assets.filters.provider')" :aria-label="t('assets.filters.provider')" @change="setProvider"
      />
      <a-select
        v-if="canReadAccounts" data-testid="rounds-account" :value="state.account_id" :options="accountOptions"
        :loading="loadingAccounts" allow-clear show-search option-filter-prop="label"
        :placeholder="t('assets.account.title')" :aria-label="t('assets.account.title')" @change="setAccount"
      />
      <a-input-number
        v-else data-testid="rounds-account-id" :value="state.account_id" :min="1" :precision="0"
        :placeholder="t('assets.filters.account_id')" :aria-label="t('assets.filters.account_id')" @change="setAccountId"
      />
      <a-select
        data-testid="rounds-state" :value="state.state" :options="stateOptions" allow-clear
        :placeholder="t('assets.sync_rounds.filter.state')" :aria-label="t('assets.sync_rounds.filter.state')" @change="setState"
      />
      <a-checkbox data-testid="rounds-latest" :checked="state.latest" @change="setLatest">{{ t('assets.sync_rounds.filter.latest') }}</a-checkbox>
      <a-button data-testid="rounds-reset" @click="resetFilters">{{ t('common.reset') }}</a-button>
    </div>

    <!-- A failed load is no evidence of an empty history. -->
    <a-alert v-if="failed" data-testid="rounds-error" type="error" :message="t('network.error')" show-icon class="u-mb-16">
      <template #action>
        <a-button size="small" data-testid="rounds-retry" @click="load">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>

    <a-table
      v-else
      :columns="columns" :data-source="items" :loading="loading" :pagination="false" row-key="round_id"
      :scroll="{ x: 'max-content' }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'round'">
          <a-button type="link" size="small" class="round-link" :data-testid="`round-link-${record.round_id}`" @click="openRound(record.round_id)">#{{ record.round_id }}</a-button>
        </template>
        <template v-else-if="column.key === 'account'">{{ record.cloud_account_name || record.cloud_account_id }}</template>
        <template v-else-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
        <template v-else-if="column.key === 'state'">
          <a-tag :color="roundStateColor[record.state as RoundState]">{{ t(`assets.sync_rounds.state.${record.state}`) }}</a-tag>
        </template>
        <template v-else-if="column.key === 'coverage'">{{ coverageText(record as SyncRound) }}</template>
        <template v-else-if="column.key === 'started_at'">{{ formatTime(record.started_at) }}</template>
        <template v-else-if="column.key === 'finished_at'">{{ formatTime(record.finished_at) }}</template>
        <template v-else-if="column.key === 'trigger'">{{ t(`assets.sync.triggers.${record.trigger}`) }}</template>
        <template v-else-if="column.key === 'actions'">
          <a-button type="link" size="small" :data-testid="`round-open-${record.round_id}`" @click="openRound(record.round_id)">
            {{ t('assets.sync_rounds.details') }}
          </a-button>
        </template>
        <template v-else>{{ record[column.dataIndex] ?? '—' }}</template>
      </template>
    </a-table>

    <a-pagination
      v-if="!failed" class="u-mt-16" :current="state.page" :page-size="state.size" :total="total" show-size-changer
      @change="onPageChange"
    />

    <RoundDrawer :round-id="state.round" @close="closeRound" />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsSyncApi, SyncRoundListParams } from '@/api/assets/sync'
import { useAccountChoices } from '@/hooks/use-asset-filters'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import type { Provider, RoundState, SyncRound } from '@/types/assets'
import { providerLabel, providerOptions } from '@/utils/cloud-provider'
import { formatDateTime } from '@/utils/date-time'
import RoundDrawer from './RoundDrawer.vue'
import { coverageText, readRoundsQuery, roundStateColor, roundStates, writeRoundsQuery, type RoundsUrlState } from './rounds'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { has } = usePermission()
const api = inject<AssetsSyncApi>('assetsSyncApi')!
const accountApi = inject<AssetsAccountApi | undefined>('assetsAccountApi', undefined)
const canReadAccounts = computed(() => has('assets:account:read'))

// All state lives in the URL; only well-formed values are read.
const state = computed(() => readRoundsQuery(route.query))

// Every change goes through the URL; the route watcher loads. Replace keeps
// intermediate states (typing, page clamps) out of the history.
function navigate(next: RoundsUrlState, replace = false) {
  const target = { path: route.path, query: writeRoundsQuery(next) }
  void (replace ? router.replace(target) : router.push(target))
}
// Filter changes return to the first page and close the drawer.
function patch(values: Partial<RoundsUrlState>, replace = false) { navigate({ ...state.value, ...values, page: 1, round: undefined }, replace) }
function setProvider(value: Provider | undefined) {
  // Account options are per provider; a provider change clears the account.
  patch({ provider: value || undefined, account_id: value === state.value.provider ? state.value.account_id : undefined })
}
function accountId(value: number | string | null | undefined) {
  const id = value == null || value === '' ? undefined : Number(value)
  return id !== undefined && Number.isSafeInteger(id) && id > 0 ? id : undefined
}
function setAccount(value: number | string | null | undefined) { patch({ account_id: accountId(value) }) }
// The numeric input changes on every keystroke; each one replaces the entry.
function setAccountId(value: number | string | null | undefined) { patch({ account_id: accountId(value) }, true) }
function setState(value: RoundState | undefined) { patch({ state: value || undefined }) }
function setLatest(event: { target: { checked: boolean } }) { patch({ latest: event.target.checked }) }
function resetFilters() { navigate({ page: 1, size: state.value.size, latest: false }) }
function onPageChange(page: number, size: number) {
  navigate({ ...state.value, page: size !== state.value.size ? 1 : page, size })
}
function openRound(id: number) { navigate({ ...state.value, round: id }) }
function closeRound() { navigate({ ...state.value, round: undefined }) }

const items = ref<SyncRound[]>([])
const total = ref(0)
const loading = ref(false)
const failed = ref(false)
let generation = 0
let alive = true

function params(): SyncRoundListParams {
  const s = state.value
  const out: SyncRoundListParams = {}
  if (s.provider) out.provider = s.provider
  if (s.account_id !== undefined) out.account_id = s.account_id
  if (s.state) out.state = s.state
  if (s.latest) out.latest = true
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
  total.value = 0
  failed.value = false
  loading.value = true
  try {
    const result = await api.listRounds(params())
    if (!current()) return
    items.value = result.items
    total.value = result.total
    // The total shrank below the current page: go to the last valid page.
    const last = Math.max(1, Math.ceil(result.total / state.value.size))
    if (state.value.page > last) navigate({ ...state.value, page: last }, true)
  } catch {
    if (current()) failed.value = true
  } finally {
    if (current()) loading.value = false
  }
}

const { accountOptions, loadingAccounts } = useAccountChoices({
  accountApi, canReadAccounts, provider: () => state.value.provider,
  identity: () => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`,
})

// The drawer (round) does not reload the list.
const listKey = computed(() => JSON.stringify({ ...state.value, round: undefined }))
watch([listKey, () => auth.user?.id, () => auth.permissions.join('|')], () => { void load() }, { immediate: true })
onBeforeUnmount(() => { alive = false; generation += 1 })

const stateOptions = computed(() => roundStates.map(value => ({ value, label: t(`assets.sync_rounds.state.${value}`) })))
const columns = computed(() => [
  { key: 'round', title: t('assets.sync_rounds.round') },
  { key: 'account', title: t('assets.account.title') },
  { key: 'provider', title: t('assets.filters.provider') },
  { key: 'state', title: t('assets.sync_rounds.state_label') },
  { key: 'coverage', title: t('assets.sync_rounds.coverage') },
  { key: 'started_at', title: t('assets.sync.started_at') },
  { key: 'finished_at', title: t('assets.sync.finished_at') },
  { key: 'trigger', title: t('assets.sync.trigger') },
  // Fixed so Details stays in view while the wide table scrolls.
  { key: 'actions', title: t('common.actions'), fixed: 'right' as const },
])

function formatTime(value: string | null | undefined) { return formatDateTime(value ?? '', '—') }
</script>

<style scoped lang="scss">
.filter-row { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
.filter-row > :deep(.ant-select), .filter-row > :deep(.ant-input-number) { width: 180px; }
.round-link { padding-inline: 0; }
</style>
