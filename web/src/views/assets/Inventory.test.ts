import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { inventorySections } from './sections'
import Inventory from './Inventory.vue'

async function setup(permissions: string[] = ['assets:resource:read']) {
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
    stubs: { VPCs: true, Firewalls: true, Instances: true, Databases: true, Search: true, Changes: true, 'a-empty': true },
  } })
  return { wrapper, router, auth }
}

describe('inventory page sections', () => {
  it('renders the routed section without its own navigation', async () => {
    const { wrapper, router } = await setup()
    expect(wrapper.find('nav').exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'VPCs' }).exists()).toBe(true)
    await router.push('/assets/inventory/firewalls')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Firewalls' }).exists()).toBe(true)
    wrapper.unmount()
  })

  it('lists the six sections and keeps search and changes after databases', async () => {
    // Accounts and sync runs live in the Sync Center.
    expect(inventorySections.map(section => section.key)).toEqual(['vpcs', 'firewalls', 'instances', 'databases', 'search', 'changes'])
    for (const section of inventorySections) expect(section.permissions).toEqual(['assets:resource:read'])
    const { wrapper, router } = await setup(['assets:resource:read'])
    // The first readable section stays VPCs, not search.
    expect(wrapper.findComponent({ name: 'VPCs' }).exists()).toBe(true)
    expect(wrapper.findComponent({ name: 'Search' }).exists()).toBe(false)
    await router.push('/assets/inventory/search')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Search' }).exists()).toBe(true)
    await router.push('/assets/inventory/changes')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Changes' }).exists()).toBe(true)
    expect(wrapper.find('[data-testid="no-family-scope"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('drops every section when resource read is revoked', async () => {
    const { wrapper, auth } = await setup(['assets:resource:read'])
    expect(wrapper.findComponent({ name: 'VPCs' }).exists()).toBe(true)
    auth.setPermissions(['assets:account:read', 'assets:sync:read'])
    await flushPromises()
    expect(wrapper.findComponent({ name: 'VPCs' }).exists()).toBe(false)
    wrapper.unmount()
  })
})
