/* eslint-disable vue/require-prop-types */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import List from './List.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError, push } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn(), push: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))

const user = {
  id: 3, username: 'carol', email: 'c@example.com', display_name: 'Carol', status: 'enabled',
  last_login_at: null, created_at: '2026-12-01T00:00:00Z',
}
const grant = (id: number, source: string, sourceName: string) => ({
  policy: {
    id, name: `policy-${id}`, description: '', subject_type: source === 'direct' ? 'user' : source, subject_id: 1,
    subject_name: sourceName, kind: 'resource_read', account_mode: 'all', cloud_account_id: null, account_name: '',
    families: ['instance'], regions: [], name_pattern: 'web-*', tag_exact: {}, tag_present: [], action: '',
    created_by: null, created_at: '', updated_at: '',
  },
  source, source_name: sourceName,
})

const ATable = defineComponent({
  props: ['columns', 'dataSource'],
  setup(props, { slots }) {
    return () => h('div', (props.dataSource ?? []).map((record: unknown) =>
      h('div', { class: 'table-row' }, (props.columns ?? []).map((column: unknown) =>
        h('span', { class: 'cell' }, slots.bodyCell?.({ column, record }))))))
  },
})
const stubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-popconfirm': { template: '<span><slot/></span>' },
  'a-badge': true, 'a-input-search': true, 'a-select': true, 'a-pagination': true,
  'a-alert': { props: ['message'], template: '<div class="alert">{{ message }}</div>' },
  'a-drawer': { props: ['open'], template: '<div v-if="open" class="drawer"><slot/></div>' },
  'a-table': ATable,
  UserEditModal: true, UserRolesModal: true, UserResetPasswordModal: true,
}

const wrappers: VueWrapper[] = []
function mountList(permissions: string[], row: typeof user = user) {
  useAuthStore().setPermissions(permissions)
  const userApi = { list: vi.fn().mockResolvedValue({ items: [row], total: 1, page: 1, page_size: 20 }) }
  const dataPolicyApi = {
    effective: vi.fn().mockResolvedValue([grant(1, 'direct', 'carol'), grant(2, 'group', 'Ops')]),
  }
  const wrapper = mount(List, { global: {
    provide: { userApi, dataPolicyApi }, stubs,
    mocks: { $t: (key: string) => key }, directives: { permission: permissionDirective },
  } })
  wrappers.push(wrapper)
  return { wrapper, dataPolicyApi }
}

describe('Users list effective data policies', () => {
  beforeEach(() => { setActivePinia(createPinia()); push.mockClear(); showError.mockClear() })
  afterEach(() => { while (wrappers.length) wrappers.pop()?.unmount() })

  it('hides the action without system:data_policy:read', async () => {
    const { wrapper, dataPolicyApi } = mountList(['system:user:read'])
    await flushPromises()
    expect(wrapper.find('.grants-user').exists()).toBe(false)
    expect(dataPolicyApi.effective).not.toHaveBeenCalled()
  })

  it('lists effective grants with their source and links to direct policies', async () => {
    const { wrapper, dataPolicyApi } = mountList(['system:user:read', 'system:data_policy:read'])
    await flushPromises()
    await wrapper.get('.grants-user').trigger('click')
    await flushPromises()
    expect(dataPolicyApi.effective).toHaveBeenCalledWith(3)
    const rows = wrapper.get('.drawer').findAll('.table-row').map(r => r.text())
    expect(rows).toHaveLength(2)
    expect(rows[0]).toContain('policy-1')
    expect(rows[0]).toContain('system.data_policies.source_direct')
    expect(rows[0]).not.toContain('· carol')
    expect(rows[1]).toContain('system.data_policies.source_group · Ops')
    expect(rows[1]).toContain('system.data_policies.all_accounts')
    expect(rows[1]).toContain('web-*')
    expect(wrapper.find('.grants-disabled-hint').exists()).toBe(false)

    await wrapper.get('.grants-direct-link').trigger('click')
    expect(push).toHaveBeenCalledWith({
      path: '/system/data-policies',
      query: { subject_type: 'user', subject_id: '3', subject_name: 'carol' },
    })
    await flushPromises()
    expect(wrapper.find('.drawer').exists()).toBe(false)
  })

  it('warns that a disabled user has no effective grants', async () => {
    const { wrapper } = mountList(['system:user:read', 'system:data_policy:read'], { ...user, status: 'disabled' })
    await flushPromises()
    await wrapper.get('.grants-user').trigger('click')
    await flushPromises()
    expect(wrapper.get('.drawer .grants-disabled-hint').text()).toBe('system.users.grants_disabled_hint')
  })
})
