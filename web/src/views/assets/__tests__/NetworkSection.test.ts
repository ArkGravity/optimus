import { defineComponent, h, type PropType } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import WorkspaceView from '@/components/layout/WorkspaceView.vue'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import type { MeUser } from '@/types/api'
import type { AssetsScopeSummary } from '@/types/assets'
import { listStubs, pending, signedInPinia } from '../components/__tests__/resource-list-contract'
import Inventory from '../Inventory.vue'
import { sectionRouteMeta } from '@/utils/section-access'
import { inventorySections, networkLanding, networkTypes } from '../sections'

const NETWORK = '/assets/inventory/network'
const allFamilies = ['database', 'firewall', 'instance', 'network']
const summary = (families: string[], hasReadGrant = true): AssetsScopeSummary => ({ has_read_grant: hasReadGrant, families, can_create_account: false })

// The type switch as buttons, so a click emits the change the real
// segmented control emits.
const Segmented = defineComponent({
  props: { value: { type: String, default: undefined }, options: { type: Array as PropType<Array<{ value: string; label: string }>>, default: () => [] } },
  emits: ['change'],
  setup(props, { emit }) {
    return () => h('div', { 'data-testid': 'network-type' }, props.options.map(option => h('button', { 'data-type': option.value, 'aria-pressed': String(option.value === props.value), onClick: () => emit('change', option.value) }, option.label)))
  },
})
const stubs = {
  ...listStubs,
  'a-segmented': Segmented,
  'a-spin': { template: '<div class="spin" data-testid="spin"><slot/></div>' },
  'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
  'a-alert': { props: ['message'], template: '<div class="alert"><p role="alert">{{ message }}</p><slot name="action" /></div>' },
  'a-tooltip': { template: '<span><slot/></span>' },
}
const components = { AButton: Button, AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination }

const mounted: VueWrapper[] = []
beforeEach(() => { vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() }))) })
afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()); document.body.innerHTML = ''; vi.unstubAllGlobals() })

const emptyPage = () => Promise.resolve({ items: [], total: 0 })
async function open(href: string, options: { get?: ReturnType<typeof vi.fn>; codes?: string[]; locale?: 'en-US' | 'zh-CN' } = {}) {
  const pinia = signedInPinia(options.codes ?? ['assets:resource:read', 'assets:account:read'])
  const auth = useAuthStore()
  const get = options.get ?? vi.fn().mockResolvedValue(summary(allFamilies))
  const api = {
    listVPCs: vi.fn(emptyPage), listStandaloneSubnets: vi.fn(emptyPage), listFirewalls: vi.fn(emptyPage),
    listInstances: vi.fn(emptyPage), listDatabases: vi.fn(emptyPage),
  }
  const router: Router = createRouter({ history: createMemoryHistory(), routes: [
    ...inventorySections.map(section => ({ path: `/assets/inventory/${section.key}`, component: Inventory, meta: { ...sectionRouteMeta(section), assetsSection: section.key } })),
    { path: '/assets/inventory/network/:type(vpcs|subnets|firewalls)', component: Inventory, meta: { assetsSection: 'network' } },
    { path: '/system/data-policies', component: { render: () => h('p', 'policies') } },
  ] })
  await router.push(href)
  await router.isReady()
  const replace = vi.spyOn(router, 'replace')
  const i18n = createI18n({ legacy: false, locale: options.locale ?? 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const wrapper = mount(WorkspaceView, { attachTo: document.body, global: {
    plugins: [i18n, pinia, router],
    provide: {
      assetsScopeApi: { get },
      assetsResourceApi: api,
      assetsAccountApi: { list: vi.fn(emptyPage) },
      assetsSyncApi: { listRuns: vi.fn(emptyPage) },
    },
    directives: { permission: permissionDirective },
    components,
    stubs,
  } })
  mounted.push(wrapper)
  await flushPromises()
  const listCalls = () => api.listVPCs.mock.calls.length + api.listStandaloneSubnets.mock.calls.length + api.listFirewalls.mock.calls.length
  return { wrapper, router, replace, get, api, auth, i18n, listCalls }
}
const path = (router: Router) => router.currentRoute.value.fullPath

describe('networkLanding', () => {
  it('picks the first type in scope, else vpcs', () => {
    expect(networkTypes.map(type => type.key)).toEqual(['vpcs', 'subnets', 'firewalls'])
    expect(networkLanding(['firewall'])).toBe('firewalls')
    expect(networkLanding(allFamilies)).toBe('vpcs')
    expect(networkLanding(['network'])).toBe('vpcs')
    expect(networkLanding(['instance'])).toBe('vpcs')
    expect(networkLanding([])).toBe('vpcs')
    expect(networkLanding(null)).toBe('vpcs')
  })
})

describe('network section landing', () => {
  it('landing waits, falls back and drops stale landings: no list request while pending', async () => {
    const scope = pending<AssetsScopeSummary>()
    const { wrapper, router, listCalls } = await open(NETWORK, { get: vi.fn().mockReturnValue(scope.promise) })
    expect(wrapper.find('[data-testid="network-scope-pending"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="network-type"]').exists()).toBe(true)
    expect(listCalls()).toBe(0)
    expect(path(router)).toBe(NETWORK)
  })

  it('lands a firewall-only scope on firewalls', async () => {
    const { router, api } = await open(`${NETWORK}?x=1#h`, { get: vi.fn().mockResolvedValue(summary(['firewall'])) })
    expect(path(router)).toBe(`${NETWORK}/firewalls?x=1#h`)
    expect(api.listFirewalls).toHaveBeenCalledTimes(1)
    expect(api.listVPCs).not.toHaveBeenCalled()
  })

  it('lands a full scope on vpcs', async () => {
    const { router, api, listCalls } = await open(NETWORK)
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
    expect(api.listVPCs).toHaveBeenCalledTimes(1)
    expect(listCalls()).toBe(1)
  })

  it.each(['en-US', 'zh-CN'] as const)('lands an instance-only scope on vpcs with the family text (%s), no request and a working switch', async locale => {
    const { wrapper, router, listCalls, i18n } = await open(NETWORK, { get: vi.fn().mockResolvedValue(summary(['instance'])), locale })
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
    const familyNone = { 'en-US': 'Your data scope does not include this resource type', 'zh-CN': '当前数据范围不包含该资源类型' }
    expect(wrapper.get('[data-testid="no-family-scope"]').text()).toContain(familyNone[locale])
    const other = locale === 'en-US' ? 'zh-CN' : 'en-US'
    i18n.global.locale.value = other
    await flushPromises()
    expect(wrapper.get('[data-testid="no-family-scope"]').text()).toContain(familyNone[other])
    expect(listCalls()).toBe(0)
    await wrapper.get('[data-type="firewalls"]').trigger('click')
    await flushPromises()
    expect(path(router)).toBe(`${NETWORK}/firewalls`)
    expect(wrapper.find('[data-testid="no-family-scope"]').exists()).toBe(true)
    expect(listCalls()).toBe(0)
  })

  it('lands a scope without a read grant on vpcs with the no-scope text and the switch', async () => {
    const { wrapper, router, listCalls } = await open(NETWORK, { get: vi.fn().mockResolvedValue(summary([], false)) })
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
    expect(wrapper.get('[data-testid="no-asset-scope"]').text()).toContain('No asset scope has been granted yet')
    expect(wrapper.find('[data-testid="network-type"]').exists()).toBe(true)
    expect(listCalls()).toBe(0)
  })

  it('shows the scope retry after a failure and still lands on vpcs', async () => {
    const get = vi.fn().mockRejectedValue(new Error('down'))
    const { wrapper, router, api } = await open(NETWORK, { get })
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
    expect(wrapper.get('[data-testid="network-scope-error"]').text()).toContain('Could not load your asset data scope.')
    // The server still scopes the rows, so the list is mounted below.
    expect(api.listVPCs).toHaveBeenCalledTimes(1)
    const calls = get.mock.calls.length
    await wrapper.get('[data-testid="network-scope-retry"]').trigger('click')
    await flushPromises()
    expect(get.mock.calls.length).toBe(calls + 1)
  })

  it.each(['success', 'error'] as const)('drops a delayed %s after the user pushed compute', async outcome => {
    const first = pending<AssetsScopeSummary>()
    const get = vi.fn().mockReturnValueOnce(first.promise).mockResolvedValue(summary(allFamilies))
    const { router, replace } = await open(NETWORK, { get })
    await router.push('/assets/inventory/compute')
    await flushPromises()
    replace.mockClear()
    if (outcome === 'success') first.resolve(summary(['firewall']))
    else first.reject(new Error('late'))
    await flushPromises()
    expect(replace).not.toHaveBeenCalled()
    expect(path(router)).toBe('/assets/inventory/compute')
  })

  it('discards the old summary on an identity swap with the same codes', async () => {
    const first = pending<AssetsScopeSummary>()
    const second = pending<AssetsScopeSummary>()
    const get = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise).mockResolvedValue(summary(allFamilies))
    const { router, auth, listCalls } = await open(NETWORK, { get })
    auth.setUser({ id: 2, username: 'other' } as MeUser)
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(2)
    first.resolve(summary(['firewall']))
    await flushPromises()
    expect(path(router)).toBe(NETWORK)
    expect(listCalls()).toBe(0)
    second.resolve(summary(allFamilies))
    await flushPromises()
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
  })

  it('sends nothing when read is revoked while the scope is pending', async () => {
    const first = pending<AssetsScopeSummary>()
    const get = vi.fn().mockReturnValueOnce(first.promise).mockResolvedValue(summary(allFamilies))
    const { router, auth, listCalls, replace } = await open(NETWORK, { get })
    auth.setPermissions(['assets:account:read'])
    await flushPromises()
    first.resolve(summary(allFamilies))
    await flushPromises()
    expect(listCalls()).toBe(0)
    expect(replace).not.toHaveBeenCalled()
    expect(path(router)).toBe(NETWORK)
  })

  it('revocation, sign-out and re-entry: neither a scope nor a list request without access', async () => {
    const { router, auth, get, listCalls } = await open(NETWORK)
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
    // The landing opens the type route; count from the settled page.
    const scopeCalls = get.mock.calls.length
    expect(listCalls()).toBe(1)
    auth.setPermissions(['assets:account:read'])
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(scopeCalls)
    expect(listCalls()).toBe(1)
    auth.setPermissions(['assets:resource:read', 'assets:account:read'])
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(scopeCalls + 1)
    expect(listCalls()).toBe(2)
    auth.reset()
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(scopeCalls + 1)
    expect(listCalls()).toBe(2)
    auth.setUser({ id: 1, username: 'reader' } as MeUser)
    auth.setPermissions(['assets:resource:read', 'assets:account:read'])
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(scopeCalls + 2)
    expect(listCalls()).toBe(3)
  })

  it('applies nothing after unmount while pending', async () => {
    const first = pending<AssetsScopeSummary>()
    const { wrapper, replace, listCalls } = await open(NETWORK, { get: vi.fn().mockReturnValueOnce(first.promise) })
    wrapper.unmount()
    mounted.splice(0)
    first.resolve(summary(['firewall']))
    await flushPromises()
    // The router itself resets when its last app unmounts; only a landing
    // replace would show that something was applied.
    expect(replace).not.toHaveBeenCalled()
    expect(listCalls()).toBe(0)
  })
})

describe('network type URLs', () => {
  it('requests firewalls only after a pending scope resolves', async () => {
    const scope = pending<AssetsScopeSummary>()
    const { api, listCalls } = await open(`${NETWORK}/firewalls`, { get: vi.fn().mockReturnValue(scope.promise) })
    expect(listCalls()).toBe(0)
    scope.resolve(summary(allFamilies))
    await flushPromises()
    expect(api.listFirewalls).toHaveBeenCalledTimes(1)
    expect(listCalls()).toBe(1)
  })

  it('sends no request when the scope excludes firewalls', async () => {
    const { wrapper, listCalls } = await open(`${NETWORK}/firewalls`, { get: vi.fn().mockResolvedValue(summary(['network', 'instance'])) })
    expect(wrapper.find('[data-testid="no-family-scope"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(false)
    expect(listCalls()).toBe(0)
  })

  it('offers the data policy link to policy readers and writers', async () => {
    const { wrapper } = await open(`${NETWORK}/firewalls`, {
      get: vi.fn().mockResolvedValue(summary(['network'])),
      codes: ['assets:resource:read', 'system:data_policy:read', 'system:data_policy:write'],
    })
    expect(JSON.parse(wrapper.get('[data-testid="configure-data-policies"]').attributes('data-to')!)).toBe('/system/data-policies')
  })

  it.each([['subnets', 'listStandaloneSubnets'], ['vpcs', 'listVPCs'], ['firewalls', 'listFirewalls']] as const)('mounts the %s list', async (type, method) => {
    const { wrapper, api, listCalls } = await open(`${NETWORK}/${type}`)
    expect(api[method]).toHaveBeenCalledTimes(1)
    expect(listCalls()).toBe(1)
    expect(wrapper.get(`[data-type="${type}"]`).attributes('aria-pressed')).toBe('true')
  })
})

// Each type has its own route path, so WorkspaceView gives it its own
// PageSession and retained filters.
describe('network types in the workspace', () => {
  const qInput = (wrapper: VueWrapper) => wrapper.get<HTMLInputElement>('[data-testid="q"] input, input[data-testid="q"]')
  it('restores the vpcs filter after a round trip through subnets, which starts clean', async () => {
    const { wrapper, router, api } = await open(`${NETWORK}/vpcs`)
    await qInput(wrapper).setValue('prod')
    await flushPromises()
    expect((api.listVPCs.mock.lastCall as unknown[] | undefined)?.[0]).toMatchObject({ q: 'prod' })
    await wrapper.get('[data-type="subnets"]').trigger('click')
    await flushPromises()
    expect(path(router)).toBe(`${NETWORK}/subnets`)
    expect(api.listStandaloneSubnets.mock.calls).toEqual([[{ page: 1, size: 20 }]])
    expect(qInput(wrapper).element.value).toBe('')
    await wrapper.get('[data-type="vpcs"]').trigger('click')
    await flushPromises()
    expect(path(router)).toBe(`${NETWORK}/vpcs`)
    expect(qInput(wrapper).element.value).toBe('prod')
    expect((api.listVPCs.mock.lastCall as unknown[] | undefined)?.[0]).toMatchObject({ q: 'prod' })
  })

  it('renders the type labels in both locales', async () => {
    const { wrapper, i18n } = await open(`${NETWORK}/subnets`)
    const labels = () => wrapper.findAll('[data-type]').map(node => node.text())
    expect(labels()).toEqual(['VPCs', 'Subnets', 'Firewalls'])
    i18n.global.locale.value = 'zh-CN'
    await flushPromises()
    expect(labels()).toEqual(['VPC', '子网', '防火墙'])
  })
})
