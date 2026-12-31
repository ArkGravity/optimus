/* eslint-disable vue/one-component-per-file */
import { defineComponent, h, type PropType } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import en from '@/locales/en-US.json'
import zh from '@/locales/zh-CN.json'
import { useAssetFilters } from '@/hooks/use-asset-filters'
import type * as RealI18n from '@/hooks/useI18n'
import { useAuthStore } from '@/stores/auth'
import { useWorkspaceStore } from '@/stores/workspace'
import WorkspaceView from '@/components/layout/WorkspaceView.vue'
import type { MeUser } from '@/types/api'
import type { AssetFamily, AssetKey, ListResponse, RelatedGroup } from '@/types/assets'
import { permissionDirective } from '@/directives/permission'
import { sectionRouteMeta } from '@/utils/section-access'
import Inventory from '../Inventory.vue'
import { inventorySections } from '../sections'
import { listStubs } from './__tests__/resource-list-contract'
import { relatedDrillDownLink } from './related'
import { accountIdentity, hasActiveFilters, readOverviewProvider, resourceEmptyKey, scalarFact, useListData, useResourceList, withoutOverviewProvider } from './use-asset-list'
import { detailSections } from './detail-fields'
import { firewall, instance } from './__tests__/fixtures'

function pendingList() { let resolve!: (value: unknown) => void; let reject!: (error: Error) => void; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }

// Keys by default; the drill-down suites switch to the real locales.
const i18nMode = vi.hoisted(() => ({ real: false }))
vi.mock('@/hooks/useI18n', async importOriginal => {
  const actual = await importOriginal<typeof RealI18n>()
  return { useI18n: () => i18nMode.real ? actual.useI18n() : { t: (key: string) => key } }
})

const readCodes = ['assets:resource:read', 'assets:account:read']
function signIn(pinia: Pinia, id = 1, codes = readCodes) {
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setUser({ id, username: `user-${id}` } as MeUser)
  auth.setPermissions(codes)
  return auth
}
beforeEach(() => { signIn(createPinia()) })

describe('useListData onResult', () => {
  type Page = ListResponse<number> & { page: number }
  function deferred() { let resolve!: (value: Page) => void; const promise = new Promise<Page>(yes => { resolve = yes }); return { promise, resolve } }
  it('receives the full response of the current request only, before afterLoad', async () => {
    const first = deferred(); const second = deferred()
    const request = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const calls: string[] = []
    const onResult = vi.fn((result: Page) => { calls.push(`result:${result.page}`) })
    const afterLoad = vi.fn((loaded: boolean) => { calls.push(`after:${loaded}`) })
    let reload!: () => Promise<void>
    const wrapper = mount(defineComponent({ setup() {
      const controller = useAssetFilters({ family: 'instance', canReadAccounts: () => false })
      reload = useListData<number, Page>(controller, request, afterLoad, undefined, onResult).reload
      return () => h('div')
    } }))
    void reload()
    first.resolve({ items: [1], total: 1, page: 1 })
    second.resolve({ items: [2], total: 1, page: 2 })
    await flushPromises()
    expect(onResult).toHaveBeenCalledTimes(1)
    expect(onResult).toHaveBeenCalledWith({ items: [2], total: 1, page: 2 })
    expect(calls).toEqual(['result:2', 'after:true'])
    wrapper.unmount()
  })
})

describe('resource scalar unavailable presentation', () => {
  for (const [locale, messages] of [['en-US', en], ['zh-CN', zh]] as const) {
    it(`localizes missing scalar facts and preserves real zero and false in ${locale}`, () => {
      const t = (key: string) => key === 'assets.detail.not_applicable' ? messages.assets.detail.not_applicable : key
      for (const value of [undefined, null, '']) expect(scalarFact(value, t)).toBe(messages.assets.detail.not_applicable)
      for (const value of [0, false, 'READY']) expect(scalarFact(value, t)).toBe(value)
    })
  }
})

describe('account identifiers hidden by the data scope', () => {
  it('shows a dash for a blanked identifier only where the provider has one', () => {
    expect(accountIdentity('gcp', 'project_id', '')).toBe('—')
    expect(accountIdentity('gcp', 'project_id', 'target-project')).toBe('target-project')
    expect(accountIdentity('aws', 'project_id', '')).toBeUndefined()
    expect(accountIdentity('aws', 'owner_id', undefined)).toBe('—')
    expect(accountIdentity('aws', 'owner_id', '123456789012')).toBe('123456789012')
    expect(accountIdentity('aliyun', 'owner_id', undefined)).toBeUndefined()
  })

  it('renders blanked identifiers in the detail sections', () => {
    const data = { ...firewall, provider: 'aws' as const, project_id: '', owner_id: undefined }
    const fields = detailSections({ family: 'firewall', data }).flatMap(section => section.fields)
    expect(fields.find(f => f.label === 'owner_id')?.value).toBe('—')
    expect(fields.find(f => f.label === 'project_id')?.value).toBeUndefined()
    const gcp = detailSections({ family: 'instance', data: { ...instance, provider: 'gcp' as const, project_id: '' } }).flatMap(section => section.fields)
    expect(gcp.find(f => f.label === 'project_id')?.value).toBe('—')
  })
})

describe('overview provider field', () => {
  it('reads only a single valid provider', () => {
    expect(readOverviewProvider({ overview_provider: 'gcp' })).toBe('gcp')
    expect(readOverviewProvider({ overview_provider: 'aws' })).toBe('aws')
    expect(readOverviewProvider({ overview_provider: 'aliyun' })).toBe('aliyun')
    for (const value of ['azure', '', ['gcp'], null]) expect(readOverviewProvider({ overview_provider: value })).toBeUndefined()
    expect(readOverviewProvider({ provider: 'aws' })).toBeUndefined()
  })
  it('removes only the overview field, and nothing when it is absent', () => {
    expect(withoutOverviewProvider({ overview_provider: 'gcp', provider: 'aws', x: '1' })).toEqual({ provider: 'aws', x: '1' })
    expect(withoutOverviewProvider({ overview_provider: 'azure' })).toEqual({})
    expect(withoutOverviewProvider({})).toBeUndefined()
    expect(withoutOverviewProvider({ provider: 'aws' })).toBeUndefined()
  })
})

describe('family list handoff and access', () => {
  type Row = { id: number; asset_key: string }
  const computePath = '/assets/inventory/compute'
  const Probe = defineComponent({ setup() {
    const list = useResourceList<Row>('instance', params => fetcher(params))
    probe = list
    return () => h('ul', list.items.value.map(row => h('li', { 'data-row': row.asset_key }, row.asset_key)))
  } })
  let fetcher: ReturnType<typeof vi.fn>
  let probe: ReturnType<typeof useResourceList<Row>>
  const mounted: VueWrapper[] = []
  afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()) })
  function page(...keys: string[]) { return { items: keys.map((asset_key, id) => ({ id, asset_key })), total: keys.length } }
  function pending() { let resolve!: (value: ListResponse<Row>) => void; const promise = new Promise<ListResponse<Row>>(yes => { resolve = yes }); return { promise, resolve } }

  // A fresh tab: its own Pinia, workspace and router opened at href.
  async function open(href: string, options: { codes?: string[]; restored?: Record<string, unknown>; load?: ReturnType<typeof vi.fn>; accounts?: ReturnType<typeof vi.fn>; runs?: ReturnType<typeof vi.fn>; signedOut?: boolean } = {}) {
    const pinia = createPinia()
    const auth = signIn(pinia, 1, options.codes ?? readCodes)
    // Codes left over without a user never allow a request.
    if (options.signedOut) auth.setUser(null)
    if (options.restored) Object.assign(useWorkspaceStore().state(computePath).values, options.restored)
    fetcher = options.load ?? vi.fn().mockResolvedValue(page('aws:instance:1'))
    const accountList = options.accounts ?? vi.fn().mockResolvedValue({ items: [], total: 0 })
    const listRuns = options.runs ?? vi.fn().mockResolvedValue({ items: [], total: 0 })
    const router: Router = createRouter({ history: createMemoryHistory(), routes: [
      { path: computePath, component: Probe },
      { path: '/elsewhere', component: { render: () => h('p', 'elsewhere') } },
    ] })
    await router.push(href)
    await router.isReady()
    const replace = vi.spyOn(router, 'replace')
    const wrapper = mount(WorkspaceView, { global: { plugins: [pinia, router], provide: { assetsAccountApi: { list: accountList }, assetsSyncApi: { listRuns } } } })
    mounted.push(wrapper)
    await flushPromises()
    return { wrapper, router, accountList, listRuns, auth, replace }
  }
  const sent = () => fetcher.mock.calls.map(call => call[0])

  it('seeds before the account watcher and the first load, then removes only the field', async () => {
    const { router, accountList } = await open(`${computePath}?overview_provider=aws&x=1#h`, { restored: { 'asset-filters.filters': { region: 'r1' }, 'asset-filters.page': 3 } })
    expect(sent()).toEqual([{ provider: 'aws', page: 1, size: 20 }])
    expect(accountList.mock.calls.length).toBeGreaterThan(0)
    expect(accountList.mock.calls.map(call => call[0].provider)).toEqual(accountList.mock.calls.map(() => 'aws'))
    expect(router.currentRoute.value.fullPath).toBe(`${computePath}?x=1#h`)
  })

  it('opens a new tab at the canonical href with the provider applied', async () => {
    const { router } = await open('/assets/inventory/compute?overview_provider=gcp')
    expect(sent()).toEqual([{ provider: 'gcp', page: 1, size: 20 }])
    expect(router.currentRoute.value.fullPath).toBe(computePath)
  })

  it('drops an invalid field without seeding', async () => {
    const { router } = await open(`${computePath}?overview_provider=azure&x=1`, { restored: { 'asset-filters.filters': { region: 'r1' } } })
    expect(sent()).toEqual([{ region: 'r1', page: 1, size: 20 }])
    expect(router.currentRoute.value.fullPath).toBe(`${computePath}?x=1`)
  })

  it('applies a same-path navigation that adds the field once', async () => {
    const { router, replace } = await open(`${computePath}?x=1`, { restored: { 'asset-filters.filters': { region: 'r1' }, 'asset-filters.page': 2 } })
    expect(sent()).toEqual([{ region: 'r1', page: 2, size: 20 }])
    expect(replace).not.toHaveBeenCalled()
    await router.push(`${computePath}?overview_provider=aliyun&x=1`)
    await flushPromises()
    expect(sent()).toEqual([{ region: 'r1', page: 2, size: 20 }, { provider: 'aliyun', page: 1, size: 20 }])
    expect(replace).toHaveBeenCalledOnce()
    expect(router.currentRoute.value.fullPath).toBe(`${computePath}?x=1`)
  })

  it('keeps edited filters and page on Back and Forward without re-seeding', async () => {
    const { router } = await open(`${computePath}?overview_provider=aws`)
    probe.controller.setFilters({ region: 'r2' })
    await probe.reload()
    probe.onPageChange(2, 20)
    await flushPromises()
    expect(sent().at(-1)).toEqual({ provider: 'aws', region: 'r2', page: 2, size: 20 })
    await router.push('/elsewhere'); await flushPromises()
    router.back(); await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe(computePath)
    expect(sent().at(-1)).toEqual({ provider: 'aws', region: 'r2', page: 2, size: 20 })
    router.forward(); await flushPromises()
    router.back(); await flushPromises()
    expect(sent().at(-1)).toEqual({ provider: 'aws', region: 'r2', page: 2, size: 20 })
    expect(sent().filter(params => params.page === 1 && !params.region)).toHaveLength(1)
  })

  it('starts a reload after consumption with default filters', async () => {
    await open(`${computePath}?overview_provider=aws`)
    probe.controller.setFilters({ region: 'r2' })
    await flushPromises()
    await open(computePath)
    expect(sent()).toEqual([{ page: 1, size: 20 }])
  })

  it('ignores and keeps a public provider field', async () => {
    const { router, replace } = await open(`${computePath}?provider=aws`)
    expect(sent()).toEqual([{ page: 1, size: 20 }])
    expect(replace).not.toHaveBeenCalled()
    expect(router.currentRoute.value.fullPath).toBe(`${computePath}?provider=aws`)
  })

  it('sends nothing without resource read and clears rows on revocation', async () => {
    await open(computePath, { codes: ['assets:account:read'] })
    expect(fetcher).not.toHaveBeenCalled()
    const { wrapper, auth } = await open(computePath)
    expect(wrapper.findAll('[data-row]')).toHaveLength(1)
    fetcher.mockClear()
    auth.setPermissions(['assets:account:read'])
    await flushPromises()
    expect(fetcher).not.toHaveBeenCalled()
    expect(wrapper.findAll('[data-row]')).toHaveLength(0)
  })

  it('asks no account or sync run lookup after resource-read revocation, and drops a pending account page', async () => {
    const second = pendingList()
    const accounts = vi.fn((params: { page: number }) => params.page === 1
      ? Promise.resolve({ items: [{ id: 1, name: 'a1' }], total: 2 })
      : second.promise)
    const runs = vi.fn().mockResolvedValue({ items: [{ status: 'failed' }], total: 1 })
    const { auth, accountList, listRuns } = await open(computePath, { codes: [...readCodes, 'assets:sync:read'], accounts, runs, load: vi.fn().mockResolvedValue(page()) })
    // Page 2 of the account choices is still pending.
    expect(accountList.mock.calls.at(-1)?.[0]).toMatchObject({ page: 2 })
    accountList.mockClear(); listRuns.mockClear()
    auth.setPermissions(['assets:account:read', 'assets:sync:read'])
    await flushPromises()
    second.resolve({ items: [{ id: 2, name: 'a2' }], total: 2 })
    await flushPromises()
    expect(accountList).not.toHaveBeenCalled()
    expect(listRuns).not.toHaveBeenCalled()
    expect(probe.controller.accountOptions.value).toEqual([])
    expect(probe.controller.canReadAccounts.value).toBe(false)
  })

  it('sends nothing after sign-out and clears rows', async () => {
    const { wrapper, auth } = await open(computePath)
    expect(wrapper.findAll('[data-row]')).toHaveLength(1)
    fetcher.mockClear()
    auth.reset()
    await flushPromises()
    expect(fetcher).not.toHaveBeenCalled()
    expect(wrapper.findAll('[data-row]')).toHaveLength(0)
  })

  it('reloads exactly once when the user and codes change together', async () => {
    const { auth } = await open(computePath)
    fetcher.mockClear()
    auth.setUser({ id: 3, username: 'user-3' } as MeUser)
    auth.setPermissions(['assets:resource:read'])
    await flushPromises()
    expect(fetcher).toHaveBeenCalledOnce()
  })

  it('drops a late result after an identity swap with the same codes', async () => {
    const first = pending(); const second = pending()
    const { wrapper, auth } = await open(computePath, { load: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    await flushPromises()
    first.resolve(page('aws:instance:old')); await flushPromises()
    expect(wrapper.find('[data-row="aws:instance:old"]').exists()).toBe(false)
    second.resolve(page('aws:instance:new')); await flushPromises()
    expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['aws:instance:new'])
    expect(fetcher).toHaveBeenCalledTimes(2)
  })

  // Account choices, account errors and the latest-run evidence belong to the
  // identity that loaded them, exactly like the rows.
  function accounts(...names: string[]) { return { items: names.map((name, i) => ({ id: i + 1, name })), total: names.length } }
  function deferredAccounts() { let resolve!: (value: unknown) => void; const promise = new Promise(yes => { resolve = yes }); return { promise, resolve } }
  const choiceLabels = () => probe.controller.accountOptions.value.map(choice => choice.label)

  it('clears already-loaded choices at once on an identity swap and loads B\'s own after the store settles', async () => {
    const list = vi.fn().mockResolvedValueOnce(accounts('a-account')).mockResolvedValueOnce(accounts('b-account'))
    const { auth } = await open(computePath, { accounts: list })
    expect(choiceLabels()).toEqual(['a-account'])
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    // Synchronous: nothing of A is visible after the store write.
    expect(choiceLabels()).toEqual([])
    expect(list).toHaveBeenCalledOnce()
    await flushPromises()
    expect(list).toHaveBeenCalledTimes(2)
    expect(choiceLabels()).toEqual(['b-account'])
  })

  it('clears an account error at once on an identity swap', async () => {
    const list = vi.fn().mockRejectedValueOnce(new Error('boom')).mockResolvedValueOnce(accounts('b-account'))
    const { auth } = await open(computePath, { accounts: list })
    expect(probe.controller.accountError.value).toBeDefined()
    expect(probe.errorMessage.value).toBe('network.error')
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    expect(probe.controller.accountError.value).toBeUndefined()
    await flushPromises()
    expect(probe.errorMessage.value).toBe('')
    expect(choiceLabels()).toEqual(['b-account'])
  })

  it('drops pending choices and later account pages of the previous identity', async () => {
    const firstPage = deferredAccounts(); const secondPage = deferredAccounts()
    const list = vi.fn()
      .mockReturnValueOnce(firstPage.promise).mockReturnValueOnce(secondPage.promise)
      .mockResolvedValueOnce(accounts('b-account'))
    const { auth } = await open(computePath, { accounts: list })
    // A's first page asks for a second one.
    firstPage.resolve({ items: [{ id: 1, name: 'a-1' }], total: 2 }); await flushPromises()
    expect(list).toHaveBeenCalledTimes(2)
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    await flushPromises()
    secondPage.resolve({ items: [{ id: 2, name: 'a-2' }], total: 2 }); await flushPromises()
    expect(choiceLabels()).toEqual(['b-account'])
    expect(list).toHaveBeenCalledTimes(3)
  })

  it('drops a pending choice load on an identity swap', async () => {
    const stale = deferredAccounts()
    const list = vi.fn().mockReturnValueOnce(stale.promise).mockResolvedValueOnce(accounts('b-account'))
    const { auth } = await open(computePath, { accounts: list })
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    await flushPromises()
    stale.resolve(accounts('a-account')); await flushPromises()
    expect(choiceLabels()).toEqual(['b-account'])
    expect(probe.controller.loadingAccounts.value).toBe(false)
  })

  it('sends no account lookup after sign-out and clears the choices', async () => {
    const list = vi.fn().mockResolvedValue(accounts('a-account'))
    const { auth } = await open(computePath, { accounts: list })
    list.mockClear()
    auth.reset()
    expect(choiceLabels()).toEqual([])
    await flushPromises()
    expect(list).not.toHaveBeenCalled()
  })

  const syncCodes = [...readCodes, 'assets:sync:read']
  it('drops a late latest-run probe of the previous identity', async () => {
    const runs = deferredAccounts()
    const resource = pending()
    const load = vi.fn().mockResolvedValueOnce(page()).mockReturnValueOnce(resource.promise)
    const { auth, listRuns } = await open(computePath, { codes: syncCodes, load, runs: vi.fn().mockReturnValueOnce(runs.promise) })
    expect(listRuns).toHaveBeenCalledOnce()
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    await flushPromises()
    runs.resolve({ items: [{ status: 'failed' }], total: 1 }); await flushPromises()
    expect(probe.emptyText.value).toBe('assets.empty.none')
  })

  it('clears known sync evidence at once on an identity swap', async () => {
    const resource = pending()
    const load = vi.fn().mockResolvedValueOnce(page()).mockReturnValueOnce(resource.promise)
    const { auth } = await open(computePath, { codes: syncCodes, load, runs: vi.fn().mockResolvedValue({ items: [{ status: 'failed' }], total: 1 }) })
    expect(probe.emptyText.value).toBe('assets.empty.sync_failed')
    auth.setUser({ id: 2, username: 'user-2' } as MeUser)
    expect(probe.emptyText.value).toBe('assets.empty.none')
  })

  describe('identity with a relation pair', () => {
    const pairHref = `${computePath}?related_to=aws:vpc:9&relation=R1.rev`
    const pair = { related_to: 'aws:vpc:9', relation: 'R1.rev' }

    it('an A→B swap with the same codes drops A\'s pending list and account choices', async () => {
      const first = pending(); const second = pending()
      const staleAccounts = deferredAccounts()
      const list = vi.fn().mockReturnValueOnce(staleAccounts.promise).mockResolvedValueOnce(accounts('b-account'))
      const { wrapper, auth } = await open(pairHref, { load: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise), accounts: list })
      expect(sent()).toEqual([{ ...pair, page: 1, size: 20 }])
      auth.setUser({ id: 2, username: 'user-2' } as MeUser)
      expect(choiceLabels()).toEqual([])
      await flushPromises()
      first.resolve(page('aws:instance:old')); staleAccounts.resolve(accounts('a-account')); await flushPromises()
      expect(wrapper.find('[data-row="aws:instance:old"]').exists()).toBe(false)
      expect(choiceLabels()).toEqual(['b-account'])
      second.resolve(page('aws:instance:new')); await flushPromises()
      expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['aws:instance:new'])
      // B's one reload still carries the pair: it is URL state, not identity state.
      expect(sent()).toEqual([{ ...pair, page: 1, size: 20 }, { ...pair, page: 1, size: 20 }])
    })

    it('never sends include_deleted with the pair', async () => {
      await open(pairHref)
      probe.controller.setFilters({ include_deleted: true, region: 'r1' })
      await probe.reload()
      expect(sent().at(-1)).toEqual({ ...pair, region: 'r1', page: 1, size: 20 })
    })

    it('a signed-out mount sends no list, account or sync request', async () => {
      const { accountList, listRuns } = await open(pairHref, { signedOut: true, codes: [...readCodes, 'assets:sync:read'] })
      expect(fetcher).not.toHaveBeenCalled()
      expect(accountList).not.toHaveBeenCalled()
      expect(listRuns).not.toHaveBeenCalled()
    })

    it('a pair change while signed out sends no request', async () => {
      const { router, auth, accountList } = await open(pairHref)
      fetcher.mockClear(); accountList.mockClear()
      auth.setUser(null)
      await flushPromises()
      await router.push(`${computePath}?related_to=aws:vpc:10&relation=R1.rev`)
      await flushPromises()
      await router.push(computePath)
      await flushPromises()
      expect(fetcher).not.toHaveBeenCalled()
      expect(accountList).not.toHaveBeenCalled()
    })
  })
})

describe('relation pair counts as a filter', () => {
  it('counts the pair, so the empty text is no match', () => {
    const pair = { related_to: 'aws:vpc:9' as const, relation: 'R1.rev' }
    expect(hasActiveFilters({}, pair)).toBe(true)
    expect(hasActiveFilters({})).toBe(false)
    expect(resourceEmptyKey({}, true, pair)).toBe('assets.empty.no_match')
    expect(resourceEmptyKey({}, true)).toBe('assets.empty.sync_failed')
  })
})

// The real list views at their production paths, opened in a fresh router,
// Pinia and workspace at the href the Related card resolves.
describe('relation drill-downs on the family lists', () => {
  const COMPUTE = '/assets/inventory/compute'
  const SUBNETS = '/assets/inventory/network/subnets'
  const FIREWALLS = '/assets/inventory/network/firewalls'
  const DATABASES = '/assets/inventory/databases'
  const listMethods = ['listInstances', 'listStandaloneSubnets', 'listFirewalls', 'listDatabases', 'listVPCs'] as const
  type ListMethod = typeof listMethods[number]
  const Segmented = defineComponent({ props: { value: { type: String, default: undefined } }, setup: () => () => h('div') })
  // The shared table stub plus the empty text the list passes in.
  const Table = defineComponent({
    props: { dataSource: { type: Array as PropType<Array<Record<string, unknown>>>, default: () => [] }, locale: { type: Object as PropType<{ emptyText?: string }>, default: undefined } },
    setup(props, { attrs, slots }) {
      return () => h('div', [h(listStubs['a-table'], { ...attrs, dataSource: props.dataSource }, slots), props.dataSource.length ? null : h('p', { 'data-testid': 'empty-text' }, props.locale?.emptyText ?? '')])
    },
  })
  const stubs = {
    ...listStubs,
    'a-table': Table,
    'a-segmented': Segmented,
    'a-spin': { template: '<div class="spin"><slot/></div>' },
    'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
    'a-alert': { props: ['message'], template: '<div class="alert"><p role="alert">{{ message }}</p><slot name="action" /></div>' },
    'a-tooltip': { template: '<span><slot/></span>' },
  }
  const components = { AButton: Button, AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination }
  const mounted: VueWrapper[] = []
  beforeEach(() => {
    i18nMode.real = true
    vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
  })
  afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()); document.body.innerHTML = ''; vi.unstubAllGlobals(); i18nMode.real = false })

  function rows(total: number, ...keys: string[]) { return { items: keys.map((asset_key, id) => ({ id, asset_key, network_interfaces: [], tags: {}, cidr_blocks: [], endpoints: [], native_details: {} })), total } }
  function group(target_family: AssetFamily, related_to: AssetKey, relation: string): RelatedGroup {
    return { relation: relation.split('.')[0]!, group: relation, name: 'x', direction: 'reverse', class: 'reverse', target_family, capability: 'supported', status: 'ok', total: 21, unknown_candidates: 0, items: [], drill_down: { related_to, relation } }
  }
  function makeRouter(): Router {
    return createRouter({ history: createMemoryHistory(), routes: [
      ...inventorySections.map(section => ({ path: `/assets/inventory/${section.key}`, component: Inventory, meta: { ...sectionRouteMeta(section), assetsSection: section.key } })),
      { path: '/assets/inventory/network/:type(vpcs|subnets|firewalls)', component: Inventory, meta: { ...sectionRouteMeta(inventorySections[2]), assetsSection: 'network' } },
      { path: '/elsewhere', component: { render: () => h('p', 'elsewhere') } },
    ] })
  }
  type Api = Record<ListMethod, ReturnType<typeof vi.fn>>
  async function openList(target: string | RelatedGroup, options: { restored?: { path: string; values: Record<string, unknown> }; api?: Partial<Api>; locale?: 'en-US' | 'zh-CN'; codes?: string[]; start?: string; runs?: ReturnType<typeof vi.fn> } = {}) {
    const pinia = createPinia()
    const auth = signIn(pinia, 1, options.codes ?? readCodes)
    if (options.restored) Object.assign(useWorkspaceStore().state(options.restored.path).values, options.restored.values)
    const api = Object.fromEntries(listMethods.map(method => [method, options.api?.[method] ?? vi.fn().mockResolvedValue(rows(21, 'aws:x:1'))])) as Api
    const listRuns = options.runs ?? vi.fn().mockResolvedValue({ items: [], total: 0 })
    const router = makeRouter()
    if (options.start) await router.push(options.start)
    const href = typeof target === 'string' ? target : router.resolve(relatedDrillDownLink(target)!).href
    await router.push(href)
    await router.isReady()
    const replace = vi.spyOn(router, 'replace')
    const i18n = createI18n({ legacy: false, locale: options.locale ?? 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': en, 'zh-CN': zh } })
    const wrapper = mount(WorkspaceView, { attachTo: document.body, global: {
      plugins: [i18n, pinia, router],
      provide: {
        assetsScopeApi: { get: vi.fn().mockResolvedValue({ has_read_grant: true, families: ['database', 'firewall', 'instance', 'network'], can_create_account: false }) },
        assetsResourceApi: api,
        assetsAccountApi: { list: vi.fn().mockResolvedValue({ items: [], total: 0 }) },
        assetsSyncApi: { listRuns },
      },
      directives: { permission: permissionDirective },
      components,
      stubs,
    } })
    mounted.push(wrapper)
    await flushPromises()
    const calls = () => listMethods.flatMap(method => api[method].mock.calls.map(call => ({ method, params: call[0] })))
    return { wrapper, router, replace, api, auth, calls, href, listRuns }
  }
  const fullPath = (router: Router) => router.currentRoute.value.fullPath
  const bannerText = (wrapper: VueWrapper) => wrapper.find('[data-testid="relation-filter-text"]')

  it.each([
    [group('instance', 'aws:vpc:9', 'R1.rev'), 'listInstances', `${COMPUTE}?related_to=aws:vpc:9&relation=R1.rev`, 'Instances'],
    [group('subnet', 'aws:vpc:9', 'R9.rev'), 'listStandaloneSubnets', `${SUBNETS}?related_to=aws:vpc:9&relation=R9.rev`, 'Subnets'],
    [group('firewall', 'aws:vpc:9', 'R8.rev'), 'listFirewalls', `${FIREWALLS}?related_to=aws:vpc:9&relation=R8.rev`, 'Firewalls'],
    [group('database', 'aws:vpc:9', 'R5.rev'), 'listDatabases', `${DATABASES}?related_to=aws:vpc:9&relation=R5.rev`, 'Databases'],
    [group('firewall', 'gcp:instance:5', 'R3.declared'), 'listFirewalls', `${FIREWALLS}?related_to=gcp:instance:5&relation=R3.declared`, 'Firewalls'],
  ] as const)('opens the Related href for $target_family and sends exactly the pair', async (g, method, href, name) => {
    const { router, replace, calls, href: opened, wrapper } = await openList(g)
    expect(opened).toBe(href)
    // Loaded directly: no landing redirect and no normalization replace.
    expect(replace).not.toHaveBeenCalled()
    expect(fullPath(router)).toBe(href)
    expect(calls()).toEqual([{ method, params: { related_to: g.drill_down!.related_to, relation: g.drill_down!.relation, page: 1, size: 20 } }])
    expect(bannerText(wrapper).text()).toBe(`Showing ${name} related to ${g.drill_down!.related_to}`)
    expect(wrapper.find('.ant-checkbox-input').attributes('disabled')).toBeDefined()
  })

  // GCP instance → firewalls: the declared-target and the service-account
  // groups open the same list but never read as the same relation.
  const subgroupDetail = {
    'en-US': { 'R3.declared': en.assets.related.group.firewall_declared_targets, 'R3.service_accounts': en.assets.related.group.firewall_service_accounts },
    'zh-CN': { 'R3.declared': zh.assets.related.group.firewall_declared_targets, 'R3.service_accounts': zh.assets.related.group.firewall_service_accounts },
  } as const
  it.each([
    ['en-US', 'R3.declared', 'Showing Firewalls related to gcp:instance:5'],
    ['en-US', 'R3.service_accounts', 'Showing Firewalls related to gcp:instance:5'],
    ['zh-CN', 'R3.declared', '正在显示 gcp:instance:5 的关联防火墙'],
    ['zh-CN', 'R3.service_accounts', '正在显示 gcp:instance:5 的关联防火墙'],
  ] as const)('opens the %s GCP %s link with its own explanatory text', async (locale, relation, text) => {
    const { calls, wrapper, href } = await openList(group('firewall', 'gcp:instance:5', relation), { locale })
    expect(href).toBe(`${FIREWALLS}?related_to=gcp:instance:5&relation=${relation}`)
    expect(calls()).toEqual([{ method: 'listFirewalls', params: { related_to: 'gcp:instance:5', relation, page: 1, size: 20 } }])
    expect(bannerText(wrapper).text()).toBe(text)
    expect(wrapper.get('[data-testid="relation-filter-detail"]').text()).toBe(subgroupDetail[locale][relation])
  })

  it.each(['en-US', 'zh-CN'] as const)('same-instance switch between the GCP firewall groups in %s changes the text and drops the late result', async locale => {
    const a = pendingList(); const b = pendingList()
    const listFirewalls = vi.fn().mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
    const { router, wrapper, api } = await openList(group('firewall', 'gcp:instance:5', 'R3.declared'), { api: { listFirewalls }, locale })
    const detail = () => wrapper.get('[data-testid="relation-filter-detail"]').text()
    expect(detail()).toBe(subgroupDetail[locale]['R3.declared'])
    await router.push(`${FIREWALLS}?related_to=gcp:instance:5&relation=R3.service_accounts`)
    await flushPromises()
    expect(api.listFirewalls.mock.calls.map(call => call[0])).toEqual([
      { related_to: 'gcp:instance:5', relation: 'R3.declared', page: 1, size: 20 },
      { related_to: 'gcp:instance:5', relation: 'R3.service_accounts', page: 1, size: 20 },
    ])
    expect(detail()).toBe(subgroupDetail[locale]['R3.service_accounts'])
    expect(detail()).not.toBe(subgroupDetail[locale]['R3.declared'])
    a.resolve(rows(1, 'gcp:firewall:declared')); await flushPromises()
    expect(wrapper.find('[data-row="gcp:firewall:declared"]').exists()).toBe(false)
    b.resolve(rows(1, 'gcp:firewall:sa')); await flushPromises()
    expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['gcp:firewall:sa'])
  })

  it('ordinary reverse links carry no subgroup text', async () => {
    const { wrapper } = await openList(group('firewall', 'aws:vpc:9', 'R8.rev'))
    expect(wrapper.find('[data-testid="relation-filter-detail"]').exists()).toBe(false)
  })

  it('renders the banner in zh-CN', async () => {
    const { wrapper } = await openList(group('instance', 'aws:vpc:9', 'R1.rev'), { locale: 'zh-CN' })
    expect(bannerText(wrapper).text()).toBe('正在显示 aws:vpc:9 的关联实例')
    expect(wrapper.get('[data-testid="clear-relation"]').text()).toBe('清除关联筛选')
  })

  it('counts the pair for the empty text and asks no sync probe', async () => {
    const { wrapper, listRuns } = await openList(group('instance', 'aws:vpc:9', 'R1.rev'), { api: { listInstances: vi.fn().mockResolvedValue(rows(0)) }, codes: [...readCodes, 'assets:sync:read'] })
    expect(wrapper.get('[data-testid="empty-text"]').text()).toBe(en.assets.empty.no_match)
    expect(listRuns).not.toHaveBeenCalled()
  })

  it('preloaded page state: starts at page 1 without retained filters, keeps later filters and never stores the pair', async () => {
    const values = { 'asset-filters.filters': { q: 'x', include_deleted: true }, 'asset-filters.page': 3 }
    const { wrapper, api } = await openList(group('instance', 'aws:vpc:9', 'R1.rev'), { restored: { path: COMPUTE, values } })
    expect(api.listInstances.mock.calls.map(call => call[0])).toEqual([{ related_to: 'aws:vpc:9', relation: 'R1.rev', page: 1, size: 20 }])
    await wrapper.get('input[data-testid="region"], [data-testid="region"] input').setValue('eu-west-1')
    await flushPromises()
    expect(api.listInstances.mock.calls.at(-1)?.[0]).toEqual({ region: 'eu-west-1', related_to: 'aws:vpc:9', relation: 'R1.rev', page: 1, size: 20 })
    const stored = useWorkspaceStore().state(COMPUTE).values
    expect(stored['asset-filters.filters']).toEqual({ q: 'x', include_deleted: true })
    expect(stored['asset-filters.page']).toBe(3)
    expect(JSON.stringify(stored)).not.toContain('related_to')
    expect(JSON.stringify(stored)).not.toContain('R1.rev')
  })

  it.each([
    ['a wrong target', COMPUTE, 'related_to=aws:vpc:9&relation=R8.rev', 'listInstances'],
    ['a wrong source', COMPUTE, 'related_to=aws:subnet:9&relation=R1.rev', 'listInstances'],
    ['an unsupported provider', DATABASES, 'related_to=gcp:subnet:1&relation=R6.rev', 'listDatabases'],
    ['overflow', COMPUTE, 'related_to=aws:vpc:9223372036854775808&relation=R1.rev', 'listInstances'],
    ['an empty related_to', COMPUTE, 'related_to=&relation=R1.rev', 'listInstances'],
    ['only relation', FIREWALLS, 'relation=R8.rev', 'listFirewalls'],
    ['a repeated related_to', SUBNETS, 'related_to=aws:vpc:9&related_to=aws:vpc:9&relation=R9.rev', 'listStandaloneSubnets'],
  ] as const)('drops an invalid relation pair: %s', async (_name, path, pair, method) => {
    const { router, replace, calls, wrapper } = await openList(`${path}?${pair}&x=1#h`)
    expect(replace).toHaveBeenCalledOnce()
    expect(fullPath(router)).toBe(`${path}?x=1#h`)
    expect(calls()).toEqual([{ method, params: { page: 1, size: 20 } }])
    expect(wrapper.text()).not.toContain(en.network.error)
    expect(bannerText(wrapper).exists()).toBe(false)
  })

  it('combines with overview_provider in one replace and one request', async () => {
    const restored = { path: COMPUTE, values: { 'asset-filters.filters': { region: 'r1' }, 'asset-filters.page': 2 } }
    const { router, replace, calls } = await openList(`${COMPUTE}?overview_provider=aws&related_to=aws:vpc:9&relation=R1.rev`, { restored })
    expect(replace).toHaveBeenCalledOnce()
    expect(fullPath(router)).toBe(`${COMPUTE}?related_to=aws:vpc:9&relation=R1.rev`)
    expect(calls()).toEqual([{ method: 'listInstances', params: { provider: 'aws', related_to: 'aws:vpc:9', relation: 'R1.rev', page: 1, size: 20 } }])
  })

  it('normalizes a numeric AWS key together with overview_provider in one replace', async () => {
    const { router, replace, calls } = await openList(`${COMPUTE}?overview_provider=aws&related_to=9&relation=R1.rev&x=1#h`)
    expect(replace).toHaveBeenCalledOnce()
    expect(fullPath(router)).toBe(`${COMPUTE}?related_to=aws:vpc:9&relation=R1.rev&x=1#h`)
    expect(calls()).toEqual([{ method: 'listInstances', params: { provider: 'aws', related_to: 'aws:vpc:9', relation: 'R1.rev', page: 1, size: 20 } }])
  })

  it('same-path A→B issues one request for B and discards A\'s late response', async () => {
    const a = pendingList(); const b = pendingList()
    const listInstances = vi.fn().mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
    const { router, wrapper, api } = await openList(`${COMPUTE}?related_to=aws:vpc:9&relation=R1.rev`, { api: { listInstances } })
    await router.push(`${COMPUTE}?related_to=aws:vpc:10&relation=R1.rev`)
    await flushPromises()
    expect(api.listInstances.mock.calls.map(call => call[0])).toEqual([
      { related_to: 'aws:vpc:9', relation: 'R1.rev', page: 1, size: 20 },
      { related_to: 'aws:vpc:10', relation: 'R1.rev', page: 1, size: 20 },
    ])
    a.resolve(rows(1, 'aws:instance:from-a')); await flushPromises()
    expect(wrapper.find('[data-row="aws:instance:from-a"]').exists()).toBe(false)
    b.resolve(rows(1, 'aws:instance:from-b')); await flushPromises()
    expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['aws:instance:from-b'])
    expect(bannerText(wrapper).text()).toBe('Showing Instances related to aws:vpc:10')
  })

  it('same-path A→B discards A\'s late error', async () => {
    const a = pendingList(); const b = pendingList()
    const listInstances = vi.fn().mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
    const { router, wrapper, api } = await openList(`${COMPUTE}?related_to=aws:vpc:9&relation=R1.rev`, { api: { listInstances } })
    await router.push(`${COMPUTE}?related_to=aws:vpc:10&relation=R1.rev`)
    await flushPromises()
    a.reject(new Error('stale pair secret')); await flushPromises()
    expect(wrapper.text()).not.toContain(en.network.error)
    expect(wrapper.text()).not.toContain('stale pair secret')
    b.resolve(rows(1, 'aws:instance:from-b')); await flushPromises()
    expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['aws:instance:from-b'])
    expect(api.listInstances).toHaveBeenCalledTimes(2)
  })

  it('Back after push restores the previous list state with one request', async () => {
    const restored = { path: COMPUTE, values: { 'asset-filters.filters': { region: 'r1' }, 'asset-filters.page': 2 } }
    const { router, api, wrapper } = await openList(COMPUTE, { restored })
    expect(api.listInstances.mock.calls.map(call => call[0])).toEqual([{ region: 'r1', page: 2, size: 20 }])
    await router.push(router.resolve(relatedDrillDownLink(group('instance', 'aws:vpc:9', 'R1.rev'))!).href)
    await flushPromises()
    expect(api.listInstances.mock.calls.at(-1)?.[0]).toEqual({ related_to: 'aws:vpc:9', relation: 'R1.rev', page: 1, size: 20 })
    expect(api.listInstances).toHaveBeenCalledTimes(2)
    router.back(); await flushPromises()
    expect(fullPath(router)).toBe(COMPUTE)
    expect(api.listInstances).toHaveBeenCalledTimes(3)
    expect(api.listInstances.mock.calls.at(-1)?.[0]).toEqual({ region: 'r1', page: 2, size: 20 })
    expect(bannerText(wrapper).exists()).toBe(false)
    expect(wrapper.find('.ant-checkbox-input').attributes('disabled')).toBeUndefined()
  })

  it('Clear by replace keeps later filters, reloads page 1 once, and Back skips the drill-down', async () => {
    const { router, api, wrapper } = await openList(group('instance', 'aws:vpc:9', 'R1.rev'), { start: '/elsewhere' })
    await wrapper.get('input[data-testid="region"], [data-testid="region"] input').setValue('eu-west-1')
    await flushPromises()
    api.listInstances.mockClear()
    const replace = vi.spyOn(router, 'replace')
    const push = vi.spyOn(router, 'push')
    await wrapper.get('[data-testid="clear-relation"]').trigger('click')
    await flushPromises()
    expect(replace).toHaveBeenCalledOnce()
    expect(push).not.toHaveBeenCalled()
    expect(fullPath(router)).toBe(COMPUTE)
    expect(api.listInstances.mock.calls.map(call => call[0])).toEqual([{ region: 'eu-west-1', page: 1, size: 20 }])
    expect(bannerText(wrapper).exists()).toBe(false)
    router.back(); await flushPromises()
    expect(fullPath(router)).toBe('/elsewhere')
  })
})
