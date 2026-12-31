/* eslint-disable vue/one-component-per-file */
import { defineComponent, h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import en from '@/locales/en-US.json'
import zh from '@/locales/zh-CN.json'
import { useAssetFilters } from '@/hooks/use-asset-filters'
import { useAuthStore } from '@/stores/auth'
import { useWorkspaceStore } from '@/stores/workspace'
import WorkspaceView from '@/components/layout/WorkspaceView.vue'
import type { MeUser } from '@/types/api'
import type { ListResponse } from '@/types/assets'
import { accountIdentity, readOverviewProvider, scalarFact, useListData, useResourceList, withoutOverviewProvider } from './use-asset-list'
import { detailSections } from './detail-fields'
import { firewall, instance } from './__tests__/fixtures'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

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
  async function open(href: string, options: { codes?: string[]; restored?: Record<string, unknown>; load?: ReturnType<typeof vi.fn>; accounts?: ReturnType<typeof vi.fn>; runs?: ReturnType<typeof vi.fn> } = {}) {
    const pinia = createPinia()
    const auth = signIn(pinia, 1, options.codes ?? readCodes)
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
})
