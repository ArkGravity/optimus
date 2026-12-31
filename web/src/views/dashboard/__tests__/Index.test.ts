import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import type { SyncRoundSummary, SyncRunSummary } from '@/types/assets'
import Index from '../Index.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const page = () => vi.fn().mockResolvedValue({ items: [], total: 0 })

function roundSummary(patch: Partial<SyncRoundSummary> = {}): SyncRoundSummary {
  return {
    as_of: '2026-12-25T10:00:00Z', accounts: 0, missing: 0, legacy: 0, prior_revision: 0,
    failed: 0, partial: 0, running: 0, complete: 0, progress: { succeeded: 0, planned: 0 },
    newest_complete_at: null, oldest_complete_at: null, ...patch,
  }
}

function mountDashboard(permissions: string[], runs: SyncRunSummary[] = [], families: string[] | Error = ['instance', 'database'], summary: SyncRoundSummary | Error = roundSummary()) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(permissions)
  const listRuns = vi.fn().mockResolvedValue({ items: runs, total: runs.length })
  const getRoundSummary = summary instanceof Error ? vi.fn().mockRejectedValue(summary) : vi.fn().mockResolvedValue(summary)
  const getScope = families instanceof Error
    ? vi.fn().mockRejectedValue(families)
    : vi.fn().mockResolvedValue({ has_read_grant: families.length > 0, families, can_create_account: false })
  const wrapper = mount(Index, { global: {
    plugins: [pinia],
    mocks: { $t: (key: string) => key },
    stubs: { 'router-link': { props: ['to'], template: '<a :href="to"><slot/></a>' } },
    provide: {
      cloudKeyApi: { list: page() }, kubeconfigApi: { list: page() }, sshKeyApi: { list: page() },
      assetsAccountApi: { list: page() }, assetsResourceApi: { listInstances: page(), listDatabases: page() },
      clusterApi: { list: page() }, dockerHostApi: { list: page() }, appsApplicationApi: { list: page() },
      assetsSyncApi: { listRuns, getRoundSummary }, auditApi: { list: page() }, assetsScopeApi: { get: getScope },
    },
  } })
  return { wrapper, listRuns, getRoundSummary, getScope }
}

beforeEach(() => setActivePinia(createPinia()))

describe('dashboard sync runs', () => {
  it.each([
    { codes: [], shown: false },
    { codes: ['assets:sync:read'], shown: false },
    { codes: ['assets:resource:read'], shown: false },
    { codes: ['assets:sync:read', 'assets:resource:read'], shown: true },
  ])('requests and shows sync runs only with every code ($codes)', async ({ codes, shown }) => {
    const { wrapper, listRuns, getRoundSummary } = mountDashboard(codes)
    await flushPromises()
    expect(listRuns).toHaveBeenCalledTimes(shown ? 1 : 0)
    expect(getRoundSummary).toHaveBeenCalledTimes(shown ? 1 : 0)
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

  it('takes freshness from the round summary, not the newest feed run', async () => {
    const success = {
      id: 9, cloud_account_id: 3, cloud_account_name: 'prod', provider: 'aws', resource_type: 'instance', location_type: 'region',
      location: 'eu-west-1', region: 'eu-west-1', scope_revision: 1, started_at: '2026-12-25T09:00:00Z', finished_at: '2026-12-25T09:01:00Z',
      status: 'success', state: 'success', parent_run_id: 8, items_seen: 4, items_softdeleted: 0, trigger: 'cron',
    } as SyncRunSummary
    const { wrapper } = mountDashboard(['assets:sync:read', 'assets:resource:read'], [success], [], roundSummary({ accounts: 2, complete: 1, failed: 1 }))
    await flushPromises()
    const sub = wrapper.get('.overview-sub')
    expect(sub.classes()).toContain('overview-sub--failed')
    expect(sub.text()).toContain('dashboard.summary.failed')
    expect(wrapper.text()).not.toContain('dashboard.summary.synced')
    wrapper.unmount()
  })

  it('names each feed run state in text, not by colour alone', async () => {
    const run = (id: number, state: SyncRunSummary['state']) => ({
      id, cloud_account_id: 3, cloud_account_name: 'prod', provider: 'aws', resource_type: 'instance', location_type: 'region',
      location: 'eu-west-1', region: 'eu-west-1', scope_revision: 1, started_at: '2026-12-25T09:00:00Z',
      status: state === 'interrupted' ? 'running' : 'success', state, parent_run_id: 8, items_seen: 0, items_softdeleted: 0, trigger: 'cron',
    }) as SyncRunSummary
    const { wrapper } = mountDashboard(['assets:sync:read', 'assets:resource:read'], [run(1, 'interrupted'), run(2, 'success')])
    await flushPromises()
    const [interrupted, success] = wrapper.findAll('.feed-row')
    expect(interrupted!.get('.status-dot').attributes('aria-hidden')).toBe('true')
    expect(interrupted!.get('.feed-state').text()).toBe('assets.sync.run_state.interrupted')
    expect(interrupted!.get('.feed-state').classes()).toContain('feed-state--interrupted')
    expect(success!.get('.feed-state').text()).toBe('assets.sync.run_state.success')
    wrapper.unmount()
  })

  it('shows no freshness sentence when the summary request fails', async () => {
    const { wrapper } = mountDashboard(['assets:sync:read', 'assets:resource:read'], [], [], new Error('down'))
    await flushPromises()
    expect(wrapper.find('.overview-sub').exists()).toBe(false)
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

describe('dashboard estate links', () => {
  const nodeLink = (wrapper: ReturnType<typeof mount>, label: string) =>
    wrapper.findAll('a.node').find(node => node.text().includes(label))

  it('links a resource reader\'s instance and database nodes to the Overview', async () => {
    const { wrapper } = mountDashboard(['assets:resource:read'])
    await flushPromises()
    expect(nodeLink(wrapper, 'dashboard.nodes.instance.label')?.attributes('href')).toBe('/assets/overview')
    expect(nodeLink(wrapper, 'dashboard.nodes.database.label')?.attributes('href')).toBe('/assets/overview')
    wrapper.unmount()
  })

  it('links an account-only reader\'s Cloud Accounts to the Sync Center and nothing to the Overview', async () => {
    const { wrapper } = mountDashboard(['assets:account:read'])
    await flushPromises()
    expect(wrapper.findAll('a.node').map(node => node.attributes('href'))).toEqual(['/assets/sync/accounts'])
    expect(nodeLink(wrapper, 'dashboard.nodes.cloud_account.label')?.attributes('href')).toBe('/assets/sync/accounts')
    expect(wrapper.find('a[href="/assets/overview"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
