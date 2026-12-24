import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import type { SyncRunSummary } from '@/types/assets'
import Index from '../Index.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const page = () => vi.fn().mockResolvedValue({ items: [], total: 0 })

function mountDashboard(permissions: string[], runs: SyncRunSummary[] = [], families: string[] | Error = ['instance', 'database']) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(permissions)
  const listRuns = vi.fn().mockResolvedValue({ items: runs, total: runs.length })
  const getScope = families instanceof Error
    ? vi.fn().mockRejectedValue(families)
    : vi.fn().mockResolvedValue({ has_read_grant: families.length > 0, families, can_create_account: false })
  const wrapper = mount(Index, { global: {
    plugins: [pinia],
    mocks: { $t: (key: string) => key },
    stubs: { 'router-link': { template: '<a><slot/></a>' } },
    provide: {
      cloudKeyApi: { list: page() }, kubeconfigApi: { list: page() }, sshKeyApi: { list: page() },
      assetsAccountApi: { list: page() }, assetsResourceApi: { listInstances: page(), listDatabases: page() },
      clusterApi: { list: page() }, dockerHostApi: { list: page() }, appsApplicationApi: { list: page() },
      assetsSyncApi: { listRuns }, auditApi: { list: page() }, assetsScopeApi: { get: getScope },
    },
  } })
  return { wrapper, listRuns, getScope }
}

beforeEach(() => setActivePinia(createPinia()))

describe('dashboard sync runs', () => {
  it.each([
    { codes: [], shown: false },
    { codes: ['assets:sync:read'], shown: false },
    { codes: ['assets:resource:read'], shown: false },
    { codes: ['assets:sync:read', 'assets:resource:read'], shown: true },
  ])('requests and shows sync runs only with every code ($codes)', async ({ codes, shown }) => {
    const { wrapper, listRuns } = mountDashboard(codes)
    await flushPromises()
    expect(listRuns).toHaveBeenCalledTimes(shown ? 1 : 0)
    expect(wrapper.find('#runs-title').exists()).toBe(shown)
    wrapper.unmount()
  })

  it('says no visible sync runs instead of never synced when none are visible', async () => {
    const { wrapper } = mountDashboard(['assets:sync:read', 'assets:resource:read'])
    await flushPromises()
    expect(wrapper.text()).toContain('dashboard.summary.no_visible_runs')
    expect(wrapper.text()).not.toContain('dashboard.summary.never')
    wrapper.unmount()
  })
})

describe('dashboard data scope hints', () => {
  const reader = ['credentials:cloud_key:read', 'assets:account:read', 'assets:resource:read']

  it('says a resource node is outside the data scope instead of asking for a sync', async () => {
    const { wrapper } = mountDashboard(reader, [], ['database'])
    await flushPromises()
    const instance = wrapper.findAll('.node').find(node => node.text().includes('dashboard.nodes.instance.label'))
    expect(instance?.text()).toContain('dashboard.map.out_of_scope')
    expect(instance?.text()).not.toContain('dashboard.nodes.instance.action')
    wrapper.unmount()
  })

  it('keeps the sync hint when the scope is unknown', async () => {
    const { wrapper } = mountDashboard(reader, [], new Error('down'))
    await flushPromises()
    expect(wrapper.text()).not.toContain('dashboard.map.out_of_scope')
    wrapper.unmount()
  })

  it('does not request the scope without a resource node', async () => {
    const { wrapper, getScope } = mountDashboard(['credentials:cloud_key:read'])
    await flushPromises()
    expect(getScope).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
