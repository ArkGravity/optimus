import { defineComponent, h, type PropType } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { MeApi } from '@/api/me'
import WorkspaceView from '@/components/layout/WorkspaceView.vue'
import { permissionDirective } from '@/directives/permission'
import { installGuards } from '@/router/guards'
import { staticRoutes } from '@/router/static-routes'
import { useAuthStore } from '@/stores/auth'
import type { AssetsScopeSummary } from '@/types/assets'
import menuContract from '@/test/fixtures/menu-contract.json'
import { listStubs, signedInPinia } from './components/__tests__/resource-list-contract'
import { inventorySections } from './sections'
import Inventory from './Inventory.vue'

const allFamilies = ['database', 'firewall', 'instance', 'network']
const summary = (families: string[]): AssetsScopeSummary => ({ has_read_grant: true, families, can_create_account: false })
const emptyPage = () => Promise.resolve({ items: [], total: 0 })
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
  'a-spin': { template: '<div class="spin"><slot/></div>' },
  'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
  'a-tooltip': { template: '<span><slot/></span>' },
  Search: { name: 'Search', template: '<p data-testid="search-section" />' },
  Changes: { name: 'Changes', template: '<p data-testid="changes-section" />' },
}
const components = { AButton: Button, AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination }

function resourceApi() {
  return {
    listVPCs: vi.fn(emptyPage), listStandaloneSubnets: vi.fn(emptyPage), listFirewalls: vi.fn(emptyPage),
    listInstances: vi.fn(emptyPage), listDatabases: vi.fn(emptyPage),
  }
}
function globals(router: Router, pinia: ReturnType<typeof signedInPinia>, api: ReturnType<typeof resourceApi>, families = allFamilies) {
  const i18n = createI18n({ legacy: false, locale: 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  return {
    plugins: [i18n, pinia, router],
    provide: {
      assetsScopeApi: { get: vi.fn().mockResolvedValue(summary(families)) },
      assetsResourceApi: api,
      assetsAccountApi: { list: vi.fn(emptyPage) },
      assetsSyncApi: { listRuns: vi.fn(emptyPage) },
    },
    directives: { permission: permissionDirective },
    components,
    stubs,
  }
}

const mounted: VueWrapper[] = []
beforeEach(() => { vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() }))) })
afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()); document.body.innerHTML = ''; vi.unstubAllGlobals() })

async function setup(path: string, options: { codes?: string[]; families?: string[] } = {}) {
  const pinia = signedInPinia(options.codes ?? ['assets:resource:read', 'assets:account:read'])
  const api = resourceApi()
  const router = createRouter({ history: createMemoryHistory(), routes: [
    ...inventorySections.map(section => ({ path: `/assets/inventory/${section.key}`, component: Inventory, meta: { assetsSection: section.key } })),
    { path: '/assets/inventory/network/:type(vpcs|subnets|firewalls)', component: Inventory, meta: { assetsSection: 'network' } },
  ] })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(WorkspaceView, { attachTo: document.body, global: globals(router, pinia, api, options.families) })
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, router, api, auth: useAuthStore() }
}

describe('inventory page sections', () => {
  it('lists five sections in the order search, compute, network, databases, changes', () => {
    expect(inventorySections.map(section => section.key)).toEqual(['search', 'compute', 'network', 'databases', 'changes'])
    for (const section of inventorySections) {
      expect(section.permissions).toEqual(['assets:resource:read'])
      expect(section.label).toBe(`menu.assets.${section.key}`)
    }
  })

  it('renders the instance list on compute without its own navigation', async () => {
    const { wrapper, api } = await setup('/assets/inventory/compute')
    expect(wrapper.find('nav').exists()).toBe(false)
    expect(api.listInstances).toHaveBeenCalledTimes(1)
    expect(api.listVPCs).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="no-family-scope"]').exists()).toBe(false)
  })

  it('tells a database-only user that compute is outside the scope', async () => {
    const { wrapper } = await setup('/assets/inventory/compute', { families: ['database'] })
    expect(wrapper.get('[data-testid="no-family-scope"]').text()).toContain('Your data scope does not include this resource type')
    // Compute keeps the PR 1 rule: an unknown scope leaves the list to the
    // server, so only the fetched summary replaces it.
    expect(wrapper.find('[data-row]').exists()).toBe(false)
  })

  it('opens databases for a database-only user and renders search and changes', async () => {
    const { wrapper, router, api } = await setup('/assets/inventory/databases', { families: ['database'] })
    expect(api.listDatabases).toHaveBeenCalledTimes(1)
    await router.push('/assets/inventory/search')
    await flushPromises()
    expect(wrapper.find('[data-testid="search-section"]').exists()).toBe(true)
    await router.push('/assets/inventory/changes')
    await flushPromises()
    expect(wrapper.find('[data-testid="changes-section"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="no-family-scope"]').exists()).toBe(false)
  })

  it('drops every section when resource read is revoked', async () => {
    const { wrapper, auth } = await setup('/assets/inventory/compute')
    expect(wrapper.find('[data-testid="no-family-scope"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('403')
    auth.setPermissions(['assets:account:read', 'assets:sync:read'])
    await flushPromises()
    expect(wrapper.find('[data-row]').exists()).toBe(false)
    expect(wrapper.find('.ant-pagination').exists()).toBe(false)
  })
})

// The full route table, guard and lazy Inventory: each old list URL lands on
// the section that now lists its family and renders that list.
describe('legacy list URLs in the mounted workspace', () => {
  const contractMenus = () => menuContract.menus.map((menu, index) => ({
    id: index + 1, code: menu.path === '/assets/inventory' ? 'assets.inventory' : menu.path === '/assets/sync' ? 'assets.sync' : menu.path,
    name: menu.path, path: menu.path, component: menu.component, icon: '', permission_code: menu.permission || undefined, sort_order: index, hidden: false,
  }))
  it.each([
    ['/assets/inventory/instances', '/assets/inventory/compute', 'listInstances', undefined],
    ['/assets/instances', '/assets/inventory/compute', 'listInstances', undefined],
    ['/assets/inventory/vpcs', '/assets/inventory/network/vpcs', 'listVPCs', 'vpcs'],
    ['/assets/vpcs', '/assets/inventory/network/vpcs', 'listVPCs', 'vpcs'],
    ['/assets/inventory/firewalls', '/assets/inventory/network/firewalls', 'listFirewalls', 'firewalls'],
    ['/assets/firewalls', '/assets/inventory/network/firewalls', 'listFirewalls', 'firewalls'],
    ['/assets/security-groups', '/assets/inventory/network/firewalls', 'listFirewalls', 'firewalls'],
    ['/assets/databases', '/assets/inventory/databases', 'listDatabases', undefined],
  ] as const)('%s renders the target section list', async (from, to, method, type) => {
    const pinia = signedInPinia(['assets:resource:read'])
    const auth = useAuthStore()
    auth.setActiveTokens('access', 'refresh')
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    const meApi = {
      get: vi.fn().mockResolvedValue({ id: 1, username: 'u' }),
      menus: vi.fn().mockResolvedValue(contractMenus()),
      permissions: vi.fn().mockResolvedValue(['assets:resource:read']),
    } as unknown as MeApi
    installGuards(router, meApi)
    await router.push(`${from}?provider=aws#h`)
    await router.isReady()
    const api = resourceApi()
    const wrapper = mount(WorkspaceView, { attachTo: document.body, global: globals(router, pinia, api) })
    mounted.push(wrapper)
    for (let i = 0; i < 5; i++) {
      await flushPromises()
      await new Promise(resolve => setTimeout(resolve, 0))
    }
    expect(router.currentRoute.value.fullPath).toBe(`${to}?provider=aws#h`)
    expect(api[method]).toHaveBeenCalledTimes(1)
    const others = (Object.keys(api) as Array<keyof typeof api>).filter(name => name !== method)
    for (const name of others) expect(api[name], name).not.toHaveBeenCalled()
    if (type) expect(wrapper.get(`[data-type="${type}"]`).attributes('aria-pressed')).toBe('true')
    else expect(wrapper.find('[data-testid="network-type"]').exists()).toBe(false)
  })
})
