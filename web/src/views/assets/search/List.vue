<template>
  <div class="search-page">
    <a-card>
      <div class="search-bar">
        <span class="search-control search-control--q">
          <a-input
            data-testid="search-q" :value="draft.q" allow-clear
            :placeholder="t('assets.search.q')" :aria-label="t('assets.search.q')"
            @change="draft.q = ($event.target as HTMLInputElement).value" @press-enter="submit"
          />
        </span>
        <a-checkbox data-testid="search-text-mode" :checked="draft.q_mode === 'text'" @change="setTextMode">
          {{ t('assets.search.treat_as_text') }}
        </a-checkbox>
        <span class="search-control">
          <a-select
            data-testid="search-provider" :value="draft.provider" :options="providerOptions" allow-clear
            :placeholder="t('assets.filters.provider')" :aria-label="t('assets.filters.provider')" @change="setProvider"
          />
        </span>
        <span class="search-control">
          <a-select
            v-if="canReadAccounts" data-testid="search-account" :value="draft.account_id"
            :options="accountOptions" :loading="loadingAccounts" allow-clear show-search option-filter-prop="label"
            :placeholder="t('assets.account.title')" :aria-label="t('assets.account.title')" @change="setAccount"
          />
          <a-input-number
            v-else data-testid="search-account-id" :value="draft.account_id" :min="1" :precision="0"
            :placeholder="t('assets.filters.account_id')" :aria-label="t('assets.filters.account_id')" @change="setAccount"
          />
        </span>
        <span class="search-control">
          <a-input
            data-testid="search-region" :value="draft.region" allow-clear
            :placeholder="t('assets.filters.region')" :aria-label="t('assets.filters.region')"
            @change="draft.region = ($event.target as HTMLInputElement).value" @press-enter="submit"
          />
        </span>
        <span class="search-control">
          <a-input
            data-testid="search-tag-key" :value="draft.tag_key" allow-clear
            :placeholder="t('assets.filters.tag_key')" :aria-label="t('assets.filters.tag_key')"
            @change="setTagKey(($event.target as HTMLInputElement).value)" @press-enter="submit"
          />
        </span>
        <span class="search-control">
          <a-select
            data-testid="search-tag-op" :value="draft.tag_op" :options="tagOpOptions" allow-clear :disabled="!draft.tag_key?.trim()"
            :placeholder="t('assets.tags.op.label')" :aria-label="t('assets.tags.op.label')" @change="setTagOp"
          />
        </span>
        <span class="search-control">
          <a-input
            data-testid="search-tag-value" :value="draft.tag_value" allow-clear :disabled="!tagValueAllowed"
            :placeholder="t('assets.filters.tag_value')" :aria-label="t('assets.filters.tag_value')"
            @change="draft.tag_value = ($event.target as HTMLInputElement).value" @press-enter="submit"
          />
        </span>
        <a-button type="primary" data-testid="search-submit" @click="submit">{{ t('assets.search.submit') }}</a-button>
        <span v-if="match" class="search-match" data-testid="search-match">
          {{ t('assets.search.match_label') }}: <a-tag>{{ t(`assets.search.match.${match}`) }}</a-tag>
        </span>
      </div>
      <p class="search-help">{{ t('assets.tags.op.help') }}</p>
    </a-card>

    <a-empty v-if="incomplete" :description="t('assets.tags.op.value_required')" />
    <a-empty v-else-if="!hasCriterion" :description="t('assets.search.prompt')" />
    <!-- Searches wait for a fresh scope summary; a failed lookup is shown
         with a retry instead of silently rendering no groups. -->
    <a-alert v-else-if="scopeFailed" data-testid="search-scope-error" type="error" show-icon :message="t('assets.search.scope_failed')">
      <template #action>
        <a-button size="small" data-testid="search-scope-retry" @click="retryScope">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>
    <a-empty v-else-if="scope && visibleGroups.length === 0" :description="t('assets.search.no_groups')" />
    <!-- A rejected query fails every group the same way: say so once. -->
    <a-alert v-else-if="queryError" data-testid="search-query-error" type="error" show-icon :message="queryError.title" :description="queryError.detail" />
    <template v-else>
      <a-card v-for="group in visibleGroups" :key="group.family" :data-testid="`group-${group.family}`" size="small" :title="t(group.label)">
        <template #extra><span class="group-total">{{ groupState[group.family].total }}</span></template>
        <a-alert v-if="groupState[group.family].error" data-testid="search-group-error" type="error" :message="t('network.error')" show-icon class="u-mb-16" />
        <a-table
          :columns="columnsFor(group.family)" :data-source="groupState[group.family].items" :loading="groupState[group.family].loading"
          :pagination="false" :locale="{ emptyText: t('assets.search.empty') }" row-key="asset_key" size="small" :scroll="{ x: 'max-content' }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'native_id'">
              <RouterLink v-if="group.route" :to="{ name: group.route, params: { id: record.asset_key }, state: { [searchFromState]: route.fullPath } }">{{ record.native_id }}</RouterLink>
              <span v-else>{{ record.native_id }}</span>
            </template>
            <template v-else-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
            <template v-else-if="column.key === 'account'">{{ record.cloud_account_name || record.cloud_account_id }}</template>
            <template v-else-if="column.key === 'location'">{{ locationLabel(record, t) }}</template>
            <template v-else-if="column.key === 'tags'"><TagsCell :tags="record.tags" :tag-status="record.tag_status" /></template>
            <template v-else>{{ scalarFact(record[column.dataIndex], t) }}</template>
          </template>
        </a-table>
        <a-pagination
          class="u-mt-16" size="small" :current="paging[group.family].page" :page-size="paging[group.family].size"
          :total="groupState[group.family].total" :page-size-options="pageSizeOptions" show-size-changer
          @change="(page: number, size: number) => onPageChange(group.family, page, size)"
        />
      </a-card>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter, type LocationQuery } from 'vue-router'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsSearchApi, SearchParams } from '@/api/assets/search'
import { useAccountChoices } from '@/hooks/use-asset-filters'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import type { Provider, SearchFamily, SearchMatch, SearchRow, TagOp } from '@/types/assets'
import { providerLabel, providerOptions } from '@/utils/cloud-provider'
import { isBizError } from '@/utils/http-error'
import { assetsScopeKey, assetsScopeStatusKey } from '../scope'
import { searchFromState } from '../components/detail-back'
import TagsCell from '../components/TagsCell.vue'
import { locationLabel, scalarFact, tagFilterIncomplete } from '../components/use-asset-list'

// The query bar state. Only the user's own choices live in the URL; the
// echoed match never does.
interface SearchState {
  q?: string
  q_mode?: 'auto' | 'text'
  provider?: Provider
  account_id?: number
  region?: string
  tag_key?: string
  tag_op?: TagOp
  tag_value?: string
}

interface GroupSpec { family: SearchFamily; scope: string; label: string; route?: string }
// Group order is fixed; vpc and subnet both need the network scope family.
const groups: GroupSpec[] = [
  { family: 'instance', scope: 'instance', label: 'assets.search.groups.instance', route: 'assets.instances.detail' },
  { family: 'database', scope: 'database', label: 'assets.search.groups.database', route: 'assets.databases.detail' },
  { family: 'vpc', scope: 'network', label: 'assets.search.groups.vpc', route: 'assets.vpcs.detail' },
  { family: 'subnet', scope: 'network', label: 'assets.search.groups.subnet', route: 'assets.subnets.detail' },
  { family: 'firewall', scope: 'firewall', label: 'assets.search.groups.firewall', route: 'assets.firewalls.detail' },
]
const DEFAULT_SIZE = 10
const pageSizeOptions = ['10', '20', '50']
const pageSizes = pageSizeOptions.map(Number)
// The server's validation code: the query itself was rejected.
const CODE_VALIDATION = 40002
const providers = providerOptions.map(option => option.value as string)
const tagOps: TagOp[] = ['exists', 'equals', 'empty', 'missing']

const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { has } = usePermission()
const api = inject<AssetsSearchApi>('assetsSearchApi')!
const accountApi = inject<AssetsAccountApi | undefined>('assetsAccountApi', undefined)
const scope = inject(assetsScopeKey, ref(null))
const scopeStatus = inject(assetsScopeStatusKey, undefined)
const scopeFailed = computed(() => !!scopeStatus?.failed.value)
function retryScope() { scopeStatus?.retry() }
const canReadAccounts = computed(() => has('assets:account:read'))

function text(value: LocationQuery[string] | undefined): string | undefined {
  const raw = Array.isArray(value) ? value[0] : value
  const trimmed = raw?.trim()
  return trimmed || undefined
}

// readQuery accepts only well-formed values; anything else is dropped.
function readQuery(query: LocationQuery): SearchState {
  const state: SearchState = {}
  const q = text(query.q)
  if (q) state.q = q
  const mode = text(query.q_mode)
  if (q && (mode === 'auto' || mode === 'text')) state.q_mode = mode
  const provider = text(query.provider)
  if (provider && providers.includes(provider)) state.provider = provider as Provider
  const account = text(query.account_id)
  if (account && /^[1-9]\d*$/.test(account)) state.account_id = Number(account)
  const region = text(query.region)
  if (region) state.region = region
  const tagKey = text(query.tag_key)
  if (tagKey) {
    state.tag_key = tagKey
    const op = text(query.tag_op)
    if (op && tagOps.includes(op as TagOp)) state.tag_op = op as TagOp
    const value = text(query.tag_value)
    if (value && (!state.tag_op || state.tag_op === 'equals')) state.tag_value = value
  }
  return state
}

// Each group's non-default page and size live in the URL as
// <family>_page and <family>_size, so Back and reload restore them.
interface Paging { page: number; size: number }
function readPaging(query: LocationQuery): Record<SearchFamily, Paging> {
  return Object.fromEntries(groups.map(({ family }) => {
    const page = text(query[`${family}_page`])
    const size = Number(text(query[`${family}_size`]))
    return [family, {
      page: page && /^[1-9]\d{0,8}$/.test(page) ? Number(page) : 1,
      size: pageSizes.includes(size) ? size : DEFAULT_SIZE,
    }]
  })) as Record<SearchFamily, Paging>
}

function toQuery(state: SearchState): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [key, value] of Object.entries(state)) {
    if (value !== undefined && value !== '') out[key] = String(value)
  }
  return out
}

const state = computed(() => readQuery(route.query))
const draft = reactive<SearchState>({})
// The normalized criteria, without paging: paging alone never touches the
// draft, so unsent edits survive it.
const criteriaKey = computed(() => JSON.stringify(toQuery(state.value)))
const draftKeys: Array<keyof SearchState> = ['q', 'q_mode', 'provider', 'account_id', 'region', 'tag_key', 'tag_op', 'tag_value']
watch(criteriaKey, () => {
  // Replace the draft in one pass, writing only fields that differ, so a
  // provider that stays the same never re-triggers the account options.
  const next = state.value
  for (const key of draftKeys) {
    if (draft[key] !== next[key]) Object.assign(draft, { [key]: next[key] })
  }
}, { immediate: true })

const tagValueAllowed = computed(() => !!draft.tag_key?.trim() && (!draft.tag_op || draft.tag_op === 'equals'))
const tagOpOptions = computed(() => tagOps.map(value => ({ value, label: t(`assets.tags.op.${value}`) })))

function setTextMode(event: { target?: { checked?: boolean } }) { draft.q_mode = event.target?.checked ? 'text' : undefined }
function setProvider(value: Provider | undefined) {
  if (value !== draft.provider) draft.account_id = undefined
  draft.provider = value || undefined
}
function setAccount(value: number | string | null | undefined) { draft.account_id = value == null || value === '' ? undefined : Number(value) }
function setTagKey(value: string) {
  draft.tag_key = value
  if (!value.trim()) { draft.tag_op = undefined; draft.tag_value = undefined }
}
function setTagOp(value: TagOp | undefined) {
  draft.tag_op = value || undefined
  if (draft.tag_op && draft.tag_op !== 'equals') draft.tag_value = undefined
}

// submit writes the user's choices to the URL; the route watcher loads.
// Criterion edits drop every group's page. Submitting unchanged criteria
// keeps every group's page and size and retries what failed (the scope
// lookup, the query or a group).
function submit() {
  const query = toQuery(readQuery(toQuery({ ...draft, q: draft.q?.trim(), region: draft.region?.trim(), tag_key: draft.tag_key?.trim(), tag_value: draft.tag_value?.trim() })))
  if (JSON.stringify(query) === criteriaKey.value) {
    retryFailed()
    return
  }
  void router.push({ path: route.path, query })
}

// Accounts for the selector, for account readers only.
const { accountOptions, loadingAccounts } = useAccountChoices({
  accountApi, canReadAccounts, provider: () => draft.provider,
  identity: () => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`,
})

const hasCriterion = computed(() => !!state.value.q || !!state.value.tag_key)
const incomplete = computed(() => tagFilterIncomplete(state.value))
const visibleGroups = computed(() => {
  const summary = scope.value
  return summary ? groups.filter(group => summary.families.includes(group.scope)) : []
})

const paging = computed(() => readPaging(route.query))
interface GroupState { items: SearchRow[]; total: number; loading: boolean; error: boolean; generation: number }
const groupState = reactive(Object.fromEntries(groups.map(group => [group.family, { items: [], total: 0, loading: false, error: false, generation: 0 }])) as unknown as Record<SearchFamily, GroupState>)
const match = ref<SearchMatch>()
// A validation rejection of the query, shown once above the groups.
const queryError = ref<{ title: string; detail?: string }>()
let alive = true

function params(family: SearchFamily): SearchParams {
  const s = state.value
  const out: SearchParams = { family }
  if (s.q) {
    out.q = s.q
    if (s.q_mode) out.q_mode = s.q_mode
  }
  for (const key of ['provider', 'account_id', 'region', 'tag_key', 'tag_op', 'tag_value'] as const) {
    if (s[key] !== undefined) Object.assign(out, { [key]: s[key] })
  }
  out.page = paging.value[family].page
  out.size = paging.value[family].size
  return out
}

// Every load takes a new per-group generation, so any earlier response for
// the group (older query, filters, scope, identity, page or size) is dropped.
async function loadGroup(family: SearchFamily) {
  const g = groupState[family]
  const token = ++g.generation
  g.items = []
  g.total = 0
  g.error = false
  g.loading = false
  const ready = alive && hasCriterion.value && !incomplete.value && visibleGroups.value.some(group => group.family === family)
  if (!ready) return
  g.loading = true
  const current = () => alive && token === g.generation
  try {
    const sent = params(family)
    const result = await api.searchAssets(sent)
    if (!current()) return
    // A total that shrank below the URL page: move the URL to the last
    // valid page (the route watcher re-requests it), so the highlighted
    // page, the URL and the request agree.
    const last = Math.max(1, Math.ceil(result.total / (sent.size ?? DEFAULT_SIZE)))
    if ((sent.page ?? 1) > last) {
      clampPage(family, last, sent.size ?? DEFAULT_SIZE)
      return
    }
    g.items = result.items
    g.total = result.total
    match.value = result.match
  } catch (cause) {
    if (!current()) return
    if (isBizError(cause) && cause.code === CODE_VALIDATION) {
      const key = cause.messageKey
      queryError.value = { title: key && te(key) ? t(key) : t('common.validation'), detail: cause.message || undefined }
    } else {
      g.error = true
    }
  } finally {
    if (current()) g.loading = false
  }
}

function reloadAll() {
  match.value = undefined
  queryError.value = undefined
  for (const group of groups) void loadGroup(group.family)
}

function retryFailed() {
  if (scopeFailed.value) { retryScope(); return }
  if (queryError.value) { reloadAll(); return }
  for (const group of groups) if (groupState[group.family].error) void loadGroup(group.family)
}

// The current URL query with one group's page and size replaced.
function pagingQuery(family: SearchFamily, page: number, size: number, base: LocationQuery | Record<string, string> = route.query): Record<string, string> {
  const query: Record<string, string> = {}
  for (const [key, value] of Object.entries(base)) {
    const raw = Array.isArray(value) ? value[0] : value
    if (raw != null && key !== `${family}_page` && key !== `${family}_size`) query[key] = raw
  }
  if (page !== 1) query[`${family}_page`] = String(page)
  if (size !== DEFAULT_SIZE) query[`${family}_size`] = String(size)
  return query
}

// Clamps of several groups can land before the first replace finishes;
// each builds on the pending query so none is lost.
let pendingClamp: Record<string, string> | undefined
function clampPage(family: SearchFamily, page: number, size: number) {
  const query = pagingQuery(family, page, size, pendingClamp ?? route.query)
  pendingClamp = query
  void router.replace({ path: route.path, query }).finally(() => { if (pendingClamp === query) pendingClamp = undefined })
}

// Paging goes through the URL like every other choice.
function onPageChange(family: SearchFamily, page: number, size: number) {
  const current = paging.value[family]
  const nextPage = size !== current.size ? 1 : page
  if (nextPage === current.page && size === current.size) return
  void router.push({ path: route.path, query: pagingQuery(family, nextPage, size) })
}

// The request key: query and filters, scope summary, identity and each
// group's page and size. A paging-only change reloads only that group.
watch(
  [criteriaKey, () => scope.value, () => auth.user?.id, () => auth.permissions.join('|'), () => JSON.stringify(paging.value)],
  (next, previous) => {
    if (!previous || next.slice(0, 4).some((value, index) => value !== previous[index])) { reloadAll(); return }
    const before = JSON.parse(previous[4] as string) as Record<SearchFamily, Paging>
    for (const group of groups) {
      const now = paging.value[group.family]
      if (now.page !== before[group.family].page || now.size !== before[group.family].size) void loadGroup(group.family)
    }
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  alive = false
  for (const group of groups) groupState[group.family].generation += 1
})

function columnsFor(family: SearchFamily) {
  return [
    { key: 'native_id', title: t('assets.detail.fields.native_id') },
    { key: 'name', title: t('assets.detail.fields.name'), dataIndex: 'name' },
    { key: 'provider', title: t('assets.filters.provider') },
    { key: 'account', title: t('assets.account.title') },
    { key: 'location', title: t('assets.detail.fields.location') },
    ...(family === 'subnet' ? [{ key: 'network_ref', title: t('assets.filters.network_ref'), dataIndex: 'network_ref' }] : []),
    { key: 'native_status', title: t('assets.detail.fields.native_status'), dataIndex: 'native_status' },
    { key: 'tags', title: t('assets.resource.common.tags') },
    { key: 'last_seen_at', title: t('assets.resource.common.last_seen_at'), dataIndex: 'last_seen_at' },
  ]
}
</script>

<style scoped>
.search-page { display: flex; flex-direction: column; gap: 12px; }
.search-bar { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; }
.search-control { flex: 0 0 168px; width: 168px; }
.search-control--q { flex-basis: 320px; width: 320px; }
.search-control :deep(.ant-select),
.search-control :deep(.ant-input),
.search-control :deep(.ant-input-affix-wrapper),
.search-control :deep(.ant-input-number) { width: 100%; }
.search-match { color: var(--ant-color-text-secondary); }
.search-help { margin: 8px 0 0; color: var(--ant-color-text-secondary); font-size: 12px; }
.group-total { color: var(--ant-color-text-secondary); font-variant-numeric: tabular-nums; }
</style>
