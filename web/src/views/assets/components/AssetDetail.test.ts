import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AssetDetail from './AssetDetail.vue'
import { database, firewall, instance, rule, vpc } from './__tests__/fixtures'
import type { AssetsResourceApi } from '@/api/assets/resource'
import type { InstanceSummary } from '@/types/assets'
import { pageStateKey } from '@/hooks/usePageState'
import { BizError } from '@/utils/http-error'
import { createI18n } from 'vue-i18n'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { RelatedResponse, SubnetDetail, TimelineResponse } from '@/types/assets'
import { createMemoryHistory, createRouter } from 'vue-router'
import type * as VueRouterModule from 'vue-router'
import { makeAssetsHistoryApi } from '@/api/assets/history'

// Keys render as themselves unless a test selects a real locale.
const i18n = vi.hoisted(() => ({ translate: undefined as undefined | ((key: string) => string) }))
vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => i18n.translate ? i18n.translate(key) : key }) }))
const permission = reactive({ allowed: true })
vi.mock('@/hooks/usePermission', () => ({ usePermission: () => ({ has: () => permission.allowed }) }))
const push = vi.fn()
const routerHistory: { state: Record<string, unknown> } = { state: {} }
// Most tests use this fake route; the real-router tests switch to vue-router.
const fakeRoute = reactive({ path: '/assets/instances/x', query: {} as Record<string, string> })
const replace = vi.fn((location: { query: Record<string, string> }) => { fakeRoute.query = location.query; return Promise.resolve() })
type VueRouter = typeof VueRouterModule
const routing = vi.hoisted(() => ({ real: false }))
vi.mock('vue-router', async importOriginal => {
  const actual = await importOriginal<VueRouter>()
  return {
    ...actual,
    useRouter: () => routing.real ? actual.useRouter() : { push, replace, options: { history: routerHistory } },
    useRoute: () => routing.real ? actual.useRoute() : fakeRoute,
    RouterLink: { props: ['to'], template: '<a :href="to" data-router-link><slot/></a>' },
  }
})
const ATabs = { name: 'ATabs', props: ['activeKey'], emits: ['change'], template: '<div data-testid="asset-detail-tabs" :data-active="activeKey"><slot/></div>' }
const stubs = { 'a-card': { template: '<section><slot/></section>' }, 'a-spin': { template: '<div><slot/></div>' }, 'a-alert': { props: ['message'], template: '<p role="alert">{{ message }}</p>' }, 'a-button': { template: '<button v-bind="$attrs"><slot/></button>' }, PageHeader: { props: ['title'], template: '<header>{{ title }}<slot/></header>' }, 'a-tabs': ATabs, 'a-tab-pane': { props: ['tab'], template: '<div><slot/></div>' }, 'a-table': { props: ['dataSource'], template: '<div data-testid="history-rows">{{ dataSource.length }}</div>' }, 'a-empty': { template: '<p />' } }
function deferred<T>() { let resolve!: (value: T) => void; let reject!: (reason: Error) => void; const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
function setup(props: { family: 'instance' | 'vpc' | 'database' | 'firewall' | 'subnet'; assetKey: string | number; open?: boolean }, api: Partial<AssetsResourceApi> = {}) {
  const resourceApi = { getInstance: vi.fn().mockResolvedValue(instance), getVPC: vi.fn().mockResolvedValue(vpc), getDatabase: vi.fn().mockResolvedValue(database), getFirewall: vi.fn().mockResolvedValue(firewall), getSubnet: vi.fn().mockResolvedValue(subnet), listSubnets: vi.fn().mockResolvedValue({ items: [], total: 0 }), getRelated: vi.fn().mockResolvedValue({ ...related(), groups: [] }), ...api }
  const state = { values: {}, scrollTop: 0, scrollLeft: 0 }
  const historyApi = { getTimeline: vi.fn().mockResolvedValue(timeline) }
  const wrapper = mount(AssetDetail, { props, global: { provide: { assetsResourceApi: resourceApi, assetsHistoryApi: historyApi, [pageStateKey as symbol]: state }, stubs } })
  return { wrapper, api: resourceApi, historyApi, state }
}
function related(key = 'gcp:instance:42', name = 'related-neighbour'): RelatedResponse {
  return { as_of: '2026-12-31T10:00:00.000000Z', asset_key: key as RelatedResponse['asset_key'], groups: [{ relation: 'R1', group: 'R1', name: 'vpc', direction: 'forward', class: 'source_owned', target_family: 'vpc', capability: 'supported', status: 'ok', total: 1, unknown_candidates: 0, items: [{ visible: true, ref: 'vpc-1', asset_key: 'gcp:vpc:1', name }], drill_down: null }] }
}
const timeline: TimelineResponse = {
  as_of: '2026-12-30T10:00:00.000000Z', asset: { asset_key: 'aws:instance:1', name: 'web-1', deleted: false }, items: [], older_cursor: null, newer_cursor: null,
  history: { schema_installed_on: null, recording_enabled: true, retention_days: 0, retention_horizon: null }, earliest_retained_at: null, coverage: null,
}
beforeEach(() => { setActivePinia(createPinia()); useAuthStore().setUser({ id: 1 } as never); permission.allowed = true; push.mockReset(); replace.mockClear(); routerHistory.state = {}; fakeRoute.query = {}; routing.real = false; i18n.translate = undefined })
describe('shared asset details', () => {
  it.each([
    ['instance', '/assets/inventory/compute'],
    ['vpc', '/assets/inventory/network/vpcs'],
    ['database', '/assets/inventory/databases'],
    ['firewall', '/assets/inventory/network/firewalls'],
    ['subnet', '/assets/inventory/network/subnets'],
  ] as const)('offers a Back action to the %s inventory list', async (family, path) => {
    const { wrapper } = setup({ family, assetKey: `${family === 'vpc' ? 'gcp:vpc:1' : `gcp:${family}:42`}` })
    await flushPromises()
    await wrapper.get('[data-testid="asset-detail-back"]').trigger('click')
    expect(push).toHaveBeenCalledWith(path)
    wrapper.unmount()
  })
  it('renders all NIC addresses and external references with indexed alias facts and distinct tag families', async () => {
    const { wrapper, api, state } = setup({ family: 'instance', assetKey: 'gcp:instance:42' })
    await flushPromises()
    expect(api.getInstance).toHaveBeenCalledWith('gcp:instance:42', { include_deleted: true })
    for (const value of ['9223372036854775807', 'target-project', 'inventory-account', 'Linux', 'image-1', 'network-tag', 'tagKeys/1=tagValues/2', 'label=value']) expect(wrapper.text()).toContain(value)
    for (const nic of instance.network_interfaces) for (const value of [...nic.private_ipv4, ...nic.public_ipv4, ...nic.private_ipv6, ...nic.public_ipv6, nic.network_ref, nic.subnet_ref]) expect(wrapper.text()).toContain(value)
    expect(wrapper.find('[data-section="nic-0"]').text()).not.toContain('10.1.1.0/24')
    expect(wrapper.find('[data-section="nic-1"]').text()).toContain('10.1.1.0/24 (pods)')
    expect(wrapper.find('[data-section="nic-1"]').text()).toContain('fd21:1::/64 (services)')
    expect(wrapper.find('[data-section="nic-1"]').text()).toContain('2001:db8:1::/96 (external-v6)')
    expect(wrapper.findAll('a')).toHaveLength(0)
    expect(state.values).toEqual({})
    wrapper.unmount()
  })
  it('keeps nullable facts unknown while preserving real zero and false values', async () => {
    const { wrapper } = setup({ family: 'database', assetKey: 'gcp:database:42' })
    await flushPromises()
    expect(wrapper.find('[data-field="ha_mode"]').text()).toContain('assets.detail.not_applicable')
    expect(wrapper.find('[data-field="multi_az"]').text()).toContain('assets.detail.not_applicable')
    expect(wrapper.find('[data-field="publicly_accessible"] dd').text()).toBe('assets.detail.no')
    expect(wrapper.find('[data-field="deleted"] dd').text()).toBe('assets.detail.no')
    expect(wrapper.find('[data-field="storage_gb"]').text()).toContain('0')
    expect(wrapper.find('[data-section="endpoint-0"]').text()).toContain('0')
    expect(wrapper.find('[data-section="endpoint-1"]').text()).toContain('assets.detail.not_applicable')
    wrapper.unmount()
  })
  it('shows all database provenance separately from connection endpoints', async () => {
    const { wrapper } = setup({ family: 'database', assetKey: 'gcp:database:42' })
    await flushPromises()
    for (const value of ['primary.example', 'writer.example', '2001:db8::99', 'europe-west4-b', 'native.example', 'projects/target/serviceAttachments/db', 'NEW_NETWORK_ARCHITECTURE', 'POSTGRES_17_1', 'CLOUD_SQL_INSTANCE', 'PD_SSD', 'target:europe:db', 'REGIONAL', 'HighAvailability']) expect(wrapper.find('[data-section="database-native"]').text()).toContain(value)
    const dns = wrapper.find('[data-section="database-provenance-dns-0"]')
    expect(dns.find('[data-field="name"]').text()).toContain('psc.example')
    expect(dns.find('[data-field="connection_type"]').text()).toContain('PRIVATE_SERVICE_CONNECT')
    expect(dns.find('[data-field="dns_scope"]').text()).toContain('INSTANCE')
    expect(dns.find('[data-field="record_manager"]').text()).toContain('CLOUD_SQL')
    expect(wrapper.find('[data-section="database-provenance-ip-0"]').text()).toContain('OUTGOING')
    expect(wrapper.find('[data-section="database-provenance-ip-0"]').text()).toContain('203.0.113.22')
    expect(wrapper.find('[data-section="endpoint-0"]').text()).not.toContain('203.0.113.22')
    expect(wrapper.text()).toContain('assets.detail.provenance_notice')
    wrapper.unmount()
  })
  it('renders configured firewall rules with zero priority, disabled state, selectors and no invented GCP ICMP codes', async () => {
    const { wrapper } = setup({ family: 'firewall', assetKey: 'gcp:firewall:42' }, { getFirewall: vi.fn().mockResolvedValue({ ...firewall, inbound_rules: [rule, { ...rule, protocol: 'icmp', from_port: 8, to_port: 8, priority: null, enabled: null }] }) })
    await flushPromises()
    const first = wrapper.find('[data-rule="inbound-0"]')
    for (const value of ['assets.firewall_rules.deny', 'assets.firewall_rules.disabled', 'source-tag', 'target-tag', 'source@example', 'target@example', '10.0.0.0/8', '10.1.0.0/16']) expect(first.text()).toContain(value)
    expect(first.find('[data-rule-field="priority"]').text()).toBe('0')
    expect(first.find('[data-rule-field="ports"]').text()).toBe('0')
    expect(wrapper.find('[data-rule="inbound-1"] [data-rule-field="ports"]').text()).toBe('assets.detail.not_applicable')
    expect(wrapper.text()).toContain('assets.detail.firewall_inventory_notice')
    wrapper.unmount()
  })
  it('preserves direction-local indexed AWS targets and Aliyun managed port-list references', async () => {
    const data = { ...firewall, provider: 'aliyun', asset_key: 'aliyun:firewall:42', inbound_rules: [rule, { ...rule, from_port: undefined, to_port: undefined }], outbound_rules: [{ ...rule, direction: 'outbound' }], native_details: { security_group_type: 'enterprise', inner_access_policy: 'Drop', aliyun_inbound_rule_facts: [{ rule_index: 1, port_range_list_id: 'pl-123', port_range_list_name: 'managed-ports', source_port_range: '1024/65535', source_group_id: 'sg-source', source_group_name: 'source-group', source_group_owner_account: 'owner-a', destination_group_id: 'sg-dest', destination_group_name: 'dest-group', destination_group_owner_account: 'owner-b', source_prefix_list_id: 'prefix-source', source_prefix_list_name: 'source-prefix', destination_prefix_list_id: 'prefix-dest', destination_prefix_list_name: 'dest-prefix', rule_id: 'sgr-1', nic_type: 'intranet' }], aws_outbound_rule_facts: [{ rule_index: 0, owner_id: 'aws-owner', vpc_id: 'vpc-external', peering_id: 'pcx-1' }] } }
    const { wrapper } = setup({ family: 'firewall', assetKey: 'aliyun:firewall:42' }, { getFirewall: vi.fn().mockResolvedValue(data) })
    await flushPromises()
    expect(wrapper.find('[data-rule="inbound-0"]').text()).not.toContain('managed-ports')
    const indexed = wrapper.find('[data-rule="inbound-1"]')
    expect(indexed.find('[data-rule-field="ports"]').text()).toBe('assets.firewall_rules.port_list: managed-ports (pl-123)')
    for (const value of ['1024/65535', 'sg-source', 'source-group', 'owner-a', 'sg-dest', 'dest-group', 'owner-b', 'prefix-source', 'source-prefix', 'prefix-dest', 'dest-prefix', 'sgr-1', 'intranet']) expect(indexed.text()).toContain(value)
    for (const value of ['aws-owner', 'vpc-external', 'pcx-1']) expect(wrapper.find('[data-rule="outbound-0"]').text()).toContain(value)
    wrapper.unmount()
  })
  it('discards out-of-order loads and clears data as soon as the key changes', async () => {
    const old = deferred<InstanceSummary>(); const current = deferred<InstanceSummary>(); const next = deferred<InstanceSummary>()
    const { wrapper } = setup({ family: 'instance', assetKey: 'aws:instance:42' }, { getInstance: vi.fn().mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise).mockReturnValueOnce(next.promise) })
    await wrapper.setProps({ assetKey: 'gcp:instance:42' })
    current.resolve(instance); await flushPromises()
    old.resolve({ ...instance, name: 'stale-aws' }); await flushPromises()
    expect(wrapper.text()).toContain('observed-resource'); expect(wrapper.text()).not.toContain('stale-aws')
    await wrapper.setProps({ assetKey: 'gcp:instance:43' })
    expect(wrapper.text()).not.toContain('observed-resource')
    wrapper.unmount()
  })
  it('discards responses across close/reopen and unmount without retaining data', async () => {
    const old = deferred<InstanceSummary>(); const current = deferred<InstanceSummary>()
    const getInstance = vi.fn().mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const { wrapper, state } = setup({ family: 'instance', assetKey: 'gcp:instance:42', open: true }, { getInstance })
    await wrapper.setProps({ open: false })
    expect(wrapper.find('[data-testid="asset-detail"]').exists()).toBe(false)
    await wrapper.setProps({ open: true })
    old.resolve({ ...instance, name: 'closed-response' }); await flushPromises()
    expect(wrapper.text()).not.toContain('closed-response')
    current.resolve(instance); await flushPromises()
    expect(wrapper.text()).toContain('observed-resource')
    await wrapper.setProps({ open: false }); expect(wrapper.text()).not.toContain('observed-resource')
    expect(state.values).toEqual({})
    wrapper.unmount()
    const unmounted = deferred<InstanceSummary>()
    const other = setup({ family: 'instance', assetKey: 'gcp:instance:42' }, { getInstance: vi.fn().mockReturnValue(unmounted.promise) })
    other.wrapper.unmount(); unmounted.reject(new Error('late failure')); await flushPromises()
    expect(other.state.values).toEqual({})
  })
  it('handles current read failures locally and ignores obsolete failures', async () => {
    const old = deferred<InstanceSummary>()
    const { wrapper } = setup({ family: 'instance', assetKey: 'aws:instance:42' }, { getInstance: vi.fn().mockReturnValueOnce(old.promise).mockResolvedValueOnce(instance).mockRejectedValueOnce(new Error('403 raw transport')) })
    await wrapper.setProps({ assetKey: 'gcp:instance:42' }); await flushPromises()
    old.reject(new Error('stale failure')); await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    await wrapper.setProps({ assetKey: 'gcp:instance:43' }); await flushPromises()
    expect(wrapper.find('[role="alert"]').text()).toBe('network.error')
    expect(wrapper.text()).not.toContain('observed-resource'); expect(wrapper.text()).not.toContain('raw transport')
    wrapper.unmount()
  })
  it('clears reads on reactive resource permission revocation and refuses invalid identities', async () => {
    const pending = deferred<InstanceSummary>()
    const { wrapper, api } = setup({ family: 'instance', assetKey: 'gcp:instance:42' }, { getInstance: vi.fn().mockReturnValue(pending.promise) })
    permission.allowed = false; await flushPromises()
    pending.resolve(instance); await flushPromises()
    expect(wrapper.text()).not.toContain('observed-resource'); expect(wrapper.text()).toContain('assets.detail.forbidden')
    expect(api.getInstance).toHaveBeenCalledOnce()
    wrapper.unmount()
    permission.allowed = true
    for (const key of ['gcp:vpc:42', '42oops', Number.MAX_SAFE_INTEGER + 2]) {
      const invalid = setup({ family: 'instance', assetKey: key }); await flushPromises()
      expect(invalid.api.getInstance).not.toHaveBeenCalled(); expect(invalid.wrapper.text()).toContain('assets.detail.invalid_key')
      invalid.wrapper.unmount()
    }
  })
  it('shows envelope read failures without exposing prior details or requesting subnets', async () => {
    const { wrapper, api } = setup({ family: 'vpc', assetKey: 'gcp:vpc:42' }, { getVPC: vi.fn().mockRejectedValue(new BizError(40301, 'Read forbidden')) })
    await flushPromises()
    expect(wrapper.find('[role="alert"]').text()).toBe('Read forbidden')
    expect(api.listSubnets).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('observed-resource')
    wrapper.unmount()
  })
  it('preserves AWS zero ICMP type/code, wildcards and native group/prefix references', async () => {
    const rules = [{ ...rule, protocol: 'icmp', from_port: undefined, to_port: undefined, icmp_type: 0, icmp_code: 0, target_type: 'security_group', target: 'sg-1' }, { ...rule, protocol: '-1', target_type: 'prefix_list', target: 'pl-1' }]
    const { wrapper } = setup({ family: 'firewall', assetKey: 'aws:firewall:42' }, { getFirewall: vi.fn().mockResolvedValue({ ...firewall, provider: 'aws', inbound_rules: rules }) })
    await flushPromises()
    expect(wrapper.find('[data-rule="inbound-0"] [data-rule-field="ports"]').text()).toBe('0 / 0')
    expect(wrapper.find('[data-rule="inbound-0"]').text()).toContain('sg-1')
    expect(wrapper.find('[data-rule="inbound-1"] [data-rule-field="ports"]').text()).toBe('assets.firewall_rules.all')
    expect(wrapper.find('[data-rule="inbound-1"]').text()).toContain('pl-1')
    wrapper.unmount()
  })
  it('renders detail tags through their evidence status, keeping native network tags separate', async () => {
    const tooltip = { 'a-tooltip': { props: ['title'], template: '<span :data-title="title"><slot/></span>' } }
    const cases = [
      [{ ...database, provider: 'aliyun', tags: {}, tags_observed_at: '2026-11-04T12:00:00Z', tag_status: 'observed' }, 'tags', '—'],
      [{ ...database, provider: 'aliyun', tags: {}, tags_observed_at: null, tag_status: 'unknown' }, 'tags', 'assets.tags.status.unknown'],
      [{ ...database, provider: 'aliyun', tags: { env: 'prod' }, tags_observed_at: null, tag_status: 'unknown' }, 'tags', 'env=prodassets.tags.status.unknown'],
    ] as const
    for (const [data, label, text] of cases) {
      const resourceApi = { getDatabase: vi.fn().mockResolvedValue(data) }
      const wrapper = mount(AssetDetail, { props: { family: 'database', assetKey: 'aliyun:database:42' }, global: { provide: { assetsResourceApi: resourceApi }, stubs: { ...stubs, ...tooltip } } })
      await flushPromises()
      expect(wrapper.get(`[data-field="${label}"] dd`).text()).toBe(text)
      expect(wrapper.get(`[data-field="${label}"] dd`).text()).not.toContain('assets.detail.not_applicable')
      wrapper.unmount()
    }
    const gcp = mount(AssetDetail, { props: { family: 'vpc', assetKey: 'gcp:vpc:42' }, global: { provide: { assetsResourceApi: { getVPC: vi.fn().mockResolvedValue({ ...vpc, tags: {}, tags_observed_at: null, tag_status: 'not_applicable' }), listSubnets: vi.fn().mockResolvedValue({ items: [], total: 0 }) } }, stubs: { ...stubs, ...tooltip } } })
    await flushPromises()
    expect(gcp.get('[data-section="common"] [data-field="labels"] dd').text()).toBe('—')
    expect(gcp.get('[data-section="common"] [data-field="labels"] [data-title]').attributes('data-title')).toBe('assets.tags.status.not_applicable')
    gcp.unmount()
    const vm = mount(AssetDetail, { props: { family: 'instance', assetKey: 'gcp:instance:42' }, global: { provide: { assetsResourceApi: { getInstance: vi.fn().mockResolvedValue(instance) } }, stubs: { ...stubs, ...tooltip } } })
    await flushPromises()
    expect(vm.get('[data-field="labels"] dd').text()).toBe('label=value')
    expect(vm.get('[data-field="network_tags"] li').text()).toBe('network-tag')
    vm.unmount()
  })
  it('returns to the search that opened the detail, with its query and paging', async () => {
    routerHistory.state = { assetsSearchFrom: '/assets/inventory/search?q=10.0.0.1&instance_page=2' }
    const { wrapper } = setup({ family: 'instance', assetKey: 'gcp:instance:42' })
    await flushPromises()
    await wrapper.get('[data-testid="asset-detail-back"]').trigger('click')
    expect(push).toHaveBeenCalledWith('/assets/inventory/search?q=10.0.0.1&instance_page=2')
    wrapper.unmount()
  })
  it('returns to the changes list that opened the detail', async () => {
    routerHistory.state = { assetsSearchFrom: '/assets/inventory/changes?kind=updated' }
    const { wrapper } = setup({ family: 'instance', assetKey: 'gcp:instance:42' })
    await flushPromises()
    await wrapper.get('[data-testid="asset-detail-back"]').trigger('click')
    expect(push).toHaveBeenCalledWith('/assets/inventory/changes?kind=updated')
    wrapper.unmount()
  })
  it.each(['vpc', 'subnet', 'firewall'] as const)('lets a recorded Search or Changes location win over the %s network list', async family => {
    for (const from of ['/assets/inventory/search?q=web', '/assets/inventory/changes?kind=updated']) {
      push.mockReset()
      routerHistory.state = { assetsSearchFrom: from }
      const { wrapper } = setup({ family, assetKey: family === 'vpc' ? 'gcp:vpc:1' : `gcp:${family}:42` })
      await flushPromises()
      await wrapper.get('[data-testid="asset-detail-back"]').trigger('click')
      expect(push).toHaveBeenCalledWith(from)
      wrapper.unmount()
    }
  })
  it.each(['https://evil.example/assets/inventory/search?q=x', '//evil.example/assets/inventory/search', '//evil/assets/inventory/changes', '/assets/inventory/changes/extra', '/\\evil.example/assets/inventory/search', '/assets/inventory/instances?q=x', 'javascript:alert(1)', 42])('falls back to the family list for a recorded source %s', async (from) => {
    routerHistory.state = { assetsSearchFrom: from }
    const { wrapper } = setup({ family: 'instance', assetKey: 'gcp:instance:42' })
    await flushPromises()
    await wrapper.get('[data-testid="asset-detail-back"]').trigger('click')
    expect(push).toHaveBeenCalledWith('/assets/inventory/compute')
    wrapper.unmount()
  })
})

const subnet: SubnetDetail = {
  // AWS projects the subnet zone from availability_zone, so both carry it.
  id: 5, asset_key: 'aws:subnet:5', provider: 'aws', cloud_account_id: 7, cloud_account_name: 'account-a', project_id: '', location_type: 'region', location: 'eu-west-1', region: 'eu-west-1', zone: 'eu-west-1b',
  native_id: 'subnet-0abc', native_status: 'available', tags_observed_at: null, tag_status: 'observed', network_ref: 'vpc-0parent', cidr_blocks: ['10.2.0.0/24', '2001:db8:2::/64'],
  native_details: { available_ip_count: 0, purpose: '', private_ip_google_access: false }, subnet_id: 'subnet-0abc', vpc_id: 'vpc-0parent', name: 'subnet-five', availability_zone: 'eu-west-1b',
  tags: {}, last_seen_at: '2026-12-29T00:00:00Z', deleted: false, parent: { asset_key: 'aws:vpc:2' },
}
function translator(locale: 'en-US' | 'zh-CN') {
  const instance = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  return (key: string) => instance.global.t(key)
}
describe('subnet details', () => {
  it('reads the subnet with deleted rows and renders its network facts and parent link', async () => {
    const { wrapper, api } = setup({ family: 'subnet', assetKey: 'aws:subnet:5' })
    await flushPromises()
    expect(api.getSubnet).toHaveBeenCalledWith('aws:subnet:5', { include_deleted: true })
    expect(api.getSubnet).toHaveBeenCalledOnce()
    expect(api.listSubnets).not.toHaveBeenCalled()
    const section = wrapper.get('[data-section="subnet"]')
    for (const value of ['vpc-0parent', '10.2.0.0/24', '2001:db8:2::/64']) expect(section.text()).toContain(value)
    expect(wrapper.get('[data-section="common"] [data-field="zone"] dd').text()).toBe('eu-west-1b')
    expect(section.get('[data-field="available_ip_count"] dd').text()).toBe('0')
    const parent = wrapper.get('[data-testid="subnet-parent"]')
    expect(parent.text()).toContain('assets.subnet.parent')
    const links = parent.findAll('a')
    expect(links).toHaveLength(1)
    expect(links[0]!.attributes('href')).toBe('/assets/vpcs/aws:vpc:2')
    expect(links[0]!.text()).toBe('aws:vpc:2')
    expect(parent.text()).not.toContain('assets.subnet.parent_unavailable')
    wrapper.unmount()
  })
  it.each([
    ['en-US', 'Parent network', 'Parent network unavailable'],
    ['zh-CN', '所属网络', '所属网络不可用'],
  ] as const)('shows one neutral unavailable parent state without a link in %s', async (locale, label, text) => {
    i18n.translate = translator(locale)
    const { wrapper } = setup({ family: 'subnet', assetKey: 'aws:subnet:5' }, { getSubnet: vi.fn().mockResolvedValue({ ...subnet, parent: { status: 'unavailable' } }) })
    await flushPromises()
    const parent = wrapper.get('[data-testid="subnet-parent"]')
    expect(parent.get('dt').text()).toBe(label)
    expect(parent.get('dd').text()).toBe(text)
    expect(parent.find('a').exists()).toBe(false)
    expect(wrapper.find('[data-router-link]').exists()).toBe(false)
    wrapper.unmount()
  })
  it.each([
    ['en-US', 'Zone'],
    ['zh-CN', '可用区'],
  ] as const)('labels the subnet zone once in %s', async (locale, label) => {
    i18n.translate = translator(locale)
    const { wrapper } = setup({ family: 'subnet', assetKey: 'aws:subnet:5' })
    await flushPromises()
    const labels = wrapper.findAll('[data-section] dt').map(node => node.text())
    expect(labels.filter(text => text === label)).toHaveLength(1)
    expect(labels.filter(text => /zone|可用区/i.test(text))).toEqual([label])
    expect(wrapper.text().split('eu-west-1b').length - 1).toBe(1)
    wrapper.unmount()
  })
  it('shows the forbidden state without a request when resource read is revoked', async () => {
    permission.allowed = false
    const { wrapper, api } = setup({ family: 'subnet', assetKey: 'aws:subnet:5' })
    await flushPromises()
    expect(api.getSubnet).not.toHaveBeenCalled()
    expect(wrapper.find('[role="alert"]').text()).toBe('assets.detail.forbidden')
    expect(wrapper.find('[data-testid="subnet-parent"]').exists()).toBe(false)
    wrapper.unmount()
  })
  it('clears a loaded subnet when resource read is revoked and refuses other families\' keys', async () => {
    const { wrapper, api } = setup({ family: 'subnet', assetKey: 'aws:subnet:5' })
    await flushPromises()
    expect(wrapper.text()).toContain('subnet-five')
    permission.allowed = false; await flushPromises()
    expect(wrapper.text()).not.toContain('subnet-five')
    expect(wrapper.find('[data-testid="subnet-parent"]').exists()).toBe(false)
    expect(api.getSubnet).toHaveBeenCalledOnce()
    wrapper.unmount()
    permission.allowed = true
    const invalid = setup({ family: 'subnet', assetKey: 'aws:vpc:5' }); await flushPromises()
    expect(invalid.api.getSubnet).not.toHaveBeenCalled()
    expect(invalid.wrapper.text()).toContain('assets.detail.invalid_key')
    invalid.wrapper.unmount()
  })
})

describe('history tab', () => {
  const families = [
    ['instance', 'aws:instance:1', 'instances'],
    ['vpc', 'aws:vpc:1', 'vpcs'],
    ['subnet', 'aws:subnet:1', 'subnets'],
    ['firewall', 'aws:firewall:1', 'firewalls'],
    ['database', 'aws:database:1', 'databases'],
  ] as const
  it.each(families)('loads the %s timeline only once History is activated', async (family, key, plural) => {
    routerHistory.state = { assetsSearchFrom: '/assets/inventory/changes?kind=updated' }
    const { wrapper, historyApi } = setup({ family, assetKey: key })
    await flushPromises()
    expect(wrapper.get('[data-testid="asset-detail-tabs"]').attributes('data-active')).toBe('details')
    expect(historyApi.getTimeline).not.toHaveBeenCalled()
    wrapper.getComponent(ATabs).vm.$emit('change', 'history'); await flushPromises()
    expect(replace).toHaveBeenCalledWith({ query: { tab: 'history' }, state: { assetsSearchFrom: '/assets/inventory/changes?kind=updated' } })
    expect(wrapper.get('[data-testid="asset-detail-tabs"]').attributes('data-active')).toBe('history')
    expect(historyApi.getTimeline).toHaveBeenCalledOnce()
    expect(historyApi.getTimeline).toHaveBeenCalledWith(plural, key, {})
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(true)
    // Returning to Details drops the tab parameter, again by replace.
    wrapper.getComponent(ATabs).vm.$emit('change', 'details'); await flushPromises()
    expect(replace).toHaveBeenLastCalledWith({ query: {}, state: { assetsSearchFrom: '/assets/inventory/changes?kind=updated' } })
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(false)
    expect(push).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('requests no timeline for an invalid key or without resource read', async () => {
    fakeRoute.query = { tab: 'history' }
    const invalid = setup({ family: 'instance', assetKey: 'aws:vpc:1' }); await flushPromises()
    expect(invalid.historyApi.getTimeline).not.toHaveBeenCalled()
    invalid.wrapper.unmount()
    permission.allowed = false
    const denied = setup({ family: 'instance', assetKey: 'aws:instance:1' }); await flushPromises()
    expect(denied.historyApi.getTimeline).not.toHaveBeenCalled()
    denied.wrapper.unmount()
  })

  function realRouter() {
    routing.real = true
    return createRouter({ history: createMemoryHistory(), routes: [
      { path: '/assets/inventory/changes', component: { template: '<div />' } },
      { path: '/assets/instances/:id', component: AssetDetail, props: route => ({ family: 'instance', assetKey: route.params.id }) },
    ] })
  }
  function appClient() {
    const get = vi.fn().mockResolvedValue({ data: { code: 0, data: timeline, message: 'ok' } })
    return { get, api: makeAssetsHistoryApi({ get } as never) }
  }
  async function mountAt(router: ReturnType<typeof realRouter>, historyApi: unknown) {
    const { RouterView } = await vi.importActual<VueRouter>('vue-router')
    const resourceApi = { getInstance: vi.fn().mockResolvedValue({ ...instance, asset_key: 'aws:instance:1' }) }
    const wrapper = mount(RouterView, { global: { plugins: [router], provide: { assetsResourceApi: resourceApi, assetsHistoryApi: historyApi }, stubs } })
    await flushPromises()
    return wrapper
  }
  it('keeps the recorded return target when the tab is written to the URL', async () => {
    const router = realRouter()
    await router.push('/assets/inventory/changes?kind=updated')
    await router.push({ path: '/assets/instances/aws:instance:1', state: { assetsSearchFrom: '/assets/inventory/changes?kind=updated' } })
    const { get, api } = appClient()
    const wrapper = await mountAt(router, api)
    expect(get).not.toHaveBeenCalled()
    wrapper.getComponent(ATabs).vm.$emit('change', 'history'); await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/assets/instances/aws:instance:1?tab=history')
    expect(router.options.history.state.assetsSearchFrom).toBe('/assets/inventory/changes?kind=updated')
    expect(get).toHaveBeenCalledOnce()
    // Replacement, not a new entry: Back leaves the detail for the list.
    router.back(); await flushPromises()
    expect(router.currentRoute.value.path).toBe('/assets/inventory/changes')
    wrapper.unmount()
  })
  it('opens History directly on reload through the app-provided client', async () => {
    const router = realRouter()
    await router.push('/assets/instances/aws:instance:1?tab=history')
    const { get, api } = appClient()
    const wrapper = await mountAt(router, api)
    expect(wrapper.get('[data-testid="asset-detail-tabs"]').attributes('data-active')).toBe('history')
    expect(get).toHaveBeenCalledOnce()
    expect(get).toHaveBeenCalledWith('/assets/instances/aws%3Ainstance%3A1/changes', { params: {} })
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
describe('related card on details', () => {
  const follows = (first: Element, second: Element) => (first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
  it.each([
    ['instance', 'gcp:instance:42', '[data-section]'],
    ['firewall', 'gcp:firewall:42', '[data-rule]'],
    ['vpc', 'gcp:vpc:42', '[data-testid="vpc-subnets"]'],
  ] as const)('renders the %s card on the details tab below the facts', async (family, key, before) => {
    const { wrapper, api } = setup({ family, assetKey: key }, { getRelated: vi.fn().mockResolvedValue(related(key)) })
    await flushPromises()
    expect(api.getRelated).toHaveBeenCalledOnce()
    expect(api.getRelated).toHaveBeenCalledWith(family, key)
    const card = wrapper.get('[data-testid="asset-related"]')
    expect(card.text()).toContain('related-neighbour')
    for (const node of wrapper.findAll(before)) expect(follows(node.element, card.element)).toBe(true)
    wrapper.unmount()
  })
  it('renders no card and sends no related request for a deleted detail', async () => {
    const { wrapper, api } = setup({ family: 'instance', assetKey: 'gcp:instance:42' }, { getInstance: vi.fn().mockResolvedValue({ ...instance, deleted: true }) })
    await flushPromises()
    expect(wrapper.text()).toContain('observed-resource')
    expect(wrapper.find('[data-testid="asset-related"]').exists()).toBe(false)
    expect(api.getRelated).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('shows load_failed in the card without hiding the facts', async () => {
    const { wrapper } = setup({ family: 'instance', assetKey: 'gcp:instance:42' }, { getRelated: vi.fn().mockRejectedValue(new BizError(50001, 'raw related failure')) })
    await flushPromises()
    expect(wrapper.get('[data-testid="asset-related"] [role="alert"]').text()).toBe('assets.related.load_failed')
    expect(wrapper.text()).toContain('observed-resource')
    expect(wrapper.text()).not.toContain('raw related failure')
    wrapper.unmount()
  })
  it('never shows the first user\'s pending detail or deleted flag after a same-codes swap', async () => {
    const forA = deferred<InstanceSummary>()
    const getInstance = vi.fn().mockReturnValueOnce(forA.promise).mockResolvedValueOnce({ ...instance, name: 'for-user-b' })
    const { wrapper, api } = setup({ family: 'instance', assetKey: 'gcp:instance:42' }, { getInstance })
    useAuthStore().setUser({ id: 2 } as never)
    await flushPromises()
    forA.resolve({ ...instance, name: 'for-user-a', deleted: true }); await flushPromises()
    expect(getInstance).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('for-user-b')
    expect(wrapper.text()).not.toContain('for-user-a')
    expect(wrapper.find('[data-field="deleted"] dd').text()).toBe('assets.detail.no')
    expect(api.getRelated).toHaveBeenCalledOnce()
    wrapper.unmount()
  })
  it('clears the detail synchronously on a user swap', async () => {
    const getInstance = vi.fn().mockResolvedValueOnce(instance).mockReturnValueOnce(deferred<InstanceSummary>().promise)
    const { wrapper } = setup({ family: 'instance', assetKey: 'gcp:instance:42' }, { getInstance, getRelated: vi.fn().mockResolvedValue(related()) })
    await flushPromises()
    expect(wrapper.text()).toContain('related-neighbour')
    useAuthStore().setUser({ id: 2 } as never)
    await flushPromises()
    expect(getInstance).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).not.toContain('observed-resource')
    expect(wrapper.text()).not.toContain('related-neighbour')
    wrapper.unmount()
  })
  it('sends no detail or related request on a signed-out mount', async () => {
    useAuthStore().setUser(null)
    const { wrapper, api } = setup({ family: 'instance', assetKey: 'gcp:instance:42' })
    await flushPromises()
    expect(api.getInstance).not.toHaveBeenCalled()
    expect(api.getRelated).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('observed-resource')
    useAuthStore().setUser({ id: 3 } as never)
    await flushPromises()
    expect(api.getInstance).toHaveBeenCalledOnce()
    expect(api.getRelated).toHaveBeenCalledOnce()
    wrapper.unmount()
  })
})
