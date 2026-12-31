/* eslint-disable vue/one-component-per-file, vue/require-prop-types */
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, inject, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import { BizError } from '@/utils/http-error'
import type { MeUser } from '@/types/api'
import type { AssetsScopeSummary } from '@/types/assets'
import Inventory from '../Inventory.vue'
import SyncCenter from '../SyncCenter.vue'
import { inventorySections, syncSections } from '../sections'
import { assetsScopeKey, assetsScopeStatusKey, type AssetsScopeStatus } from '../scope'
import List from '../cloud-accounts/List.vue'
import AssetDetail from '../components/AssetDetail.vue'
import { instance } from '../components/__tests__/fixtures'
import { resourceEmptyKey } from '../components/use-asset-list'
import InstancesList from '../instances/List.vue'
import Dashboard from '@/views/dashboard/Index.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key, te: () => false }) }))
const { success, showError } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))

const fullScope: AssetsScopeSummary = { has_read_grant: true, families: ['database', 'firewall', 'instance', 'network'], can_create_account: true }
const noScope: AssetsScopeSummary = { has_read_grant: false, families: [], can_create_account: false }

beforeEach(() => {
  setActivePinia(createPinia())
  success.mockClear()
  showError.mockClear()
})

describe('inventory without an asset scope', () => {
  async function setup(permissions: string[], summary: AssetsScopeSummary, section = 'accounts') {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAuthStore().setUser({ id: 1, username: 'reader' } as MeUser)
    useAuthStore().setPermissions(permissions)
    const router = createRouter({ history: createMemoryHistory(), routes: [
      { path: '/assets/inventory', component: Inventory },
      ...inventorySections.map(item => ({ path: `/assets/inventory/${item.key}`, component: Inventory, meta: { assetsSection: item.key } })),
      { path: '/assets/inventory/network/:type(vpcs|subnets|firewalls)', component: Inventory, meta: { assetsSection: 'network' } },
      ...syncSections.map(item => ({ path: `/assets/sync/${item.key}`, component: SyncCenter, meta: { syncSection: item.key } })),
      { path: '/system/data-policies', component: { template: '<div/>' } },
    ] })
    // Accounts moved to the Sync Center; the other sections stay in Inventory.
    const sync = syncSections.some(item => item.key === section)
    await router.push(sync ? `/assets/sync/${section}` : `/assets/inventory/${section}`)
    await router.isReady()
    const scopeApi = { get: vi.fn().mockResolvedValue(summary) }
    const wrapper = mount(sync ? SyncCenter : Inventory, { global: {
      plugins: [pinia, router], mocks: { $t: (key: string) => key },
      provide: { assetsScopeApi: scopeApi },
      directives: { permission: permissionDirective },
      stubs: { Accounts: true, VPCs: true, Subnets: true, Firewalls: true, Instances: true, Databases: true, SyncRuns: true, 'a-segmented': true, 'a-spin': true, 'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' }, 'a-alert': { template: '<div class="alert"><slot name="message"/></div>' } },
    } })
    await flushPromises()
    return { wrapper, scopeApi }
  }
  const readAll = ['assets:account:read', 'assets:resource:read', 'assets:sync:read']

  it('explains that no scope is granted and that assets are kept, without the admin link', async () => {
    const { wrapper, scopeApi } = await setup(readAll, noScope, 'compute')
    expect(scopeApi.get).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('assets.scope.none')
    expect(wrapper.findComponent({ name: 'Instances' }).exists()).toBe(false)
    expect(wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    ['read only', ['system:data_policy:read']],
    ['write only', ['system:data_policy:write']],
  ])('hides the data policy link with %s', async (_, codes) => {
    for (const section of ['compute', 'network/vpcs', 'accounts']) {
      const { wrapper } = await setup([...readAll, ...codes], noScope, section)
      expect(wrapper.text()).toContain('assets.scope.none')
      expect(wrapper.find('[data-testid="configure-data-policies"]').exists(), section).toBe(false)
      wrapper.unmount()
    }
  })

  it.each(['compute', 'network/vpcs', 'accounts'])('offers the data policy link to data policy readers and writers (%s)', async section => {
    const { wrapper } = await setup([...readAll, 'system:data_policy:read', 'system:data_policy:write'], noScope, section)
    const link = wrapper.find('[data-testid="configure-data-policies"]')
    expect(link.exists()).toBe(true)
    expect(link.attributes('href')).toBe('/system/data-policies')
    expect(link.text()).toContain('assets.scope.configure')
    wrapper.unmount()
  })

  it('keeps the account list for action-only managers beneath the notice', async () => {
    const { wrapper } = await setup(readAll, noScope, 'accounts')
    expect(wrapper.text()).toContain('assets.scope.none')
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(true)
    wrapper.unmount()
  })

  const databaseOnly: AssetsScopeSummary = { has_read_grant: true, families: ['database'], can_create_account: false }

  it.each(['compute', 'network/vpcs', 'network/firewalls'])('tells a database-only user that %s is outside the scope', async section => {
    const { wrapper } = await setup([...readAll, 'system:data_policy:read', 'system:data_policy:write'], databaseOnly, section)
    expect(wrapper.text()).toContain('assets.scope.family_none')
    expect(wrapper.text()).not.toContain('assets.scope.none')
    for (const name of ['Instances', 'VPCs', 'Subnets', 'Firewalls']) expect(wrapper.findComponent({ name }).exists(), name).toBe(false)
    expect(wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(true)
    // The network types render the state inside NetworkSection, below the
    // type switch.
    const network = wrapper.findComponent({ name: 'NetworkSection' })
    expect(network.exists()).toBe(section !== 'compute')
    if (section !== 'compute') expect(network.text()).toContain('assets.scope.family_none')
    wrapper.unmount()
  })

  it('opens the database list for a database-only user and keeps the account list', async () => {
    let { wrapper } = await setup(readAll, databaseOnly, 'databases')
    expect(wrapper.text()).not.toContain('assets.scope.family_none')
    expect(wrapper.findComponent({ name: 'Databases' }).exists()).toBe(true)
    wrapper.unmount()
    ;({ wrapper } = await setup(readAll, databaseOnly, 'accounts'))
    expect(wrapper.findComponent({ name: 'Accounts' }).exists()).toBe(true)
    expect(wrapper.text()).not.toContain('assets.scope.family_none')
    wrapper.unmount()
  })

  it('leaves the family state to the lists while the scope is unknown', async () => {
    const { wrapper } = await setup(readAll, null as unknown as AssetsScopeSummary, 'compute')
    expect(wrapper.text()).not.toContain('assets.scope.family_none')
    expect(wrapper.findComponent({ name: 'Instances' }).exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows no notice when a read grant exists', async () => {
    const { wrapper } = await setup([...readAll, 'system:data_policy:read', 'system:data_policy:write'], fullScope, 'compute')
    expect(wrapper.text()).not.toContain('assets.scope.none')
    expect(wrapper.findComponent({ name: 'Instances' }).exists()).toBe(true)
    wrapper.unmount()
  })
})

const ATable = defineComponent({
  props: ['columns', 'dataSource', 'loading'],
  setup(props, { slots }) {
    return () => h('div', { class: 'table-stub' }, (props.dataSource ?? []).map((record: { id: number }) =>
      h('div', { class: 'table-row', 'data-row': record.id }, (props.columns ?? []).map((column: { key: string }) => h('span', { 'data-cell': column.key }, slots.bodyCell?.({ column, record })))),
    ))
  },
})
const listStubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-input-search': true, 'a-select': true, 'a-pagination': true, 'a-tag': { template: '<span><slot/></span>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-button': { props: ['disabled'], template: '<button :disabled="disabled"><slot/></button>' },
  'a-popconfirm': { template: '<span><slot/></span>' },
  'a-table': ATable,
  Form: { props: ['open', 'editing'], template: '<div class="form-stub" :data-open="open" :data-editing="editing ? editing.id : \'\'" />' },
}
const fullRow = {
  id: 3, name: 'prod', provider: 'aws' as const, cloudkey_id: 8, cloudkey_name: 'key-prod', project_id: '', external_account_id: '123456789012',
  scope_revision: 4, regions_count: 2, enabled: true, last_sync_at: '2026-07-16T10:00:00Z', last_sync_status: 'success',
  created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', limited: false as const, can_sync: true, can_manage: true,
}
const limitedRow = { id: 5, name: 'shared', provider: 'gcp' as const, limited: true as const, can_sync: false, can_manage: false }
const allAccountCodes = ['assets:account:read', 'assets:account:write', 'assets:account:delete']

function mountList(items: unknown[], scope: AssetsScopeSummary | null, permissions = allAccountCodes, get = vi.fn()) {
  useAuthStore().setPermissions(permissions)
  const api = { list: vi.fn().mockResolvedValue({ items, total: items.length }), get, create: vi.fn(), update: vi.fn(), remove: vi.fn(), triggerSync: vi.fn() }
  const wrapper = mount(List, { global: {
    provide: { assetsAccountApi: api, [assetsScopeKey as symbol]: ref(scope) }, stubs: listStubs,
    directives: { permission: permissionDirective },
  } })
  return { wrapper, api }
}

describe('cloud accounts under the data scope', () => {
  it('renders a limited row with dashes and without any action', async () => {
    const { wrapper } = mountList([limitedRow], fullScope)
    await flushPromises()
    const row = wrapper.get('[data-row="5"]')
    expect(row.text()).toContain('shared')
    const cells = row.findAll('[data-cell]')
    expect(cells.length).toBeGreaterThan(3)
    for (const cell of cells) {
      const key = cell.attributes('data-cell')!
      if (key === 'name') expect(cell.text()).toBe('shared')
      else if (key === 'provider') expect(cell.text()).not.toBe('—')
      else if (key === 'actions') expect(cell.find('button').exists()).toBe(false)
      else expect(cell.text(), key).toBe('—')
    }
    for (const action of ['sync-5', 'edit-5', 'delete-5']) expect(wrapper.find(`[data-testid="${action}"]`).exists(), action).toBe(false)
  })

  it('combines function codes with the row capability flags', async () => {
    const syncOnly = { ...fullRow, id: 4, can_sync: true, can_manage: false }
    const manageOnly = { ...limitedRow, id: 6, can_sync: false, can_manage: true }
    const { wrapper } = mountList([fullRow, syncOnly, manageOnly], fullScope)
    await flushPromises()
    for (const action of ['sync-3', 'edit-3', 'delete-3', 'sync-4', 'edit-6', 'delete-6']) expect(wrapper.find(`[data-testid="${action}"]`).exists(), action).toBe(true)
    for (const action of ['edit-4', 'delete-4', 'sync-6']) expect(wrapper.find(`[data-testid="${action}"]`).exists(), action).toBe(false)
    expect(wrapper.get('[data-row="3"] [data-cell="cloudkey_name"]').text()).toBe('key-prod')
  })

  it('hides flagged actions without the function codes', async () => {
    const { wrapper } = mountList([fullRow], fullScope, ['assets:account:read'])
    await flushPromises()
    for (const action of ['sync-3', 'edit-3', 'delete-3']) expect(wrapper.find(`[data-testid="${action}"]`).exists(), action).toBe(false)
  })

  it.each([
    ['can create', fullScope, allAccountCodes, true],
    ['cannot create', { ...fullScope, can_create_account: false }, allAccountCodes, false],
    ['unknown scope', null, allAccountCodes, false],
    ['no write code', fullScope, ['assets:account:read'], false],
  ] as const)('shows the create button only when the scope allows it (%s)', async (_, scope, permissions, visible) => {
    const { wrapper } = mountList([], scope, [...permissions])
    await flushPromises()
    expect(wrapper.find('[data-testid="create-account"]').exists()).toBe(visible)
  })

  it('reloads the list and opens no form when the account detail is no longer visible', async () => {
    const get = vi.fn().mockRejectedValue(new BizError(43002, 'cloud account not found', 'assets.cloud_account.not_found'))
    const { wrapper, api } = mountList([fullRow], fullScope, allAccountCodes, get)
    await flushPromises()
    await wrapper.get('[data-testid="edit-3"]').trigger('click')
    await flushPromises()
    expect(get).toHaveBeenCalledWith(3)
    expect(wrapper.get('.form-stub').attributes('data-open')).toBe('false')
    expect(wrapper.get('.form-stub').attributes('data-editing')).toBe('')
    expect(api.list).toHaveBeenCalledTimes(2)
  })
})

const EmptyTable = defineComponent({
  props: ['dataSource', 'locale'],
  setup(props) {
    return () => h('div', { class: 'table-empty' }, (props.dataSource ?? []).length ? '' : props.locale?.emptyText)
  },
})

describe('resource list empty states', () => {
  // The family list reads its route for the one-shot overview field.
  const listRouter = () => createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { template: '<div/>' } }] })
  // Lists send nothing without a signed-in user.
  function mountInstances(permissions: string[], runs: Array<{ status: string }> | Error) {
    useAuthStore().setUser({ id: 1, username: 'reader' } as MeUser)
    useAuthStore().setPermissions(permissions)
    const listRuns = runs instanceof Error ? vi.fn().mockRejectedValue(runs) : vi.fn().mockResolvedValue({ items: runs, total: runs.length })
    const wrapper = mount(InstancesList, { global: {
      plugins: [listRouter()],
      provide: {
        assetsResourceApi: { listInstances: vi.fn().mockResolvedValue({ items: [], total: 0 }) },
        assetsAccountApi: { list: vi.fn().mockResolvedValue({ items: [], total: 0 }) },
        assetsSyncApi: { listRuns },
      },
      stubs: { 'a-card': { template: '<div><slot/></div>' }, 'a-alert': true, 'a-pagination': true, AssetFilters: true, 'a-table': EmptyTable },
    } })
    return { wrapper, listRuns }
  }
  const syncReaders = ['assets:resource:read', 'assets:sync:read']

  it('says the scope holds no assets of the type without claiming a sync state', async () => {
    const { wrapper, listRuns } = mountInstances(['assets:resource:read'], [])
    await flushPromises()
    expect(listRuns).not.toHaveBeenCalled()
    expect(wrapper.get('.table-empty').text()).toBe('assets.empty.none')
  })

  it('reports a known sync failure only from the latest visible run', async () => {
    let { wrapper } = mountInstances(syncReaders, [{ status: 'failed' }])
    await flushPromises()
    expect(wrapper.get('.table-empty').text()).toBe('assets.empty.sync_failed')
    wrapper.unmount()
    ;({ wrapper } = mountInstances(syncReaders, [{ status: 'success' }]))
    await flushPromises()
    expect(wrapper.get('.table-empty').text()).toBe('assets.empty.none')
    wrapper.unmount()
    ;({ wrapper } = mountInstances(syncReaders, new Error('down')))
    await flushPromises()
    expect(wrapper.get('.table-empty').text()).toBe('assets.empty.none')
  })

  it('keeps the current sync-failure hint when an older list request finishes late', async () => {
    useAuthStore().setUser({ id: 1, username: 'reader' } as MeUser)
    useAuthStore().setPermissions(syncReaders)
    let releaseOld!: (v: { items: never[]; total: number }) => void
    const listInstances = vi.fn()
      .mockReturnValueOnce(new Promise(res => { releaseOld = res }))
      .mockResolvedValue({ items: [], total: 0 })
    const Filters = defineComponent({ name: 'AssetFilters', emits: ['change'], setup: () => () => h('div') })
    const wrapper = mount(InstancesList, { global: {
      plugins: [listRouter()],
      provide: {
        assetsResourceApi: { listInstances },
        assetsAccountApi: { list: vi.fn().mockResolvedValue({ items: [], total: 0 }) },
        assetsSyncApi: { listRuns: vi.fn().mockResolvedValue({ items: [{ status: 'failed' }], total: 1 }) },
      },
      stubs: { 'a-card': { template: '<div><slot/></div>' }, 'a-alert': true, 'a-pagination': true, AssetFilters: Filters, 'a-table': EmptyTable },
    } })
    await flushPromises()
    // A newer request starts and finishes first, with an empty result.
    wrapper.findComponent(Filters).vm.$emit('change')
    await flushPromises()
    expect(wrapper.get('.table-empty').text()).toBe('assets.empty.sync_failed')
    // The older request finishes late: it must not touch the hint.
    releaseOld({ items: [], total: 0 })
    await flushPromises()
    expect(wrapper.get('.table-empty').text()).toBe('assets.empty.sync_failed')
    wrapper.unmount()
  })

  it.each([
    [{}, false, 'assets.empty.none'],
    [{}, true, 'assets.empty.sync_failed'],
    [{ q: 'web' }, true, 'assets.empty.no_match'],
    [{ include_deleted: true }, false, 'assets.empty.no_match'],
    [{ q: '', provider: undefined }, false, 'assets.empty.none'],
  ] as const)('picks the empty text from filters and sync evidence (%o, failed=%s)', (filters, failed, key) => {
    expect(resourceEmptyKey(filters, failed)).toBe(key)
  })
})

describe('dashboard for a database-only user with assets but no visible runs', () => {
  it('counts the assets and says no visible sync runs, not never synced', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAuthStore().setPermissions(['assets:resource:read', 'assets:sync:read'])
    const page = (total: number) => vi.fn().mockResolvedValue({ items: [], total })
    const wrapper = mount(Dashboard, { global: {
      plugins: [pinia], mocks: { $t: (key: string) => key },
      stubs: { 'router-link': { template: '<a><slot/></a>' } },
      provide: {
        cloudKeyApi: { list: page(0) }, kubeconfigApi: { list: page(0) }, sshKeyApi: { list: page(0) },
        assetsAccountApi: { list: page(0) }, assetsResourceApi: { listInstances: page(0), listDatabases: page(3) },
        clusterApi: { list: page(0) }, dockerHostApi: { list: page(0) }, appsApplicationApi: { list: page(0) },
        assetsSyncApi: {
          listRuns: page(0),
          getRoundSummary: vi.fn().mockResolvedValue({
            as_of: '2026-12-25T10:00:00Z', accounts: 0, missing: 0, legacy: 0, prior_revision: 0, failed: 0, partial: 0,
            running: 0, complete: 0, progress: { succeeded: 0, planned: 0 }, newest_complete_at: null, oldest_complete_at: null,
          }),
        },
        auditApi: { list: page(0) },
      },
    } })
    await flushPromises()
    expect(wrapper.text()).toContain('3')
    expect(wrapper.text()).toContain('dashboard.summary.no_visible_runs')
    expect(wrapper.text()).not.toContain('dashboard.summary.never')
    wrapper.unmount()
  })
})

describe('resource detail outside the scope', () => {
  it('clears the previous detail when the next one is not found', async () => {
    const getInstance = vi.fn()
      .mockResolvedValueOnce(instance)
      .mockRejectedValueOnce(new BizError(40401, 'resource not found', 'common.not_found'))
    useAuthStore().setUser({ id: 1 } as never)
    useAuthStore().setPermissions(['assets:resource:read'])
    const wrapper = mount(AssetDetail, {
      props: { family: 'instance', assetKey: 'gcp:instance:42' },
      global: {
        plugins: [createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { template: '<div />' } }] })],
        provide: { assetsResourceApi: { getInstance, getRelated: vi.fn().mockResolvedValue({ as_of: '2026-12-31T10:00:00.000000Z', asset_key: 'gcp:instance:42', groups: [] }) } },
        stubs: { 'a-card': { template: '<section><slot/></section>' }, 'a-spin': { template: '<div><slot/></div>' }, 'a-alert': { props: ['message'], template: '<p role="alert">{{ message }}</p>' }, 'a-button': { template: '<button><slot/></button>' }, PageHeader: { template: '<header><slot/></header>' }, DetailSections: { props: ['sections'], template: '<div class="sections">{{ sections.length }}</div>' }, 'a-tabs': { template: '<div><slot/></div>' }, 'a-tab-pane': { template: '<div><slot/></div>' } },
      },
    })
    await flushPromises()
    expect(wrapper.find('.sections').exists()).toBe(true)
    await wrapper.setProps({ assetKey: 'gcp:instance:43' })
    await flushPromises()
    expect(wrapper.find('.sections').exists()).toBe(false)
    expect(wrapper.get('[role="alert"]').text()).toBe('resource not found')
    wrapper.unmount()
  })
})

describe('scope owner eligibility', () => {
  // The search section is replaced by a probe that keeps the owner's status,
  // so retry and refresh can be called while the page is ineligible.
  let status: AssetsScopeStatus | undefined
  const StatusProbe = defineComponent({ setup() { status = inject(assetsScopeStatusKey); return () => h('div') } })
  async function openSearch(codes: string[]) {
    const pinia = createPinia()
    setActivePinia(pinia)
    const auth = useAuthStore()
    auth.setUser({ id: 1, username: 'reader' } as MeUser)
    auth.setPermissions(codes)
    const router = createRouter({ history: createMemoryHistory(), routes: [
      ...inventorySections.map(item => ({ path: `/assets/inventory/${item.key}`, component: Inventory, meta: { assetsSection: item.key } })),
      { path: '/login', component: { template: '<div/>' } },
    ] })
    await router.push('/assets/inventory/search')
    await router.isReady()
    const get = vi.fn().mockResolvedValue(fullScope)
    const wrapper = mount(Inventory, { global: {
      plugins: [pinia, router], mocks: { $t: (key: string) => key },
      provide: { assetsScopeApi: { get } },
      directives: { permission: permissionDirective },
      stubs: { Search: StatusProbe, 'a-empty': true },
    } })
    await flushPromises()
    return { wrapper, auth, get, router }
  }

  it('sends nothing after resource read is revoked, also on retry and refresh', async () => {
    const { wrapper, auth, get } = await openSearch(['assets:resource:read'])
    expect(get).toHaveBeenCalledTimes(1)
    auth.setPermissions(['assets:account:read'])
    await flushPromises()
    status!.retry(); status!.refresh()
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(1)
    expect(status!.loading.value).toBe(false)
    wrapper.unmount()
  })

  it('sends nothing for a signed-in user without resource read', async () => {
    const { wrapper, get } = await openSearch(['assets:account:read'])
    expect(get).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('sign-out clears the state at once and guards retry and refresh', async () => {
    const pendingScope = new Promise<AssetsScopeSummary>(() => {})
    const { wrapper, auth, get, router } = await openSearch(['assets:resource:read'])
    expect(get).toHaveBeenCalledTimes(1)
    get.mockReturnValueOnce(pendingScope)
    status!.refresh()
    expect(status!.loading.value).toBe(true)
    auth.reset()
    expect(status!.loading.value).toBe(false)
    expect(status!.failed.value).toBe(false)
    await router.push('/login')
    status!.retry(); status!.refresh()
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })
})
