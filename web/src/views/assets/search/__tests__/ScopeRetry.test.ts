import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import type { MeUser } from '@/types/api'
import type { AssetsScopeSummary, SearchResponse } from '@/types/assets'
import type { SearchParams } from '@/api/assets/search'
import { listStubs } from '../../components/__tests__/resource-list-contract'
import { inventorySections } from '../../sections'
import Inventory from '../../Inventory.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key, te: () => false }) }))

const mounted: VueWrapper[] = []
beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

describe('search behind the inventory scope owner', () => {
  it('shows a failed scope lookup with a retry and searches only after a fresh summary', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    // The scope owner sends nothing without a signed-in user.
    useAuthStore().setUser({ id: 1, username: 'reader' } as MeUser)
    useAuthStore().setPermissions(['assets:resource:read'])
    const summary: AssetsScopeSummary = { has_read_grant: true, families: ['instance', 'network'], can_create_account: false }
    const scopeGet = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValue(summary)
    const search = vi.fn<(params: SearchParams) => Promise<SearchResponse>>().mockResolvedValue({ items: [], total: 0, match: 'text' })
    const router = createRouter({ history: createMemoryHistory(), routes: inventorySections.map(section => ({ path: `/assets/inventory/${section.key}`, component: Inventory, meta: { assetsSection: section.key } })) })
    await router.push({ path: '/assets/inventory/search', query: { q: 'web' } })
    await router.isReady()
    const wrapper = mount(Inventory, { attachTo: document.body, global: {
      plugins: [pinia, router], mocks: { $t: (key: string) => key },
      provide: { assetsScopeApi: { get: scopeGet }, assetsSearchApi: { searchAssets: search }, assetsAccountApi: { list: vi.fn() } },
      components: { AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination, AButton: Button },
      stubs: {
        ...listStubs, Accounts: true, VPCs: true, Firewalls: true, Instances: true, Databases: true, SyncRuns: true,
        'a-alert': { props: ['message'], template: '<div role="alert">{{ message }}<slot name="action" /></div>' },
        'a-tooltip': { template: '<span><slot/></span>' }, 'a-empty': { props: ['description'], template: '<p data-testid="empty">{{ description }}</p>' },
      },
    } })
    mounted.push(wrapper)
    await flushPromises()

    expect(scopeGet).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="search-scope-error"]').text()).toContain('assets.search.scope_failed')
    expect(search).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid^="group-"]').exists()).toBe(false)

    await wrapper.get('[data-testid="search-scope-retry"]').trigger('click')
    await flushPromises()
    expect(scopeGet).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="search-scope-error"]').exists()).toBe(false)
    expect(search.mock.calls.map(call => call[0].family).sort()).toEqual(['instance', 'subnet', 'vpc'])
    expect(search).toHaveBeenCalledWith({ family: 'instance', q: 'web', page: 1, size: 10 })
    expect(wrapper.findAll('[data-testid^="group-"]').map(node => node.attributes('data-testid'))).toEqual(['group-instance', 'group-vpc', 'group-subnet'])
  })
})
