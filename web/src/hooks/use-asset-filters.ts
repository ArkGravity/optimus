import { computed, onScopeDispose, ref, shallowRef, toValue, watch, type MaybeRefOrGetter } from 'vue'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { ResourceListParams } from '@/api/assets/resource'
import type { AssetFamily, Provider, TagOp } from '@/types/assets'
import type { RelationFilter } from '@/views/assets/components/relation-filter'
import { usePageState } from './usePageState'

export interface AssetFilterState extends Omit<ResourceListParams, 'page' | 'size'> {
  state?: string
  vpc_id?: string
  network_ref?: string
  ip?: string
  tag_key?: string
  tag_op?: TagOp
  tag_value?: string
  engine?: string
  status?: string
}
export interface AssetFiltersOptions {
  family: AssetFamily
  canReadAccounts: MaybeRefOrGetter<boolean>
  accountApi?: Pick<AssetsAccountApi, 'list'>
  defaultFilters?: AssetFilterState
  defaultPageSize?: number
  // A one-shot provider handed over by a link (the Overview). It is read
  // once, after the page state is restored and before the account watcher;
  // a value replaces the filters with { provider } and returns to page 1.
  seedProvider?: () => Provider | undefined
  // A valid relation pair the view opened with. A fresh relation entry
  // starts at page 1 without the restored filters (a seeded provider is
  // kept). The pair is URL-only: never written to the page state.
  relation?: RelationFilter
  // Whether a user is signed in (from the auth store). Without one no
  // account lookup is sent, whatever codes are left over.
  signedIn?: () => boolean
  // The signed-in identity and permission set (from the auth store). Account
  // choices and account errors belong to it: a change clears them at once and
  // drops every pending page, and the choices load again once the store has
  // settled (sign-out and sign-in write the user and the codes separately).
  identity?: () => unknown
}

export type AccountChoice = { label: string; value: number }

// fetchAccountChoices pages through every account the caller may list for
// the provider. It returns undefined once current() turns false, so a
// superseded load never applies its options.
export async function fetchAccountChoices(api: Pick<AssetsAccountApi, 'list'>, provider: ResourceListParams['provider'], current: () => boolean): Promise<AccountChoice[] | undefined> {
  const choices: AccountChoice[] = []
  let currentPage = 1
  let total = 0
  do {
    const result = await api.list({ provider, page: currentPage, size: 100 })
    if (!current()) return undefined
    choices.push(...result.items.map(account => ({ label: account.name, value: account.id })))
    total = result.total
    if (result.items.length === 0) break
    currentPage += 1
  } while (choices.length < total)
  return choices
}

// useAccountChoices owns the account selector options of a URL-driven view
// (search, sync health). Options belong to one identity, permission and
// provider: any change clears them at once and drops a pending load.
export function useAccountChoices(options: {
  accountApi?: Pick<AssetsAccountApi, 'list'>
  canReadAccounts: MaybeRefOrGetter<boolean>
  provider: () => ResourceListParams['provider']
  identity: () => unknown
}) {
  const accountOptions = ref<AccountChoice[]>([])
  const loadingAccounts = ref(false)
  let generation = 0
  let alive = true
  async function load() {
    const token = ++generation
    accountOptions.value = []
    loadingAccounts.value = false
    if (!toValue(options.canReadAccounts) || !options.accountApi) return
    loadingAccounts.value = true
    const current = () => alive && token === generation
    try {
      const choices = await fetchAccountChoices(options.accountApi, options.provider(), current)
      if (choices && current()) accountOptions.value = choices
    } catch {
      // The selector stays empty; the other filters still work.
    } finally {
      if (current()) loadingAccounts.value = false
    }
  }
  watch([() => toValue(options.canReadAccounts), options.provider, options.identity], () => { void load() }, { immediate: true, flush: 'sync' })
  onScopeDispose(() => { alive = false; generation += 1; accountOptions.value = []; loadingAccounts.value = false })
  return { accountOptions, loadingAccounts }
}

// Only controls are restored. Responses, options and request generations are ephemeral.
// While a relation pair is active the live controls are not retained: the
// page state keeps the list state from before the drill-down, so leaving
// it by Back restores that state.
export function useAssetFilters(options: AssetFiltersOptions) {
  const filters = ref<AssetFilterState>({ ...options.defaultFilters })
  const page = ref(1)
  const pageSize = ref(options.defaultPageSize ?? 20)
  const relation = shallowRef<RelationFilter | undefined>(options.relation)
  const retained = { filters: ref<AssetFilterState>({ ...filters.value }), page: ref(page.value), pageSize: ref(pageSize.value) }
  usePageState(retained, 'asset-filters')
  function restoreRetained() {
    // Read first: assigning the filters resets the page, which is retained
    // at once while no pair is active.
    const saved = { filters: { ...retained.filters.value }, page: retained.page.value, pageSize: retained.pageSize.value }
    filters.value = saved.filters
    page.value = saved.page
    pageSize.value = saved.pageSize
  }
  function retain() {
    if (relation.value) return
    retained.filters.value = { ...filters.value }
    retained.page.value = page.value
    retained.pageSize.value = pageSize.value
  }
  restoreRetained()
  const seeded = options.seedProvider?.()
  if (seeded || relation.value) {
    filters.value = seeded ? { provider: seeded } : {}
    page.value = 1
  }
  retain()
  const canReadAccounts = computed(() => toValue(options.canReadAccounts))
  const accountOptions = ref<AccountChoice[]>([])
  const loadingAccounts = ref(false)
  const accountError = ref<unknown>()
  const loading = ref(false)
  const requestError = ref<unknown>()
  let alive = true
  let generation = 0
  let accountGeneration = 0

  function invalidateRequests() { generation += 1; loading.value = false; requestError.value = undefined }
  function captureRequest() { generation += 1; return generation }
  function isCurrentRequest(token: number) { return alive && token === generation }
  async function runRequest<T>(request: () => Promise<T>, apply: (value: T) => void): Promise<boolean> {
    const token = captureRequest()
    loading.value = true
    requestError.value = undefined
    try {
      const result = await request()
      if (!isCurrentRequest(token)) return false
      apply(result)
      return true
    } catch (error) {
      if (!isCurrentRequest(token)) return false
      requestError.value = error
      throw error
    } finally {
      if (isCurrentRequest(token)) loading.value = false
    }
  }

  function setFilters(patch: Partial<AssetFilterState>) {
    const next = { ...filters.value }
    const changed = (key: keyof AssetFilterState) => Object.hasOwn(patch, key) && patch[key] !== next[key]
    if (changed('provider') || changed('account_id')) {
      for (const key of ['account_id', 'project_id', 'region', 'zone', 'vpc_id', 'network_ref', 'state', 'engine', 'status'] as const) {
        if (key !== 'account_id' || changed('provider')) delete next[key]
      }
    } else if (changed('project_id')) {
      for (const key of ['region', 'zone', 'vpc_id', 'network_ref'] as const) delete next[key]
    } else if (changed('region')) delete next.zone
    // The server refuses an operator or value without a key, and a value
    // with exists, empty or missing.
    const tagKeyRemoved = changed('tag_key') && !patch.tag_key
    Object.assign(next, patch)
    if (tagKeyRemoved) { delete next.tag_op; delete next.tag_value }
    if (next.tag_op && next.tag_op !== 'equals') delete next.tag_value
    for (const key of Object.keys(next) as Array<keyof AssetFilterState>) {
      if (next[key] === undefined || next[key] === '') delete next[key]
    }
    filters.value = next
    page.value = 1
  }

  function resetFilters() {
    filters.value = { ...options.defaultFilters }
    page.value = 1
  }

  watch(filters, () => { page.value = 1; invalidateRequests() }, { deep: true, flush: 'sync' })
  watch([page, pageSize], invalidateRequests, { flush: 'sync' })
  watch([filters, page, pageSize], retain, { deep: true, flush: 'sync' })

  // enter applies a link entry: a fresh relation pair, a one-shot provider,
  // or both. It starts at page 1 with only the seeded provider.
  function enter(entry: { provider?: Provider; relation?: RelationFilter }) {
    relation.value = entry.relation
    filters.value = entry.provider ? { provider: entry.provider } : {}
    page.value = 1
    retain()
  }
  // leaveRelation drops the pair. restore brings back the list state from
  // before the drill-down (Back); otherwise the current filters are kept at
  // page 1 (Clear) and retained from now on.
  function leaveRelation(restore: boolean) {
    relation.value = undefined
    if (restore) restoreRetained()
    else page.value = 1
    retain()
  }

  const identity = options.identity ?? (() => undefined)
  const signedIn = options.signedIn ?? (() => true)
  function clearAccounts() {
    accountGeneration += 1
    accountOptions.value = []
    accountError.value = undefined
    loadingAccounts.value = false
  }
  async function loadAccounts() {
    clearAccounts()
    const token = accountGeneration
    if (!signedIn() || !canReadAccounts.value || !options.accountApi) return
    loadingAccounts.value = true
    // Every continuation, later pages included, is bound to the identity and
    // generation captured here.
    const owner = identity()
    const current = () => alive && signedIn() && canReadAccounts.value && token === accountGeneration && identity() === owner
    const provider = filters.value.provider
    try {
      const choices = await fetchAccountChoices(options.accountApi, provider, current)
      if (choices && current()) accountOptions.value = choices
    } catch (error) {
      if (current()) accountError.value = error
    } finally {
      if (current()) loadingAccounts.value = false
    }
  }
  // A provider change reloads at once; the seed is applied before this point.
  watch(() => filters.value.provider, () => { void loadAccounts() }, { flush: 'sync' })
  // Identity or permission change: clear synchronously, so nothing of the
  // previous identity stays visible or applies, then reload once, batched,
  // after the store has settled. Without account read no lookup is sent.
  watch([canReadAccounts, identity], clearAccounts, { flush: 'sync' })
  watch([canReadAccounts, identity], () => { void loadAccounts() })
  void loadAccounts()
  onScopeDispose(() => {
    alive = false
    invalidateRequests()
    accountGeneration += 1
    loadingAccounts.value = false
    accountOptions.value = []
    accountError.value = undefined
  })
  return { family: options.family, filters, page, pageSize, relation, enter, leaveRelation, canReadAccounts, accountOptions, loadingAccounts, accountError, loading, requestError, setFilters, resetFilters, loadAccounts, captureRequest, isCurrentRequest, invalidateRequests, runRequest }
}

export type AssetFiltersController = ReturnType<typeof useAssetFilters>
