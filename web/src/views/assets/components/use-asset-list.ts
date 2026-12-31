import { computed, inject, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter, type LocationQuery } from 'vue-router'
import type { AssetsAccountApi } from '@/api/assets/account'
import type { AssetsSyncApi } from '@/api/assets/sync'
import { canOpenSection } from '@/utils/section-access'
import { syncRunsSection } from '@/views/assets/sections'
import type { RelationListParams, ResourceListParams } from '@/api/assets/resource'
import { useAssetFilters, type AssetFilterState, type AssetFiltersController } from '@/hooks/use-asset-filters'
import { usePermission } from '@/hooks/usePermission'
import { useI18n } from '@/hooks/useI18n'
import { useAuthStore } from '@/stores/auth'
import type { AssetFamily, DatabaseEndpoint, ListResponse, LocationType, NetworkInterface, Provider } from '@/types/assets'
import { providerOptions } from '@/utils/cloud-provider'
import { readRelationFilter, relatedToParam, relationParam, sameRelation, type RelationFilter } from './relation-filter'

// One-shot URL field of an Overview link: the target family list applies it
// once to its in-memory filters and removes it from the URL by replace.
export const overviewProviderParam = 'overview_provider'

// readOverviewProvider returns the single valid provider of the one-shot
// field; any other value (unknown, empty, repeated) gives undefined.
export function readOverviewProvider(query: LocationQuery): Provider | undefined {
  const value = query[overviewProviderParam]
  return typeof value === 'string' && providerOptions.some(option => option.value === value) ? value as Provider : undefined
}

// withoutOverviewProvider returns the query without the one-shot field, or
// undefined when the field is absent and no replace is needed. Every other
// key, a public provider included, is kept.
export function withoutOverviewProvider(query: LocationQuery): LocationQuery | undefined {
  if (!Object.hasOwn(query, overviewProviderParam)) return undefined
  const { [overviewProviderParam]: _consumed, ...rest } = query
  return rest
}

// hasActiveFilters reports whether any list filter, a relation pair
// included, narrows the results.
export function hasActiveFilters(filters: AssetFilterState, relation?: RelationFilter): boolean {
  return !!relation || Object.values(filters).some(value => value !== undefined && value !== '' && value !== false)
}

// normalizeListEntry reads the link fields of a family list URL in one pass:
// the one-shot overview provider and the relation pair. query is the URL to
// replace with (overview field removed, pair normalized or dropped, every
// other key kept), or undefined when the URL is already canonical.
export function normalizeListEntry(query: LocationQuery, family: AssetFamily): { provider?: Provider; relation?: RelationFilter; query?: LocationQuery } {
  const provider = readOverviewProvider(query)
  const { filter, normalizedQuery } = readRelationFilter(query, family)
  return { provider, relation: filter, query: withoutOverviewProvider(normalizedQuery ?? query) ?? normalizedQuery }
}

// resourceEmptyKey picks the empty-table text: filters that match nothing,
// a known failure of the latest visible sync run, or a scope that holds no
// assets of the family. Without evidence it never claims a sync state.
export function resourceEmptyKey(filters: AssetFilterState, latestSyncFailed: boolean, relation?: RelationFilter): string {
  if (hasActiveFilters(filters, relation)) return 'assets.empty.no_match'
  return latestSyncFailed ? 'assets.empty.sync_failed' : 'assets.empty.none'
}

// tagFilterIncomplete reports a tag filter the server refuses: an equals
// operator still waiting for its value, or an operator or value (for example
// restored from page state) without a key. No request is sent until it is
// completed. A key alone keeps the legacy existence match.
export function tagFilterIncomplete(filters: Pick<AssetFilterState, 'tag_key' | 'tag_op' | 'tag_value'>): boolean {
  if (!filters.tag_key?.trim()) return !!filters.tag_op || !!filters.tag_value?.trim()
  return filters.tag_op === 'equals' && !filters.tag_value?.trim()
}

// The controller owns request generations. Rows and totals are never workspace state.
// afterLoad runs only for the current request: after it succeeds (true) or
// fails (false). A superseded request never calls it. While ready() is
// false no request is sent and the table stays empty. onResult receives the
// full response of the current request only, before afterLoad.
// The caller must hold assets:resource:read (read from the auth store):
// without it no request is sent and the rows stay empty. A change of the
// signed-in user or of the permission set drops the pending result and
// loads again for the new identity.
export function useListData<T, R extends ListResponse<T> = ListResponse<T>>(controller: AssetFiltersController, request: () => Promise<R>, afterLoad?: (loaded: boolean, total: number) => void, ready: () => boolean = () => true, onResult?: (result: R) => void) {
  const items = shallowRef<T[]>([])
  const total = ref(0)
  const { t } = useI18n()
  const auth = useAuthStore()
  const canRead = () => auth.permissions.includes('assets:resource:read')
  const errorMessage = computed(() => controller.requestError.value || controller.accountError.value ? t('network.error') : '')
  async function reload() {
    items.value = []
    total.value = 0
    if (!canRead() || !ready()) {
      // Supersede any request still in flight for the previous filters.
      controller.invalidateRequests()
      return
    }
    let loaded: boolean
    try {
      // false: the request was superseded and its result discarded.
      let current: R | undefined
      loaded = await controller.runRequest(request, result => { items.value = result.items; total.value = result.total; current = result })
      if (!loaded) return
      if (current) onResult?.(current)
    } catch {
      // runRequest rethrows only the current request's failure; it is rendered locally.
      loaded = false
    }
    afterLoad?.(loaded, total.value)
  }
  function onPageChange(page: number, size: number) {
    const nextPage = size !== controller.pageSize.value ? 1 : page
    if (nextPage === controller.page.value && size === controller.pageSize.value) return
    controller.pageSize.value = size
    controller.page.value = nextPage
    void reload()
  }
  onMounted(() => { void reload() })
  const identity = [() => auth.user?.id, () => auth.permissions.join('|')]
  // Synchronous: every store write drops the rows and any pending result at
  // once, so a response settling right after the change is never applied.
  watch(identity, () => {
    items.value = []
    total.value = 0
    controller.invalidateRequests()
  }, { flush: 'sync' })
  // Batched: one reload per change, after the identity has settled (sign-out
  // and sign-in write the user and the codes separately). No user, no load.
  watch(identity, () => { if (auth.user) void reload() })
  return { items, total, errorMessage, reload, onPageChange }
}

// Frozen list seam: family-specific pages supply supported extra filters and their typed fetcher.
// One normalization pass, before the account watcher and the first load,
// handles the link fields: the one-shot overview_provider seeds the provider
// filter, a valid relation pair is kept (a numeric AWS key normalized) and
// an invalid or half pair is dropped; one replace applies the result. A
// fresh relation entry starts at page 1 without retained filters. A
// same-path navigation that adds the overview field or a new pair does the
// same and loads once; one that leaves the pair (Back) restores the list
// state from before the drill-down. Back and Forward never carry the
// overview field, so they never re-seed.
export function useResourceList<T>(family: AssetFamily, fetcher: (params: AssetFilterState & ResourceListParams & RelationListParams) => Promise<ListResponse<T>>, extraFields: Array<keyof AssetFilterState> = []) {
  const { has } = usePermission()
  const route = useRoute()
  const router = useRouter()
  const listPath = route.path
  const auth = useAuthStore()
  const identity = () => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`
  const entry = normalizeListEntry(route.query, family)
  // The account selector serves only a list the caller may read: without
  // resource read no account lookup is sent and the choices stay empty.
  const controller = useAssetFilters({ family, canReadAccounts: () => has('assets:resource:read') && has('assets:account:read'), accountApi: inject<AssetsAccountApi>('assetsAccountApi'), seedProvider: () => entry.provider, relation: entry.relation, identity, signedIn: () => !!auth.user })
  function replaceQuery(query: LocationQuery) {
    void router.replace({ path: route.path, query, hash: route.hash })
  }
  const { t } = useI18n()
  const syncApi = inject<AssetsSyncApi | undefined>('assetsSyncApi', undefined)
  const latestSyncFailed = ref(false)
  let syncGeneration = 0
  const activeFilters = () => hasActiveFilters(controller.filters.value, controller.relation.value)
  // Evidence for the empty state: the latest sync run the caller may see,
  // asked only for an unfiltered empty list by readers of the sync runs
  // section. A failed lookup leaves the sync state unknown.
  // The evidence belongs to the identity that asked for it.
  async function checkLatestSync(loaded: boolean, count: number) {
    const token = ++syncGeneration
    const owner = identity()
    latestSyncFailed.value = false
    if (!loaded || count > 0 || activeFilters() || !auth.user) return
    if (!syncApi || !canOpenSection(syncRunsSection, has)) return
    try {
      const runs = await syncApi.listRuns({ page: 1, size: 1 })
      if (token === syncGeneration && identity() === owner) latestSyncFailed.value = runs.items[0]?.status === 'failed'
    } catch { /* Unknown sync state: the empty text stays neutral. */ }
  }
  // Synchronous: an identity or permission change drops the evidence and any
  // pending probe at once; the next load decides again.
  watch(identity, () => { syncGeneration += 1; latestSyncFailed.value = false }, { flush: 'sync' })
  const data = useListData<T>(controller, () => {
    const params: AssetFilterState & ResourceListParams & RelationListParams = { page: controller.page.value, size: controller.pageSize.value }
    const relation = controller.relation.value
    // Every family list accepts the tag trio, standalone subnets included; only
    // the nested subnet list refuses it.
    for (const key of ['provider', 'account_id', 'project_id', 'region', 'zone', 'q', 'include_deleted', 'tag_key', 'tag_op', 'tag_value', ...extraFields] as Array<keyof AssetFilterState>) {
      // A drill-down reads live rows only: include_deleted is never sent with the pair.
      if (relation && key === 'include_deleted') continue
      const value = controller.filters.value[key]
      if (value !== undefined && value !== '') Object.assign(params, { [key]: value })
    }
    if (relation) Object.assign(params, { [relatedToParam]: relation.related_to, [relationParam]: relation.relation })
    return fetcher(params)
  // Ready: codes left over without a signed-in user never allow a request.
  }, (loaded, count) => { void checkLatestSync(loaded, count) }, () => !!auth.user && !tagFilterIncomplete(controller.filters.value))
  // Only this list's own path: while leaving, the next route is not ours.
  // The replace below re-runs this watcher with a canonical URL, which then
  // changes nothing.
  watch(() => [route.query[overviewProviderParam], route.query[relatedToParam], route.query[relationParam]], () => {
    if (route.path !== listPath) return
    const next = normalizeListEntry(route.query, family)
    const current = controller.relation.value
    if (next.provider || (next.relation && !sameRelation(next.relation, current))) {
      controller.enter({ provider: next.provider, relation: next.relation })
      void data.reload()
    } else if (!next.relation && current) {
      controller.leaveRelation(true)
      void data.reload()
    }
    if (next.query) replaceQuery(next.query)
  })
  if (entry.query) replaceQuery(entry.query)
  // clearRelation removes the pair by replace, so Back afterwards goes to the
  // page before the drill-down; later filters are kept and page 1 loads once.
  function clearRelation() {
    if (!controller.relation.value) return
    controller.leaveRelation(false)
    const { [relatedToParam]: _relatedTo, [relationParam]: _relation, ...query } = route.query
    replaceQuery(query)
    void data.reload()
  }
  const emptyText = computed(() => {
    if (data.errorMessage.value) return data.errorMessage.value
    if (tagFilterIncomplete(controller.filters.value)) return t(controller.filters.value.tag_key?.trim() ? 'assets.tags.op.value_required' : 'assets.tags.op.key_required')
    return t(resourceEmptyKey(controller.filters.value, latestSyncFailed.value, controller.relation.value))
  })
  return { controller, ...data, emptyText, relation: computed(() => controller.relation.value), clearRelation }
}
export function locationLabel(record: { location_type: LocationType; location: string }, t: (key: string) => string) {
  const type = t(`assets.filters.location.${record.location_type}`)
  return record.location_type === 'global' ? type : `${type}: ${record.location || '—'}`
}
export function booleanFact(value: boolean | null | undefined, t: (key: string) => string) { return t(value == null ? 'assets.detail.not_applicable' : value ? 'assets.detail.yes' : 'assets.detail.no') }

export function observedAddresses(nics: NetworkInterface[], visibility: 'private' | 'public') {
  return [...new Set(nics.flatMap(nic => [...nic[`${visibility}_ipv4`], ...nic[`${visibility}_ipv6`]]))].join(', ')
}
export function observedNetworks(nics: NetworkInterface[]) { return [...new Set(nics.map(nic => nic.network_ref).filter(Boolean))].join(', ') }

export function formatEndpoints(endpoints: DatabaseEndpoint[]) { return endpoints.map(endpoint => `${endpoint.type}: ${endpoint.address}${endpoint.port == null ? '' : `:${endpoint.port}`}`).join(', ') }

// Account identifiers (GCP project, AWS owner account) are blanked by the API
// for callers without detail access to the row's account. Show a dash where
// the provider has the identifier, and leave it undefined where it does not.
export function accountIdentity(provider: string, key: 'project_id' | 'owner_id', value: string | undefined): string | undefined {
  if (value) return value
  const applicable = key === 'project_id' ? provider === 'gcp' : provider === 'aws'
  return applicable ? '—' : undefined
}
export function scalarFact(value: unknown, t: (key: string) => string) { return value == null || value === '' ? t('assets.detail.not_applicable') : value }
