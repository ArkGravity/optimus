import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import type { SyncRunSummary } from '@/types/assets'
import Index from '../Index.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const page = () => vi.fn().mockResolvedValue({ items: [], total: 0 })

function mountDashboard(permissions: string[], runs: SyncRunSummary[] = []) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(permissions)
  const listRuns = vi.fn().mockResolvedValue({ items: runs, total: runs.length })
  const wrapper = mount(Index, { global: {
    plugins: [pinia],
    mocks: { $t: (key: string) => key },
    stubs: { 'router-link': { template: '<a><slot/></a>' } },
    provide: {
      cloudKeyApi: { list: page() }, kubeconfigApi: { list: page() }, sshKeyApi: { list: page() },
      assetsAccountApi: { list: page() }, assetsResourceApi: { listInstances: page(), listDatabases: page() },
      clusterApi: { list: page() }, dockerHostApi: { list: page() }, appsApplicationApi: { list: page() },
      assetsSyncApi: { listRuns }, auditApi: { list: page() },
    },
  } })
  return { wrapper, listRuns }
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
