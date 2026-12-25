import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { canOpenSection } from '@/utils/section-access'
import { inventoryPermissions, inventorySections } from './sections'
import Inventory from './Inventory.vue'

async function setup(permissions: string[] = [...inventoryPermissions]) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setPermissions(permissions)
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/assets/inventory', component: Inventory },
    ...inventorySections.map(section => ({ path: `/assets/inventory/${section.key}`, component: Inventory, meta: { assetsSection: section.key } })),
  ] })
  await router.push('/assets/inventory')
  await router.isReady()
  const wrapper = mount(Inventory, { global: {
    plugins: [pinia, router], mocks: { $t: (key: string) => key },
    provide: { assetsScopeApi: { get: () => Promise.resolve({ has_read_grant: true, families: ['database', 'firewall', 'instance', 'network'], can_create_account: false }) } },
    stubs: { Accounts: true, VPCs: true, Firewalls: true, Instances: true, Databases: true, Search: true, SyncRuns: true, 'a-empty': true },
  } })
  return { wrapper, router, auth }
}

describe('inventory page sections', () => {
  it('renders the routed section without its own navigation', async () => {
    const { wrapper, router } = await setup()
    expect(wrapper.find('nav').exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(true)
    await router.push('/assets/inventory/firewalls')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Firewalls' }).exists()).toBe(true)
    wrapper.unmount()
  })

  it('appends search after databases without changing the default landing', async () => {
    expect(inventorySections.map(section => section.key)).toEqual(['accounts', 'vpcs', 'firewalls', 'instances', 'databases', 'search', 'sync-runs'])
    expect(inventorySections.find(section => section.key === 'search')).toEqual({ key: 'search', label: 'menu.assets.search', permissions: ['assets:resource:read'] })
    const { wrapper, router } = await setup(['assets:resource:read'])
    // The first readable section stays VPCs, not search.
    expect(wrapper.findComponent({ name: 'VPCs' }).exists()).toBe(true)
    expect(wrapper.findComponent({ name: 'Search' }).exists()).toBe(false)
    await router.push('/assets/inventory/search')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Search' }).exists()).toBe(true)
    wrapper.unmount()
  })

  it('opens the first allowed section and drops a revoked section immediately', async () => {
    const { wrapper, router, auth } = await setup(['assets:sync:read', 'assets:resource:read'])
    expect(wrapper.findComponent({ name: 'VPCs' }).exists()).toBe(true)
    await router.push('/assets/inventory/accounts')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(false)
    await router.push('/assets/inventory/sync-runs')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'SyncRuns' }).exists()).toBe(true)
    // Sync runs need both codes: dropping resource read hides the section.
    auth.setPermissions(['assets:sync:read'])
    await flushPromises()
    expect(wrapper.findComponent({ name: 'SyncRuns' }).exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { codes: [], visible: false },
    { codes: ['assets:sync:read'], visible: false },
    { codes: ['assets:resource:read'], visible: false },
    { codes: ['assets:sync:read', 'assets:resource:read'], visible: true },
  ])('opens sync runs only with every code ($codes)', async ({ codes, visible }) => {
    const { wrapper, router } = await setup(codes)
    expect(inventorySections.filter(section => canOpenSection(section, codes)).some(section => section.key === 'sync-runs')).toBe(visible)
    // The default entry never falls on sync runs without both codes.
    expect(wrapper.findComponent({ name: 'SyncRuns' }).exists()).toBe(false)
    await router.push('/assets/inventory/sync-runs')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'SyncRuns' }).exists()).toBe(visible)
    wrapper.unmount()
  })
})
