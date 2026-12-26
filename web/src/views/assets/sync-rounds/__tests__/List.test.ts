import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, InputNumber, Pagination, Select } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { useAuthStore } from '@/stores/auth'
import { BizError } from '@/utils/http-error'
import type { SyncRound, SyncRoundDetail, SyncRoundUnit } from '@/types/assets'
import { choose, ListTable, listStubs, pending } from '../../components/__tests__/resource-list-contract'
import List from '../List.vue'
import RoundDrawer from '../RoundDrawer.vue'

vi.mock('@/hooks/useI18n', () => ({
  useI18n: () => ({
    t: (key: string, args?: Record<string, unknown>) => args ? `${key}:${JSON.stringify(args)}` : key,
    te: () => false,
  }),
}))

const roundsPath = '/assets/sync/rounds'

function round(extra: Partial<SyncRound> = {}): SyncRound {
  return {
    round_id: 7, cloud_account_id: 9, cloud_account_name: 'account-nine', provider: 'gcp', scope_revision: 3, current_revision: 3,
    trigger: 'cron', started_at: '2026-12-24T10:00:00Z', finished_at: '2026-12-24T10:05:00Z',
    planning: { status: 'success', finished_at: '2026-12-24T10:00:01Z', error_code: null },
    state: 'partial', close_reason: 'stopped_identity', planned: 3, succeeded: 1, empty: 0, failed: 0, running: 0, interrupted: 0, pending: 0, omitted: 2,
    coverage: 1 / 3, ...extra,
  }
}
function unit(extra: Partial<SyncRoundUnit> = {}): SyncRoundUnit {
  return { identity: 'instance/zone/europe-west4-a', region: 'europe-west4', zone: 'europe-west4-a', state: 'ok', run_id: 71, started_at: '2026-12-24T10:00:02Z', finished_at: '2026-12-24T10:00:04Z', items_seen: 4, error_code: null, ...extra }
}
function detail(extra: Partial<SyncRoundDetail> = {}): SyncRoundDetail {
  return {
    ...round(), as_of: '2026-12-24T11:00:00Z', unplanned_runs: [],
    units: [unit(), unit({ identity: 'network/global/', region: '', zone: '', state: 'omitted', run_id: null, started_at: null, finished_at: null, items_seen: null })],
    ...extra,
  }
}

const drawerStub = {
  props: ['open', 'title'], emits: ['close'],
  template: '<div v-if="open" data-testid="drawer"><button data-testid="drawer-close" @click="$emit(\'close\')" /><slot name="extra" /><slot /></div>',
}

const mounted: VueWrapper[] = []
beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

interface Options {
  query?: Record<string, string>
  listRounds?: ReturnType<typeof vi.fn>
  getRound?: ReturnType<typeof vi.fn>
  permissions?: string[]
}

async function setup(options: Options = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(options.permissions ?? ['assets:sync:read', 'assets:resource:read', 'assets:account:read'])
  const listRounds = options.listRounds ?? vi.fn().mockResolvedValue({ as_of: '2026-12-24T11:00:00Z', items: [round()], total: 1 })
  const getRound = options.getRound ?? vi.fn().mockResolvedValue(detail())
  const accountApi = { list: vi.fn().mockResolvedValue({ items: [{ id: 9, name: 'account-nine' }], total: 1 }) }
  const router: Router = createRouter({ history: createMemoryHistory(), routes: [
    { path: roundsPath, component: { template: '<div />' } },
    { path: '/assets/sync/runs', component: { template: '<div />' } },
  ] })
  await router.push({ path: roundsPath, query: options.query ?? {} })
  await router.isReady()
  const wrapper = mount(List, { attachTo: document.body, global: {
    plugins: [pinia, router],
    provide: { assetsSyncApi: { listRounds, getRound }, assetsAccountApi: accountApi },
    components: { AInputNumber: InputNumber, ASelect: Select, APagination: Pagination, AButton: Button, ACheckbox: Checkbox },
    stubs: {
      ...listStubs,
      'a-alert': { props: ['message'], template: '<div><p role="alert">{{ message }}</p><slot name="action" /></div>' },
      'a-drawer': drawerStub,
      'a-spin': { template: '<div><slot /></div>' },
      'a-descriptions': { template: '<dl><slot /></dl>' },
      'a-descriptions-item': { props: ['label'], template: '<div :data-label="label"><slot /></div>' },
      'a-tooltip': { props: ['title'], template: '<span class="tooltip" :data-title="title"><slot/></span>' },
    },
  } })
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, router, listRounds, getRound, accountApi }
}

describe('sync rounds list', () => {
  it('renders coverage and the derived state tag, and the legacy state reads "Recorded before rounds"', async () => {
    const { wrapper, listRounds } = await setup({ listRounds: vi.fn().mockResolvedValue({ as_of: '2026-12-24T11:00:00Z', items: [
      round(),
      round({ round_id: 6, state: 'legacy', close_reason: null, planned: 0, succeeded: 0, omitted: 0, coverage: null }),
    ], total: 2 }) })
    expect(listRounds).toHaveBeenLastCalledWith({ page: 1, size: 20 })
    const partial = wrapper.get('[data-row="7"]')
    expect(partial.get('[data-column="coverage"]').text()).toContain('1/3')
    expect(partial.get('[data-column="coverage"]').text()).toContain('33%')
    expect(partial.get('[data-column="state"]').text()).toBe('assets.sync_rounds.state.partial')
    expect(partial.get('[data-column="account"]').text()).toBe('account-nine')
    const legacy = wrapper.get('[data-row="6"]')
    expect(legacy.get('[data-column="state"]').text()).toBe('assets.sync_rounds.state.legacy')
    expect(legacy.get('[data-column="coverage"]').text()).toBe('—')
    expect(enUS.assets.sync_rounds.state.legacy).toBe('Recorded before rounds')
    expect(zhCN.assets.sync_rounds.state.legacy).toBeTruthy()
  })

  it('writes filters, page and size to the URL, sends them to the API, and Back restores them', async () => {
    const { wrapper, router, listRounds, accountApi } = await setup()
    await choose(wrapper, 'rounds-provider', 'GCP')
    expect(router.currentRoute.value.query).toEqual({ provider: 'gcp' })
    expect(accountApi.list).toHaveBeenLastCalledWith({ provider: 'gcp', page: 1, size: 100 })
    await choose(wrapper, 'rounds-account', 'account-nine')
    await choose(wrapper, 'rounds-state', 'assets.sync_rounds.state.partial')
    await wrapper.get('input[data-testid="rounds-latest"], [data-testid="rounds-latest"] input').setValue(true)
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ provider: 'gcp', account_id: '9', state: 'partial', latest: 'true' })
    expect(listRounds).toHaveBeenLastCalledWith({ provider: 'gcp', account_id: 9, state: 'partial', latest: true, page: 1, size: 20 })
    listRounds.mockResolvedValue({ as_of: '2026-12-24T11:00:00Z', items: [round()], total: 200 })
    await router.push({ path: roundsPath, query: { ...router.currentRoute.value.query, page: '3', size: '50' } })
    await flushPromises()
    expect(listRounds).toHaveBeenLastCalledWith({ provider: 'gcp', account_id: 9, state: 'partial', latest: true, page: 3, size: 50 })
    await choose(wrapper, 'rounds-state', 'assets.sync_rounds.state.complete')
    expect(router.currentRoute.value.query).toEqual({ provider: 'gcp', account_id: '9', state: 'complete', latest: 'true', size: '50' })
    router.back(); await flushPromises(); await new Promise(resolve => setTimeout(resolve, 0)); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ provider: 'gcp', account_id: '9', state: 'partial', latest: 'true', page: '3', size: '50' })
    expect(listRounds).toHaveBeenLastCalledWith({ provider: 'gcp', account_id: 9, state: 'partial', latest: true, page: 3, size: 50 })
    await wrapper.get('[data-testid="rounds-reset"]').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ size: '50' })
  })

  it('ignores malformed URL values', async () => {
    const { listRounds } = await setup({ query: { provider: 'azure', state: 'bogus', account_id: '1.5', latest: 'yes', page: '0', size: '999', round: 'x' } })
    expect(listRounds).toHaveBeenLastCalledWith({ page: 1, size: 20 })
  })

  it('uses a numeric account input without account read and sends no account request', async () => {
    const { wrapper, router, accountApi } = await setup({ permissions: ['assets:sync:read', 'assets:resource:read'] })
    expect(wrapper.find('[data-testid="rounds-account"]').exists()).toBe(false)
    await wrapper.get('[data-testid="rounds-account-id"] input, input[data-testid="rounds-account-id"]').setValue('9'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ account_id: '9' })
    expect(accountApi.list).not.toHaveBeenCalled()
  })

  it('replaces, not pushes, the history entry while the account id is typed', async () => {
    const { wrapper, router } = await setup({ permissions: ['assets:sync:read', 'assets:resource:read'] })
    const push = vi.spyOn(router, 'push')
    const replace = vi.spyOn(router, 'replace')
    const input = wrapper.get('[data-testid="rounds-account-id"] input, input[data-testid="rounds-account-id"]')
    await input.setValue('9'); await flushPromises()
    await input.setValue('91'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ account_id: '91' })
    expect(replace).toHaveBeenCalledTimes(2)
    expect(push).not.toHaveBeenCalled()
  })

  it('clamps the page to the last valid page when the total shrinks, replacing the entry', async () => {
    const listRounds = vi.fn().mockImplementation((params: { page: number }) => Promise.resolve(
      params.page > 2 ? { as_of: 'a', items: [], total: 30 } : { as_of: 'a', items: [round()], total: 30 },
    ))
    const { router } = await setup({ listRounds })
    await router.push({ path: roundsPath, query: { page: '5' } }); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ page: '2' })
    expect(listRounds).toHaveBeenLastCalledWith({ page: 2, size: 20 })
    // The clamp replaced page 5, so Back returns to the first page.
    router.back(); await flushPromises(); await new Promise(resolve => setTimeout(resolve, 0)); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('opens the drawer from round=7, closing removes it from the URL', async () => {
    const { wrapper, router, getRound } = await setup({ query: { provider: 'gcp', round: '7' } })
    expect(getRound).toHaveBeenCalledWith(7)
    expect(wrapper.find('[data-testid="drawer"]').exists()).toBe(true)
    await wrapper.get('[data-testid="drawer-close"]').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ provider: 'gcp' })
    expect(wrapper.find('[data-testid="drawer"]').exists()).toBe(false)
    await wrapper.get('[data-testid="round-open-7"]').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ provider: 'gcp', round: '7' })
    expect(wrapper.find('[data-testid="drawer"]').exists()).toBe(true)
  })

  it('keeps the round reachable: the round number opens the drawer and the actions column stays in view', async () => {
    const { wrapper, router } = await setup()
    const columns = wrapper.findComponent(ListTable).props('columns') as Array<{ key: string; fixed?: string }>
    expect(columns.at(-1)).toMatchObject({ key: 'actions', fixed: 'right' })
    const link = wrapper.get('[data-testid="round-link-7"]')
    expect(link.text()).toBe('#7')
    await link.trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ round: '7' })
    expect(wrapper.find('[data-testid="drawer"]').exists()).toBe(true)
  })

  it('drops late list responses of an older generation', async () => {
    const first = pending<{ as_of: string; items: SyncRound[]; total: number }>()
    const second = pending<{ as_of: string; items: SyncRound[]; total: number }>()
    const { wrapper } = await setup({ listRounds: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    await choose(wrapper, 'rounds-provider', 'AWS')
    second.resolve({ as_of: 'b', items: [round({ round_id: 8, provider: 'aws' })], total: 1 }); await flushPromises()
    first.resolve({ as_of: 'a', items: [round({ round_id: 1 })], total: 1 }); await flushPromises()
    expect(wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))).toEqual(['8'])
  })

  it('shows a safe error with a retry for a failed list', async () => {
    const listRounds = vi.fn().mockRejectedValueOnce(new Error('secret detail')).mockResolvedValue({ as_of: 'a', items: [round()], total: 1 })
    const { wrapper } = await setup({ listRounds })
    expect(wrapper.get('[role="alert"]').text()).toBe('network.error')
    expect(wrapper.text()).not.toContain('secret')
    await wrapper.get('[data-testid="rounds-retry"]').trigger('click'); await flushPromises()
    expect(wrapper.find('[data-row="7"]').exists()).toBe(true)
  })
})

describe('round drawer', () => {
  it('drops a late drawer response of an older round', async () => {
    const first = pending<SyncRoundDetail>()
    const second = pending<SyncRoundDetail>()
    const getRound = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const { wrapper, router } = await setup({ query: { round: '7' }, getRound })
    await router.push({ path: roundsPath, query: { round: '8' } }); await flushPromises()
    expect(getRound).toHaveBeenLastCalledWith(8)
    second.resolve(detail({ round_id: 8, cloud_account_name: 'account-eight' })); await flushPromises()
    first.resolve(detail({ round_id: 7, cloud_account_name: 'account-seven' })); await flushPromises()
    const drawer = wrapper.getComponent(RoundDrawer)
    expect(drawer.text()).toContain('account-eight')
    expect(drawer.text()).not.toContain('account-seven')
  })

  it('explains omitted units by the close reason and pending units as not yet run', async () => {
    const { wrapper } = await setup({ query: { round: '7' } })
    let drawer = wrapper.getComponent(RoundDrawer)
    expect(drawer.get('[data-row="instance/zone/europe-west4-a"] [data-column="state"]').text()).toBe('assets.sync_rounds.unit_state.ok')
    const omitted = drawer.get('[data-row="network/global/"]')
    expect(omitted.get('[data-column="state"]').text()).toBe('assets.sync_rounds.unit_state.omitted')
    expect(omitted.get('[data-column="note"]').text()).toBe('assets.sync_rounds.unit_note.omitted.stopped_identity')

    const expired = await setup({ query: { round: '9' }, getRound: vi.fn().mockResolvedValue(detail({ round_id: 9, close_reason: 'expired' })) })
    drawer = expired.wrapper.getComponent(RoundDrawer)
    expect(drawer.get('[data-row="network/global/"] [data-column="note"]').text()).toBe('assets.sync_rounds.unit_note.omitted.expired')

    const running = await setup({ query: { round: '10' }, getRound: vi.fn().mockResolvedValue(detail({
      round_id: 10, state: 'running', close_reason: null, finished_at: null,
      units: [unit({ state: 'running', finished_at: null, items_seen: null }), unit({ identity: 'network/global/', state: 'pending', run_id: null, started_at: null, finished_at: null, items_seen: null })],
    })) })
    drawer = running.wrapper.getComponent(RoundDrawer)
    expect(drawer.get('[data-row="network/global/"] [data-column="state"]').text()).toBe('assets.sync_rounds.unit_state.pending')
    expect(drawer.get('[data-row="network/global/"] [data-column="note"]').text()).toBe('assets.sync_rounds.unit_note.pending')
    expect(drawer.get('[data-row="instance/zone/europe-west4-a"] [data-column="note"]').text()).toBe('')
  })

  it('links "View runs" to the runs section filtered by the round', async () => {
    const { wrapper } = await setup({ query: { round: '7' } })
    const link = wrapper.get('[data-testid="round-view-runs"]')
    expect(JSON.parse(link.attributes('data-to')!)).toEqual({ path: '/assets/sync/runs', query: { round_id: '7' } })
  })

  it('shows a not-found state without a retry for a round that is not visible', async () => {
    const getRound = vi.fn().mockRejectedValue(new BizError(40401, 'sync round not found', 'common.not_found'))
    const { wrapper } = await setup({ query: { round: '7' }, getRound })
    const drawer = wrapper.getComponent(RoundDrawer)
    expect(drawer.get('[data-testid="round-not-found"]').text()).toContain('assets.sync_rounds.not_found')
    expect(drawer.find('[data-testid="round-retry"]').exists()).toBe(false)
    expect(drawer.find('[data-testid="round-error"]').exists()).toBe(false)
    expect(enUS.assets.sync_rounds.not_found).toBeTruthy()
    expect(zhCN.assets.sync_rounds.not_found).toBeTruthy()
  })

  it('shows a safe error with a retry for a failed detail', async () => {
    const getRound = vi.fn().mockRejectedValueOnce(new Error('secret')).mockResolvedValue(detail())
    const { wrapper } = await setup({ query: { round: '7' }, getRound })
    const drawer = wrapper.getComponent(RoundDrawer)
    expect(drawer.get('[data-testid="round-error"]').text()).toContain('network.error')
    await drawer.get('[data-testid="round-retry"]').trigger('click'); await flushPromises()
    expect(getRound).toHaveBeenCalledTimes(2)
    expect(wrapper.getComponent(RoundDrawer).find('[data-testid="round-error"]').exists()).toBe(false)
  })
})
