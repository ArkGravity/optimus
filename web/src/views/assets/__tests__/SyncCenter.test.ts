import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import type { AssetsScopeSummary } from '@/types/assets'
import type { MeUser } from '@/types/api'
import SyncCenter from '../SyncCenter.vue'
import SyncRunsList from '../sync-runs/List.vue'
import SyncRoundsList from '../sync-rounds/List.vue'
import { syncSections } from '../sections'

const noScope: AssetsScopeSummary = { has_read_grant: false, families: [], can_create_account: false }
const fullScope: AssetsScopeSummary = { has_read_grant: true, families: ['database', 'firewall', 'instance', 'network'], can_create_account: true }

async function setup(permissions: string[], summary: AssetsScopeSummary, path = '/assets/sync') {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setUser({ id: 1, username: 'reader' } as MeUser)
  useAuthStore().setPermissions(permissions)
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/assets/sync', component: SyncCenter },
    ...syncSections.map(section => ({ path: `/assets/sync/${section.key}`, component: SyncCenter, meta: { syncSection: section.key } })),
    { path: '/system/data-policies', component: { template: '<div/>' } },
  ] })
  await router.push(path)
  await router.isReady()
  const scopeApi = { get: vi.fn().mockResolvedValue(summary) }
  const wrapper = mount(SyncCenter, { global: {
    plugins: [pinia, router], mocks: { $t: (key: string) => key },
    provide: { assetsScopeApi: scopeApi },
    directives: { permission: permissionDirective },
    stubs: {
      Accounts: true, SyncRuns: true, SyncRounds: true,
      'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
      'a-alert': { template: '<div class="alert"><slot name="message"/></div>' },
    },
  } })
  await flushPromises()
  return { wrapper, router, scopeApi }
}

describe('sync center', () => {
  it('declares accounts, rounds then runs, with rounds and runs needing both sync and resource read', () => {
    expect(syncSections.map(section => section.key)).toEqual(['accounts', 'rounds', 'runs'])
    expect(syncSections[0]).toEqual({ key: 'accounts', label: 'menu.assets.cloud_accounts', permissions: ['assets:account:read'] })
    expect(syncSections[1]).toEqual({ key: 'rounds', label: 'menu.assets.sync_rounds', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true })
    expect(syncSections[2]).toEqual({ key: 'runs', label: 'menu.assets.sync_runs', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true })
  })

  it('opens accounts for an account-only user and keeps the list beneath the no-scope notice', async () => {
    const { wrapper } = await setup(['assets:account:read'], noScope)
    expect(wrapper.get('[data-testid="no-asset-scope"]').text()).toContain('assets.scope.none')
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(true)
    expect(wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    [['system:data_policy:read'], false],
    [['system:data_policy:write'], false],
    [['system:data_policy:read', 'system:data_policy:write'], true],
  ])('offers the data policy link only with both policy codes (%s)', async (codes, visible) => {
    const { wrapper } = await setup(['assets:account:read', ...codes], noScope, '/assets/sync/accounts')
    expect(wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(visible)
    wrapper.unmount()
  })

  it('keeps account-only access to the scope; sign-out sends nothing; re-entry loads once', async () => {
    const { wrapper, scopeApi } = await setup(['assets:account:read'], noScope)
    expect(scopeApi.get).toHaveBeenCalledTimes(1)
    const auth = useAuthStore()
    auth.setPermissions(['assets:sync:read'])
    await flushPromises()
    expect(scopeApi.get).toHaveBeenCalledTimes(1)
    auth.reset()
    await flushPromises()
    expect(scopeApi.get).toHaveBeenCalledTimes(1)
    auth.setUser({ id: 1, username: 'reader' } as MeUser)
    auth.setPermissions(['assets:account:read'])
    await flushPromises()
    expect(scopeApi.get).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('shows no notice when a read grant exists', async () => {
    const { wrapper } = await setup(['assets:account:read'], fullScope)
    expect(wrapper.find('[data-testid="no-asset-scope"]').exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(true)
    wrapper.unmount()
  })

  it('renders the sync runs list in the runs section', async () => {
    const { wrapper } = await setup(['assets:sync:read', 'assets:resource:read'], fullScope, '/assets/sync/runs')
    expect(wrapper.findComponent(SyncRunsList).exists()).toBe(true)
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders the rounds list in the rounds section', async () => {
    const { wrapper } = await setup(['assets:sync:read', 'assets:resource:read'], fullScope, '/assets/sync/rounds')
    expect(wrapper.findComponent(SyncRoundsList).exists()).toBe(true)
    expect(wrapper.findComponent(SyncRunsList).exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the no-scope notice instead of rounds without a read grant', async () => {
    const { wrapper } = await setup(['assets:sync:read', 'assets:resource:read'], noScope, '/assets/sync/rounds')
    expect(wrapper.find('[data-testid="no-asset-scope"]').exists()).toBe(true)
    expect(wrapper.findComponent(SyncRoundsList).exists()).toBe(false)
    wrapper.unmount()
  })

  it('lands on rounds when accounts are not readable and denies an unreadable section', async () => {
    const { wrapper, router } = await setup(['assets:sync:read', 'assets:resource:read'], fullScope)
    expect(wrapper.findComponent(SyncRoundsList).exists()).toBe(true)
    await router.push('/assets/sync/accounts')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(false)
    expect(wrapper.text()).toContain('errors.403_title')
    wrapper.unmount()
  })
})
