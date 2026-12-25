/* eslint-disable vue/one-component-per-file */
import { defineComponent, h, type PropType } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/date-time'
import type { HealthItem, HealthResponse, PlanningItem } from '@/types/assets'
import { choose, listStubs, pending } from '../../components/__tests__/resource-list-contract'
import List from '../List.vue'

vi.mock('@/hooks/useI18n', () => ({
  useI18n: () => ({
    t: (key: string, args?: Record<string, unknown>) => args ? `${key}:${JSON.stringify(args)}` : key,
    te: () => false,
  }),
}))

const syncPath = '/assets/inventory/sync-runs'

function unit(extra: Partial<HealthItem> = {}): HealthItem {
  return {
    cloud_account_id: 7, cloud_account_name: 'account-seven', provider: 'gcp', scope_revision: 3,
    resource_type: 'instance', location_type: 'zone', location: 'europe-west4-a', region: 'europe-west4', state: 'ok',
    last_attempt: { run_id: 11, started_at: '2026-12-24T10:00:00Z', finished_at: '2026-12-24T10:00:02Z', status: 'success', error_code: null },
    last_success: { run_id: 11, finished_at: '2026-12-24T10:00:02Z', items_seen: 4, items_softdeleted: 0 },
    ...extra,
  }
}
function planning(extra: Partial<PlanningItem> = {}): PlanningItem {
  return {
    cloud_account_id: 7, cloud_account_name: 'account-seven', provider: 'gcp', scope_revision: 3, run_id: 10,
    started_at: '2026-12-24T09:59:00Z', finished_at: '2026-12-24T09:59:01Z', status: 'success', state: 'planned', error_code: null,
    ...extra,
  }
}

// A table stub that renders the configured empty text, like a-table does.
const HealthTable = defineComponent({
  props: {
    dataSource: { type: Array as PropType<Array<Record<string, unknown>>>, default: () => [] },
    columns: { type: Array as PropType<Array<{ key: string; dataIndex?: string }>>, default: () => [] },
    rowKey: { type: String, default: 'id' }, loading: Boolean,
    locale: { type: Object as PropType<{ emptyText?: string }>, default: () => ({}) },
  },
  setup(props, { slots }) {
    return () => h('div', { 'data-loading': String(props.loading) }, props.dataSource.length === 0
      ? [h('p', { 'data-testid': 'table-empty' }, props.locale.emptyText ?? '')]
      : props.dataSource.map(record => h('section', { 'data-row': String(record[props.rowKey]) }, props.columns.map(column => h('div', { 'data-column': column.key }, slots.bodyCell?.({ column, record }) ?? String(record[column.dataIndex!] ?? ''))))))
  },
})
const Segmented = defineComponent({
  props: { value: { type: String, default: '' }, options: { type: Array as PropType<Array<{ value: string; label: string }>>, default: () => [] } },
  emits: ['change', 'update:value'],
  setup(props, { emit }) {
    return () => h('div', { 'data-testid': 'sync-view' }, props.options.map(option => h('button', { 'data-view': option.value, 'aria-pressed': String(option.value === props.value), onClick: () => emit('change', option.value) }, option.label)))
  },
})

const mounted: VueWrapper[] = []
beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

async function setup(options: { query?: Record<string, string>; health?: ReturnType<typeof vi.fn>; permissions?: string[]; accountList?: ReturnType<typeof vi.fn> } = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setPermissions(options.permissions ?? ['assets:sync:read', 'assets:resource:read', 'assets:account:read'])
  const health = options.health ?? vi.fn().mockResolvedValue({ items: [unit()], total: 1, planning: [planning()] } satisfies HealthResponse)
  const listRuns = vi.fn().mockResolvedValue({ items: [], total: 0 })
  const accountApi = { list: options.accountList ?? vi.fn().mockResolvedValue({ items: [{ id: 7, name: 'account-seven' }], total: 1 }) }
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: syncPath, component: { template: '<div />' } }] })
  await router.push({ path: syncPath, query: options.query ?? { view: 'health' } })
  await router.isReady()
  const wrapper = mount(List, { attachTo: document.body, global: {
    plugins: [pinia, router],
    provide: { assetsSyncApi: { listRuns, getSyncHealth: health }, assetsAccountApi: accountApi },
    components: { AInput: Input, AInputNumber: InputNumber, ASelect: Select, APagination: Pagination, AButton: Button },
    stubs: { ...listStubs, 'a-alert': { props: ['message'], template: '<div><p role="alert">{{ message }}</p><slot name="action" /></div>' }, 'a-table': HealthTable, 'a-segmented': Segmented, 'a-date-picker': true, 'a-tooltip': { props: ['title'], template: '<span class="tooltip" :data-title="title"><slot/></span>' } },
  } })
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, router, health, listRuns, accountApi, auth }
}

describe('sync health view', () => {
  it('renders the health table for ?view=health without requesting runs', async () => {
    const { wrapper, health, listRuns } = await setup()
    expect(health).toHaveBeenLastCalledWith({ page: 1, size: 20 })
    expect(listRuns).not.toHaveBeenCalled()
    expect(wrapper.get('[data-view="health"]').attributes('aria-pressed')).toBe('true')
    const row = wrapper.get('[data-row]')
    expect(row.get('[data-column="account"]').text()).toBe('account-seven')
    expect(row.get('[data-column="provider"]').text()).toBe('GCP')
    expect(row.get('[data-column="resource_type"]').text()).toBe('assets.sync.resource_types.instance')
    expect(row.get('[data-column="state"]').text()).toBe('assets.sync_health.state.ok')
    expect(row.get('[data-column="items_seen"]').text()).toBe('4')
    expect(wrapper.find('[data-testid="planning-banner"]').exists()).toBe(false)
  })

  it('reads filters from the URL and writes account, provider, resource type and state back to it', async () => {
    const { wrapper, router, health } = await setup({ query: { view: 'health', account_id: '7', state: 'bogus', resource_type: 'planning' } })
    expect(health).toHaveBeenLastCalledWith({ account_id: 7, page: 1, size: 20 })
    await choose(wrapper, 'health-provider', 'GCP')
    expect(router.currentRoute.value.query).toEqual({ view: 'health', provider: 'gcp' })
    await choose(wrapper, 'health-account', 'account-seven')
    await choose(wrapper, 'health-resource-type', 'assets.sync.resource_types.subnet')
    await choose(wrapper, 'health-state', 'assets.sync_health.state.failed')
    expect(router.currentRoute.value.query).toEqual({ view: 'health', provider: 'gcp', account_id: '7', resource_type: 'subnet', state: 'failed' })
    expect(health).toHaveBeenLastCalledWith({ provider: 'gcp', account_id: 7, resource_type: 'subnet', state: 'failed', page: 1, size: 20 })
    const options = await openOptions(wrapper, 'health-resource-type')
    expect(options).not.toContain('assets.sync.resource_types.planning')
    await wrapper.get('[data-testid="health-reset"]').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ view: 'health' })
  })

  it('pages through units and keeps the page in the URL', async () => {
    const { wrapper, router, health } = await setup({ health: vi.fn().mockResolvedValue({ items: [unit()], total: 200, planning: [] }) })
    await wrapper.get('.ant-pagination-item-3').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ view: 'health', page: '3' })
    expect(health).toHaveBeenLastCalledWith({ page: 3, size: 20 })
  })

  it('shows failed or interrupted planning as account banners and the matching-units empty state', async () => {
    const health = vi.fn().mockResolvedValue({ items: [], total: 0, planning: [
      planning({ status: 'failed', state: 'failed', error_code: 43202, finished_at: '2026-12-24T09:59:05Z' }),
      planning({ cloud_account_id: 8, cloud_account_name: 'account-eight', status: 'running', state: 'interrupted', finished_at: null }),
      planning({ cloud_account_id: 9, cloud_account_name: 'account-nine' }),
    ] })
    const { wrapper } = await setup({ health })
    const banners = wrapper.findAll('[data-testid="planning-banner"]')
    expect(banners).toHaveLength(2)
    expect(banners[0]!.text()).toContain('account-seven')
    expect(banners[0]!.text()).toContain('assets.sync_health.planning_failed')
    expect(banners[0]!.text()).toContain('43202')
    expect(banners[1]!.text()).toContain('account-eight')
    expect(banners[1]!.text()).toContain('assets.sync_health.planning_failed')
    expect(wrapper.text()).not.toContain('account-nine')
    expect(wrapper.get('[data-testid="table-empty"]').text()).toBe('assets.sync_health.empty_units')
  })

  it('uses the no-records empty state only when both units and planning are empty', async () => {
    const { wrapper } = await setup({ health: vi.fn().mockResolvedValue({ items: [], total: 0, planning: [] }) })
    expect(wrapper.get('[data-testid="table-empty"]').text()).toBe('assets.sync_health.empty_records')
  })

  it('drops a stale response after a filter change and shows only safe errors', async () => {
    const first = pending<HealthResponse>(); const second = pending<HealthResponse>()
    const { wrapper } = await setup({ health: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    await choose(wrapper, 'health-provider', 'GCP')
    first.resolve({ items: [unit({ cloud_account_name: 'stale-account' })], total: 1, planning: [] }); await flushPromises()
    expect(wrapper.text()).not.toContain('stale-account')
    second.reject(new Error('secret detail')); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('network.error')
    expect(wrapper.text()).not.toContain('secret')
  })

  it('switches between runs and health through the URL', async () => {
    const { wrapper, router, listRuns, health } = await setup({ query: {} })
    expect(listRuns).toHaveBeenCalled()
    expect(health).not.toHaveBeenCalled()
    await wrapper.get('[data-view="health"]').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ view: 'health' })
    expect(health).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-view="runs"]').trigger('click'); await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('shows a failed load with a retry instead of an empty state, and the empty text only after a successful load', async () => {
    const health = vi.fn()
      .mockResolvedValueOnce({ items: [unit()], total: 1, planning: [] })
      .mockRejectedValueOnce(new Error('timeout'))
      .mockResolvedValueOnce({ items: [], total: 0, planning: [] })
    const { wrapper } = await setup({ health })
    expect(wrapper.find('[data-row]').exists()).toBe(true)
    await choose(wrapper, 'health-provider', 'GCP')
    expect(wrapper.get('[data-testid="health-error"]').text()).toContain('network.error')
    expect(wrapper.find('[data-testid="table-empty"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('assets.sync_health.empty_records')
    expect(wrapper.text()).not.toContain('account-seven')
    await wrapper.get('[data-testid="health-retry"]').trigger('click'); await flushPromises()
    expect(health).toHaveBeenCalledTimes(3)
    expect(health).toHaveBeenLastCalledWith({ provider: 'gcp', page: 1, size: 20 })
    expect(wrapper.find('[data-testid="health-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="table-empty"]').text()).toBe('assets.sync_health.empty_records')
  })

  it('dates banners by finished_at for failed planning (else started_at) and localises the code', async () => {
    const health = vi.fn().mockResolvedValue({ items: [], total: 0, planning: [
      planning({ status: 'failed', state: 'failed', error_code: 43202, started_at: '2026-12-24T09:00:00Z', finished_at: '2026-12-24T09:05:00Z' }),
      planning({ cloud_account_id: 8, cloud_account_name: 'account-eight', status: 'failed', state: 'failed', error_code: null, started_at: '2026-12-24T08:00:00Z', finished_at: null }),
      planning({ cloud_account_id: 9, cloud_account_name: 'account-nine', status: 'running', state: 'interrupted', started_at: '2026-12-24T07:00:00Z', finished_at: null }),
    ] })
    const { wrapper } = await setup({ health })
    const banners = wrapper.findAll('[data-testid="planning-banner"]').map(node => node.text())
    const message = (time: string) => `assets.sync_health.planning_failed:${JSON.stringify({ time: formatDateTime(time, '—') })}`
    expect(banners[0]).toBe(`assets.sync_health.planning_banner_code:${JSON.stringify({ account: 'account-seven', message: message('2026-12-24T09:05:00Z'), code: 'assets.sync_health.error_code:{"code":43202}' })}`)
    expect(banners[1]).toBe(`assets.sync_health.planning_banner:${JSON.stringify({ account: 'account-eight', message: message('2026-12-24T08:00:00Z') })}`)
    expect(banners[2]).toBe(`assets.sync_health.planning_banner:${JSON.stringify({ account: 'account-nine', message: message('2026-12-24T07:00:00Z') })}`)
  })

  it('drops pending account options when the identity changes', async () => {
    const first = pending<{ items: Array<{ id: number; name: string }>; total: number }>()
    const accountList = vi.fn().mockReturnValueOnce(first.promise).mockResolvedValue({ items: [{ id: 8, name: 'account-eight' }], total: 1 })
    const { wrapper, auth } = await setup({ accountList })
    auth.setUser({ id: 2 } as Parameters<typeof auth.setUser>[0])
    await flushPromises()
    expect(accountList).toHaveBeenCalledTimes(2)
    first.resolve({ items: [{ id: 7, name: 'account-seven' }], total: 1 }); await flushPromises()
    const options = await openOptions(wrapper, 'health-account')
    expect(options).toContain('account-eight')
    expect(options).not.toContain('account-seven')
  })
})

async function openOptions(wrapper: VueWrapper, field: string): Promise<string[]> {
  await wrapper.get(`[data-testid="${field}"] .ant-select-selector`).trigger('mousedown')
  await flushPromises()
  return [...document.body.querySelectorAll<HTMLElement>('.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option')].map(node => node.textContent?.trim() ?? '')
}
