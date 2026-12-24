import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it } from 'vitest'
import { useAuthStore } from '@/stores/auth'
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
    provide: { assetsScopeApi: { get: () => Promise.resolve({ has_read_grant: true, families: [], can_create_account: false }) } },
    stubs: { Accounts: true, VPCs: true, Firewalls: true, Instances: true, Databases: true, SyncRuns: true, 'a-empty': true },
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

  it('opens the first allowed section and drops a revoked section immediately', async () => {
    const { wrapper, router, auth } = await setup(['assets:sync:read'])
    expect(wrapper.findComponent({ name: 'SyncRuns' }).exists()).toBe(true)
    await router.push('/assets/inventory/accounts')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(false)
    auth.setPermissions([])
    await flushPromises()
    expect(wrapper.findComponent({ name: 'SyncRuns' }).exists()).toBe(false)
    wrapper.unmount()
  })
})
