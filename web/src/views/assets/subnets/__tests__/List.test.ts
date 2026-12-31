import { defineComponent, h, type PropType } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { useAuthStore } from '@/stores/auth'
import type { ListResponse, SubnetSummary } from '@/types/assets'
import { choose, listStubs, pending, signedInPinia } from '../../components/__tests__/resource-list-contract'
import List from '../List.vue'

type Locale = 'en-US' | 'zh-CN'
interface Column { key: string; title: string; dataIndex?: string }
// Renders the column headings and the body cells, so headings are asserted
// as rendered text.
const HeadedTable = defineComponent({
  props: { dataSource: { type: Array as PropType<Array<Record<string, unknown>>>, default: () => [] }, columns: { type: Array as PropType<Column[]>, default: () => [] }, rowKey: { type: String, default: 'id' }, loading: Boolean },
  setup(props, { slots }) {
    return () => h('div', { 'data-loading': String(props.loading) }, [
      h('header', props.columns.map(column => h('span', { 'data-heading': column.key }, column.title))),
      ...props.dataSource.map(record => h('section', { 'data-row': String(record[props.rowKey]) }, props.columns.map(column => h('div', { 'data-column': column.key }, slots.bodyCell?.({ column, record }) ?? String(record[column.dataIndex!] ?? ''))))),
    ])
  },
})

function subnet(id: number, extra: Partial<SubnetSummary> = {}): SubnetSummary {
  return {
    id, asset_key: `aws:subnet:${id}`, provider: 'aws', cloud_account_id: 7, cloud_account_name: 'account-seven', project_id: '', location_type: 'zone', location: 'us-east-1a',
    zone: 'us-east-1a', availability_zone: 'us-east-1a', region: 'us-east-1', native_id: `subnet-${id}`, native_status: 'available', name: `subnet-name-${id}`,
    network_ref: 'vpc-1', vpc_id: 'vpc-1', subnet_id: `subnet-${id}`, cidr_blocks: ['10.0.1.0/24', 'fd20:1::/64'], native_details: {},
    tags: { env: 'prod' }, tags_observed_at: '2026-12-30T00:00:00Z', tag_status: 'observed', last_seen_at: '2026-12-30T00:00:00Z', deleted: false, ...extra,
  }
}
const page = (...items: SubnetSummary[]): ListResponse<SubnetSummary> => ({ items, total: items.length })

const mounted: VueWrapper[] = []
beforeEach(() => { vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() }))) })
afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()); document.body.innerHTML = ''; vi.unstubAllGlobals() })

async function setup(options: { load?: ReturnType<typeof vi.fn>; locale?: Locale } = {}) {
  const pinia = signedInPinia(['assets:resource:read', 'assets:account:read'])
  const auth = useAuthStore()
  const load = options.load ?? vi.fn().mockResolvedValue(page(subnet(5)))
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/assets/inventory/network/subnets', component: List },
    { path: '/assets/subnets/:id', name: 'assets.subnets.detail', component: { render: () => h('p', 'detail') } },
  ] })
  await router.push('/assets/inventory/network/subnets')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: options.locale ?? 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const wrapper = mount(List, { attachTo: document.body, global: {
    plugins: [i18n, pinia, router],
    provide: { assetsResourceApi: { listStandaloneSubnets: load }, assetsAccountApi: { list: vi.fn().mockResolvedValue({ items: [], total: 0 }) } },
    components: { AButton: Button, AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination },
    stubs: { ...listStubs, 'a-table': HeadedTable, 'a-tooltip': { template: '<span><slot/></span>' }, RouterLink: false },
  } })
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, load, auth, i18n }
}
const input = (wrapper: VueWrapper, field: string) => wrapper.get<HTMLInputElement>(`input[data-testid="${field}"], [data-testid="${field}"] input`)
const rows = (wrapper: VueWrapper) => wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))

describe('standalone subnet list', () => {
  it('first requests page one without empty parameters', async () => {
    const { load } = await setup()
    expect(load.mock.calls).toEqual([[{ page: 1, size: 20 }]])
  })

  it('sends the tag trio', async () => {
    const { wrapper, load } = await setup()
    await input(wrapper, 'tag_key').setValue('env')
    await choose(wrapper, 'tag_op', 'Equals')
    await input(wrapper, 'tag_value').setValue('prod')
    expect(load.mock.lastCall?.[0]).toEqual({ page: 1, size: 20, tag_key: 'env', tag_op: 'equals', tag_value: 'prod' })
  })

  it('links rows to the subnet detail by server key', async () => {
    const { wrapper } = await setup()
    expect(rows(wrapper)).toEqual(['aws:subnet:5'])
    const link = wrapper.get('[data-row="aws:subnet:5"] [data-column="native_id"] a')
    expect(link.attributes('href')).toBe('/assets/subnets/aws:subnet:5')
    expect(link.text()).toBe('subnet-5')
  })

  it('shows a dash for the network of an orphaned subnet', async () => {
    const { wrapper } = await setup({ load: vi.fn().mockResolvedValue(page(subnet(5), subnet(6, { network_ref: '', vpc_id: '' }))) })
    expect(wrapper.get('[data-row="aws:subnet:5"] [data-column="network_ref"]').text()).toBe('vpc-1')
    expect(wrapper.get('[data-row="aws:subnet:6"] [data-column="network_ref"]').text()).toBe('—')
    expect(wrapper.get('[data-row="aws:subnet:5"] [data-column="cidr"]').text()).toBe('10.0.1.0/24, fd20:1::/64')
  })

  it('renders one localized Zone column with the availability-zone fallback in both locales', async () => {
    const load = vi.fn().mockResolvedValue(page(subnet(5, { zone: '', availability_zone: 'us-east-1b' }), subnet(6, { provider: 'gcp', asset_key: 'gcp:subnet:6', zone: '', availability_zone: '', location_type: 'region', location: 'europe-west4' })))
    const { wrapper, i18n } = await setup({ load })
    const headings = () => wrapper.findAll('[data-heading]').map(node => node.text())
    expect(headings().filter(text => text === 'Zone')).toHaveLength(1)
    expect(headings().some(text => /availability zone/i.test(text))).toBe(false)
    expect(wrapper.get('[data-row="aws:subnet:5"] [data-column="zone"]').text()).toBe('us-east-1b')
    expect(wrapper.get('[data-row="gcp:subnet:6"] [data-column="zone"]').text()).toBe('Not applicable')
    i18n.global.locale.value = 'zh-CN'
    await flushPromises()
    expect(headings().filter(text => text === '可用区')).toHaveLength(1)
    expect(headings()).toContain('网络引用')
    expect(wrapper.get('[data-row="gcp:subnet:6"] [data-column="zone"]').text()).toBe(zhCN.assets.detail.not_applicable)
  })

  it('drops a late response after a filter change', async () => {
    const first = pending<ListResponse<SubnetSummary>>(); const second = pending<ListResponse<SubnetSummary>>()
    const { wrapper, load } = await setup({ load: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    await input(wrapper, 'q').setValue('web')
    await flushPromises()
    expect(load.mock.lastCall?.[0]).toEqual({ page: 1, size: 20, q: 'web' })
    second.resolve(page(subnet(8))); await flushPromises()
    first.resolve(page(subnet(7))); await flushPromises()
    expect(rows(wrapper)).toEqual(['aws:subnet:8'])
  })

  it('clears rows without a request when the read permission is revoked', async () => {
    const { wrapper, load, auth } = await setup()
    expect(rows(wrapper)).toEqual(['aws:subnet:5'])
    load.mockClear()
    auth.setPermissions(['assets:account:read'])
    await flushPromises()
    expect(load).not.toHaveBeenCalled()
    expect(rows(wrapper)).toEqual([])
  })
})
