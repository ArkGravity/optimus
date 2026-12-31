import { defineComponent, h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import List from '../Runs.vue'
import { choose, ListTable, listStubs, pending, permission, signedInPinia } from '../../components/__tests__/resource-list-contract'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { pageScrollKey, pageStateKey, type PageScroll } from '@/hooks/usePageState'
import type { PageState } from '@/stores/workspace'
import type { SyncRunSummary } from '@/types/assets'
vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string, args?: Record<string, unknown>) => args ? `${key}:${JSON.stringify(args)}` : key, te: (key: string) => key === 'error.43210' }) }))
vi.mock('@/hooks/usePermission', () => ({ usePermission: () => ({ has: () => permission.allowed }) }))
const datePicker = defineComponent({ emits: ['change'], setup(_, { emit }) { return () => h('button', { class: 'started-after', onClick: () => emit('change', { toDate: () => new Date('2026-07-15T12:34:56.000Z') }) }) } })
const row: SyncRunSummary = { id: 42, provider: 'gcp', cloud_account_id: 9, location_type: 'global', location: '', scope_revision: 3, region: '', resource_type: 'planning', started_at: '2026-07-15T12:00:00Z', finished_at: '2026-07-15T12:00:01.500Z', status: 'failed', state: 'failed', parent_run_id: null, items_seen: 0, items_softdeleted: 0, error: 'Asset collection failed', error_code: 50001, trigger: 'cron' }
describe('multi-cloud sync run inventory', () => {
  const mounted: VueWrapper[] = []
  beforeEach(() => { permission.allowed = true; vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() }))) })
  afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()); document.body.innerHTML = ''; vi.unstubAllGlobals() })
  function makeRouter(): Router {
    return createRouter({ history: createMemoryHistory(), routes: [{ path: '/assets/sync/runs', component: { template: '<div />' } }] })
  }
  function setup(load = vi.fn().mockResolvedValue({ items: [row], total: 200 }), options: { router?: Router; state?: PageState; scroll?: PageScroll } = {}) {
    const accountApi = { list: vi.fn().mockResolvedValue({ items: [{ id: 9, name: 'account-nine' }], total: 1 }) }
    const router = options.router ?? makeRouter()
    const wrapper = mount(List, { attachTo: document.body, global: { plugins: [signedInPinia(), router], provide: { assetsSyncApi: { listRuns: load }, assetsAccountApi: accountApi, ...(options.state ? { [pageStateKey as symbol]: options.state } : {}), ...(options.scroll ? { [pageScrollKey as symbol]: options.scroll } : {}) }, components: { AInput: Input, AInputNumber: InputNumber, ASelect: Select, APagination: Pagination }, stubs: { ...listStubs, 'a-date-picker': datePicker, 'a-tooltip': { props: ['title'], template: '<span class="tooltip" :data-title="title"><slot/></span>' } } } })
    mounted.push(wrapper); return { wrapper, load, accountApi, router }
  }
  it('renders provider, truthful global scope, deleted-account numeric fallback, statuses and fixed error codes', async () => {
    const { wrapper } = setup(vi.fn().mockResolvedValue({ items: (['running', 'success', 'failed', 'skipped'] as const).map((status, index) => ({ ...row, id: 42 + index, status, state: status })), total: 4 }))
    await flushPromises()
    expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['42', '43', '44', '45'])
    expect(wrapper.get('[data-column="provider"]').text()).toBe('GCP')
    for (const value of ['assets.filters.location.global', 'assets.sync.resource_types.planning', 'assets.sync.run_state.running', 'assets.sync.run_state.success', 'assets.sync.run_state.failed', 'assets.sync.run_state.skipped', '50001', '1.5s']) expect(wrapper.text()).toContain(value)
    expect(wrapper.get('[data-column="account"]').text()).toBe('9')
    expect(wrapper.get('.tooltip').attributes('data-title')).toBe(row.error)
    expect(wrapper.text()).not.toContain(row.error)
  })
  it('keeps the error column in view on wide tables', async () => {
    const { wrapper } = setup(); await flushPromises()
    const columns = wrapper.findComponent(ListTable).props('columns') as Array<{ key: string; fixed?: string }>
    expect(columns.at(-1)).toMatchObject({ key: 'error', fixed: 'right' })
  })
  it('prefers the localized error-code text in the tooltip and falls back to the stored message', async () => {
    const { wrapper } = setup(vi.fn().mockResolvedValue({ items: [{ ...row, error: 'cloud API returned an unexpected response', error_code: 43210 }, { ...row, id: 43 }], total: 2 }))
    await flushPromises()
    expect(wrapper.findAll('.tooltip').map(node => node.attributes('data-title'))).toEqual(['error.43210', row.error])
  })
  it('sends only supported sync provider/location/account/unit/status/time/paging filters', async () => {
    const { wrapper, load, accountApi } = setup(); await flushPromises()
    await choose(wrapper, 'provider', 'GCP'); await choose(wrapper, 'account', 'account-nine')
    expect(accountApi.list).toHaveBeenLastCalledWith({ provider: 'gcp', page: 1, size: 100 })
    await choose(wrapper, 'location-type', 'assets.filters.location.zone')
    await wrapper.get('input[data-testid="location"], [data-testid="location"] input').setValue('europe-west4-a')
    await choose(wrapper, 'resource-type', 'assets.sync.resource_types.subnet')
    await choose(wrapper, 'status', 'assets.sync.run_status.failed')
    await wrapper.get('.started-after').trigger('click'); await flushPromises()
    expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, provider: 'gcp', account_id: 9, location_type: 'zone', location: 'europe-west4-a', resource_type: 'subnet', status: 'failed', started_after: '2026-07-15T12:34:56.000Z' })
    await wrapper.get('.ant-pagination-item-3').trigger('click'); await flushPromises()
    expect(load.mock.lastCall?.[0]).toMatchObject({ page: 3 })
    await choose(wrapper, 'provider', 'AWS')
    expect(load.mock.lastCall?.[0]).toEqual({ page: 1, size: 20, provider: 'aws', resource_type: 'subnet', status: 'failed', started_after: '2026-07-15T12:34:56.000Z' })
  })
  it('uses numeric account input for resource-only permission and rejects rounded identifiers', async () => {
    permission.allowed = false
    const { wrapper, load, accountApi } = setup(); await flushPromises()
    expect(accountApi.list).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="account-id"] input, input[data-testid="account-id"]').setValue('9'); await flushPromises()
    expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, account_id: 9 })
    await wrapper.get('[data-testid="account-id"] input, input[data-testid="account-id"]').setValue('9007199254740993'); await flushPromises()
    expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20 })
  })
  it('handles the actual pagination size-change chain with exactly one page-one request', async () => {
    const { wrapper, load } = setup(); await flushPromises()
    await wrapper.get('.ant-pagination-item-3').trigger('click'); await flushPromises(); load.mockClear()
    await wrapper.get('.ant-pagination-options .ant-select-selector').trigger('mousedown'); await flushPromises()
    const option = [...document.body.querySelectorAll<HTMLElement>('.ant-select-item-option')].find(node => node.textContent?.includes('50'))
    expect(option).toBeDefined(); option!.click(); await flushPromises()
    expect(load).toHaveBeenCalledTimes(1)
    expect(load).toHaveBeenLastCalledWith({ page: 1, size: 50 })
  })
  it('discards obsolete failures, shows safe current errors, and handles unmount', async () => {
    const first = pending<{ items: SyncRunSummary[]; total: number }>(); const second = pending<{ items: SyncRunSummary[]; total: number }>()
    const { wrapper } = setup(vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)); await flushPromises()
    await choose(wrapper, 'provider', 'GCP')
    first.reject(new Error('obsolete secret')); await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.get('[data-loading]').attributes('data-loading')).toBe('true')
    second.reject(new Error('current secret')); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('network.error')
    expect(wrapper.text()).not.toContain('secret')
    const last = pending<{ items: SyncRunSummary[]; total: number }>(); const other = setup(vi.fn().mockReturnValue(last.promise)); other.wrapper.unmount(); mounted.pop(); last.reject(new Error('unmounted')); await flushPromises()
  })
  it('shows the derived state: an expired running run and a reaped run both read Interrupted', async () => {
    const beforeReaping = { ...row, id: 50, status: 'running' as const, state: 'interrupted' as const, finished_at: undefined, error: undefined, error_code: undefined }
    const afterReaping = { ...row, id: 51, status: 'failed' as const, state: 'interrupted' as const, error: 'Sync run interrupted', error_code: 43211 }
    const { wrapper } = setup(vi.fn().mockResolvedValue({ items: [beforeReaping, afterReaping], total: 2 }))
    await flushPromises()
    for (const id of ['50', '51']) expect(wrapper.get(`[data-row="${id}"] [data-column="status"]`).text()).toBe('assets.sync.run_state.interrupted')
    expect(wrapper.text()).not.toContain('assets.sync.run_status.')
    expect(enUS.assets.sync.run_state.interrupted).toBe('Interrupted')
  })
  describe('round_id from the URL', () => {
    function restored(): PageState { return { values: { 'sync-filters.filters': { status: 'failed' }, 'asset-filters.page': 3 }, scrollTop: 0, scrollLeft: 0 } }
    it('resets restored filters and page, shows a removable chip, and clearing it reloads without round_id', async () => {
      const router = makeRouter()
      await router.push('/assets/sync/runs?round_id=5'); await router.isReady()
      const { wrapper, load } = setup(undefined, { router, state: restored() })
      await flushPromises()
      expect(load).toHaveBeenCalledTimes(1)
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, round_id: 5 })
      expect(wrapper.get('[data-testid="round-chip"]').text()).toContain('assets.sync_rounds.round_chip:{"id":5}')
      expect(enUS.assets.sync_rounds.round_chip.replace('{id}', '5')).toBe('Round #5')
      await wrapper.get('[data-testid="round-chip-clear"]').trigger('click'); await flushPromises()
      expect(router.currentRoute.value.fullPath).toBe('/assets/sync/runs')
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20 })
      expect(wrapper.find('[data-testid="round-chip"]').exists()).toBe(false)
      router.back(); await flushPromises(); await new Promise(resolve => setTimeout(resolve, 0)); await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ round_id: '5' })
      expect(wrapper.find('[data-testid="round-chip"]').exists()).toBe(true)
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, round_id: 5 })
    })
    it('keeps the chip on reload and combines it with later filters', async () => {
      const router = makeRouter()
      await router.push('/assets/sync/runs?round_id=5'); await router.isReady()
      const { wrapper, load } = setup(undefined, { router })
      await flushPromises()
      expect(wrapper.find('[data-testid="round-chip"]').exists()).toBe(true)
      await choose(wrapper, 'status', 'assets.sync.run_status.failed')
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, status: 'failed', round_id: 5 })
    })
    it('passes an explicit round_id=0 through on load, reload and clear', async () => {
      const router = makeRouter()
      await router.push('/assets/sync/runs?round_id=0'); await router.isReady()
      const { wrapper, load } = setup(undefined, { router, state: restored() })
      await flushPromises()
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, round_id: 0 })
      expect(wrapper.get('[data-testid="round-chip"]').text()).toContain('assets.sync_rounds.round_chip:{"id":0}')
      await choose(wrapper, 'status', 'assets.sync.run_status.failed')
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, status: 'failed', round_id: 0 })
      await wrapper.get('[data-testid="round-chip-clear"]').trigger('click'); await flushPromises()
      expect(router.currentRoute.value.fullPath).toBe('/assets/sync/runs')
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, status: 'failed' })
    })
    it('ignores a malformed round_id and keeps restored filters', async () => {
      const router = makeRouter()
      await router.push('/assets/sync/runs?round_id=abc'); await router.isReady()
      const { wrapper, load } = setup(undefined, { router, state: restored() })
      await flushPromises()
      expect(wrapper.find('[data-testid="round-chip"]').exists()).toBe(false)
      expect(load).toHaveBeenLastCalledWith({ page: 3, size: 20, status: 'failed' })
    })
  })

  describe('focus_run from the URL', () => {
    type Page = { items: SyncRunSummary[]; total: number; as_of: string; page: number; focused?: boolean }
    const children = (ids: number[]) => ids.map(id => ({ ...row, id, parent_run_id: 990 }))
    const focused = (ids: number[], page = 2): Page => ({ items: children(ids), total: 60, as_of: '2026-07-15T12:00:00Z', page, focused: true })
    let scrolled: Element[] = []
    beforeEach(() => {
      scrolled = []
      Element.prototype.scrollIntoView = vi.fn(function (this: Element) { scrolled.push(this) })
    })
    afterEach(() => { delete (Element.prototype as Partial<Element>).scrollIntoView })
    async function open(query: string, load: ReturnType<typeof vi.fn>, state?: PageState, scroll?: PageScroll) {
      const router = makeRouter()
      await router.push(`/assets/sync/runs?${query}`); await router.isReady()
      const result = setup(load, { router, state, scroll })
      await flushPromises()
      return result
    }
    function activePage(wrapper: VueWrapper) { return wrapper.get('.ant-pagination-item-active').text() }
    it('sends round and focus, moves to the returned page, then highlights and scrolls to the run', async () => {
      const { wrapper, load } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([989, 991, 993])))
      expect(load).toHaveBeenCalledTimes(1)
      expect(load).toHaveBeenLastCalledWith({ size: 20, round_id: 990, focus_run: 991 })
      expect(activePage(wrapper)).toBe('2')
      const highlighted = wrapper.findAll('[data-testid="focused-run"]')
      expect(highlighted).toHaveLength(1)
      const target = wrapper.get('[data-testid="focused-run"]')
      expect(target.attributes('data-row')).toBe('991')
      expect(target.text()).toContain('assets.sync_runs.focused')
      expect(enUS.assets.sync_runs.focused).toBe('Linked run')
      expect(zhCN.assets.sync_runs.focused).toBe('关联的运行记录')
      expect(scrolled).toEqual([target.element])
    })
    it('claims the page scroll before scrolling to the run, so restoration cannot undo it', async () => {
      const order: string[] = []
      Element.prototype.scrollIntoView = vi.fn(() => { order.push('scroll') })
      const claim = vi.fn(() => { order.push('claim') })
      await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([989, 991, 993])), undefined, { claim })
      expect(order).toEqual(['claim', 'scroll'])
    })
    it('shows the unavailable notice on page 1 when the run is not focused', async () => {
      const { wrapper } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue({ items: children([989]), total: 1, as_of: '2026-07-15T12:00:00Z', page: 1, focused: false }))
      expect(activePage(wrapper)).toBe('1')
      expect(wrapper.find('[data-testid="focused-run"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="focus-unavailable"]').text()).toBe('assets.changes.run_pruned')
      expect(enUS.assets.changes.run_pruned).toBe('This run is not available')
      expect(zhCN.assets.changes.run_pruned).toBe('该运行记录不可用')
      expect(scrolled).toEqual([])
    })
    it('drops focus_run on a round chip change', async () => {
      const { wrapper, load, router } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([991])))
      await wrapper.get('[data-testid="round-chip-clear"]').trigger('click'); await flushPromises()
      expect(router.currentRoute.value.query).toEqual({})
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20 })
      expect(wrapper.find('[data-testid="focused-run"]').exists()).toBe(false)
    })
    it('drops focus_run by replacement on a filter change', async () => {
      const { wrapper, load, router } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([991])))
      const replace = vi.spyOn(router, 'replace')
      await choose(wrapper, 'status', 'assets.sync.run_status.failed'); await flushPromises()
      expect(replace).toHaveBeenCalled()
      expect(router.currentRoute.value.query).toEqual({ round_id: '990' })
      expect(load).toHaveBeenCalledTimes(2)
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, status: 'failed', round_id: 990 })
      expect(wrapper.find('[data-testid="focused-run"]').exists()).toBe(false)
    })
    it('drops focus_run by replacement on a page change', async () => {
      const { wrapper, load, router } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([991])))
      const replace = vi.spyOn(router, 'replace')
      await wrapper.get('.ant-pagination-item-3').trigger('click'); await flushPromises()
      expect(replace).toHaveBeenCalled()
      expect(router.currentRoute.value.query).toEqual({ round_id: '990' })
      expect(load).toHaveBeenCalledTimes(2)
      expect(load).toHaveBeenLastCalledWith({ page: 3, size: 20, round_id: 990 })
      expect(wrapper.find('[data-testid="focused-run"]').exists()).toBe(false)
    })
    it('drops focus_run by replacement on a size change', async () => {
      const { wrapper, load, router } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([991])))
      const replace = vi.spyOn(router, 'replace')
      await wrapper.get('.ant-pagination-options .ant-select-selector').trigger('mousedown'); await flushPromises()
      const option = [...document.body.querySelectorAll<HTMLElement>('.ant-select-item-option')].find(node => node.textContent?.includes('50'))
      option!.click(); await flushPromises()
      expect(replace).toHaveBeenCalled()
      expect(router.currentRoute.value.query).toEqual({ round_id: '990' })
      expect(load).toHaveBeenCalledTimes(2)
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 50, round_id: 990 })
    })
    it('ignores a late focused response that arrives after focus_run was cleared', async () => {
      const late = pending<Page>()
      const { wrapper, router } = await open('round_id=990&focus_run=991', vi.fn().mockReturnValueOnce(late.promise).mockResolvedValue({ items: children([989, 991]), total: 60, as_of: '2026-07-15T12:00:00Z', page: 1 }))
      await choose(wrapper, 'status', 'assets.sync.run_status.failed'); await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ round_id: '990' })
      late.resolve(focused([991], 2)); await flushPromises()
      expect(activePage(wrapper)).toBe('1')
      expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['989', '991'])
      expect(wrapper.find('[data-testid="focused-run"]').exists()).toBe(false)
      expect(scrolled).toEqual([])
    })
    it('reloads and highlights a different child of the same round on Back', async () => {
      const load = vi.fn().mockImplementation((params: { focus_run?: number }) => Promise.resolve(params.focus_run === 995 ? focused([993, 995], 1) : focused([991])))
      const router = makeRouter()
      await router.push('/assets/sync/runs?round_id=990&focus_run=995'); await router.push('/assets/sync/runs?round_id=990&focus_run=991'); await router.isReady()
      const { wrapper } = setup(load, { router })
      await flushPromises()
      expect(wrapper.get('[data-testid="focused-run"]').attributes('data-row')).toBe('991')
      router.back(); await flushPromises(); await new Promise(resolve => setTimeout(resolve, 0)); await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ round_id: '990', focus_run: '995' })
      expect(load).toHaveBeenCalledTimes(2)
      expect(load).toHaveBeenLastCalledWith({ size: 20, round_id: 990, focus_run: 995 })
      expect(activePage(wrapper)).toBe('1')
      expect(wrapper.get('[data-testid="focused-run"]').attributes('data-row')).toBe('995')
    })
    it('never retains focus_run in the sync-filters page state', async () => {
      const state: PageState = { values: { 'sync-filters.filters': { status: 'failed' } }, scrollTop: 0, scrollLeft: 0 }
      const { wrapper } = await open('round_id=990&focus_run=991', vi.fn().mockResolvedValue(focused([991])), state)
      expect(state.values['sync-filters.filters']).toEqual({})
      await choose(wrapper, 'resource-type', 'assets.sync.resource_types.subnet'); await flushPromises()
      expect(state.values['sync-filters.filters']).toEqual({ resource_type: 'subnet' })
      expect(JSON.stringify(state.values)).not.toContain('focus')
    })
    it('never sends a malformed focus_run', async () => {
      const { load } = await open('round_id=990&focus_run=abc', vi.fn().mockResolvedValue(focused([991], 1)))
      expect(load).toHaveBeenLastCalledWith({ page: 1, size: 20, round_id: 990 })
    })
  })
})
