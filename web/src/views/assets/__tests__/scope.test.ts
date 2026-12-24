/* eslint-disable vue/require-prop-types */
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import { BizError } from '@/utils/http-error'
import type { AssetsScopeSummary } from '@/types/assets'
import Inventory from '../Inventory.vue'
import { inventorySections } from '../sections'
import { assetsScopeKey } from '../scope'
import List from '../cloud-accounts/List.vue'
import AssetDetail from '../components/AssetDetail.vue'
import { instance } from '../components/__tests__/fixtures'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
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
    useAuthStore().setPermissions(permissions)
    const router = createRouter({ history: createMemoryHistory(), routes: [
      { path: '/assets/inventory', component: Inventory },
      ...inventorySections.map(item => ({ path: `/assets/inventory/${item.key}`, component: Inventory, meta: { assetsSection: item.key } })),
      { path: '/system/data-policies', component: { template: '<div/>' } },
    ] })
    await router.push(`/assets/inventory/${section}`)
    await router.isReady()
    const scopeApi = { get: vi.fn().mockResolvedValue(summary) }
    const wrapper = mount(Inventory, { global: {
      plugins: [pinia, router], mocks: { $t: (key: string) => key },
      provide: { assetsScopeApi: scopeApi },
      directives: { permission: permissionDirective },
      stubs: { Accounts: true, VPCs: true, Firewalls: true, Instances: true, Databases: true, SyncRuns: true, 'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' }, 'a-alert': { template: '<div class="alert"><slot name="message"/></div>' } },
    } })
    await flushPromises()
    return { wrapper, scopeApi }
  }
  const readAll = ['assets:account:read', 'assets:resource:read', 'assets:sync:read']

  it('explains that no scope is granted and that assets are kept, without the admin link', async () => {
    const { wrapper, scopeApi } = await setup(readAll, noScope, 'instances')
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
    for (const section of ['instances', 'accounts']) {
      const { wrapper } = await setup([...readAll, ...codes], noScope, section)
      expect(wrapper.text()).toContain('assets.scope.none')
      expect(wrapper.find('[data-testid="configure-data-policies"]').exists(), section).toBe(false)
      wrapper.unmount()
    }
  })

  it.each(['instances', 'accounts'])('offers the data policy link to data policy readers and writers (%s)', async section => {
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

  it('shows no notice when a read grant exists', async () => {
    const { wrapper } = await setup([...readAll, 'system:data_policy:read', 'system:data_policy:write'], fullScope, 'instances')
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

describe('resource detail outside the scope', () => {
  it('clears the previous detail when the next one is not found', async () => {
    const getInstance = vi.fn()
      .mockResolvedValueOnce(instance)
      .mockRejectedValueOnce(new BizError(40401, 'resource not found', 'common.not_found'))
    useAuthStore().setPermissions(['assets:resource:read'])
    const wrapper = mount(AssetDetail, {
      props: { family: 'instance', assetKey: 'gcp:instance:42' },
      global: {
        provide: { assetsResourceApi: { getInstance } },
        stubs: { 'a-card': { template: '<section><slot/></section>' }, 'a-spin': { template: '<div><slot/></div>' }, 'a-alert': { props: ['message'], template: '<p role="alert">{{ message }}</p>' }, 'a-button': { template: '<button><slot/></button>' }, PageHeader: { template: '<header><slot/></header>' }, DetailSections: { props: ['sections'], template: '<div class="sections">{{ sections.length }}</div>' } },
        mocks: { $router: { push: vi.fn() } },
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
