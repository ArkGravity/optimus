/* eslint-disable vue/one-component-per-file, vue/require-prop-types */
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

const group = {
  id: 4, code: 'ops', name: 'Ops', description: '', member_count: 1,
  created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z',
}
const detail = { ...group, members: [{ id: 5, username: 'alice', display_name: 'Alice' }] }

const ATable = defineComponent({
  props: ['columns', 'dataSource'],
  setup(props, { slots }) {
    return () => h('div', (props.dataSource ?? []).map((record: unknown) =>
      h('div', { class: 'table-row' }, (props.columns ?? []).map((column: unknown) => slots.bodyCell?.({ column, record })))))
  },
})
const Picker = defineComponent({
  name: 'PickerStub',
  props: ['value', 'options'],
  emits: ['update:value', 'change', 'search'],
  setup(props) {
    return () => h('div', (props.options ?? []).map((o: { value: unknown }) => h('span', { class: 'opt' }, String(o.value))))
  },
})
const stubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-popconfirm': { template: '<span><slot/></span>' },
  'a-drawer': { props: ['open'], template: '<div v-if="open" class="drawer"><slot/></div>' },
  'a-tag': { template: '<span class="tag"><slot/></span>' },
  'a-empty': true,
  'a-table': ATable,
  'a-select': Picker,
  GroupEditModal: true,
}

const wrappers: VueWrapper[] = []
function mountList(permissions: string[]) {
  useAuthStore().setPermissions(permissions)
  const api = {
    list: vi.fn().mockResolvedValue([group]),
    get: vi.fn().mockResolvedValue(detail),
    setMembers: vi.fn().mockResolvedValue({ id: 4 }),
    remove: vi.fn().mockResolvedValue(undefined),
  }
  const userApi = {
    list: vi.fn().mockResolvedValue({
      items: [
        { id: 5, username: 'alice', display_name: 'Alice' },
        { id: 6, username: 'bob', display_name: 'Bob' },
      ],
      total: 2, page: 1, page_size: 50,
    }),
  }
  const wrapper = mount(List, { global: {
    provide: { userGroupApi: api, userApi }, stubs,
    mocks: { $t: (key: string) => key }, directives: { permission: permissionDirective },
  } })
  wrappers.push(wrapper)
  return { wrapper, api, userApi }
}

describe('User groups list', () => {
  beforeEach(() => { setActivePinia(createPinia()); success.mockClear(); showError.mockClear(); push.mockClear() })
  afterEach(() => { while (wrappers.length) wrappers.pop()?.unmount() })

  it('saves member edits through PUT /:id/members with the selected IDs', async () => {
    const { wrapper, api, userApi } = mountList(['system:user_group:read', 'system:user_group:write', 'system:user:read'])
    await flushPromises()
    expect(api.list).toHaveBeenCalledTimes(1)

    await wrapper.get('.members-group').trigger('click')
    await flushPromises()
    expect(api.get).toHaveBeenCalledWith(4)
    expect(userApi.list).toHaveBeenCalledWith({ page: 1, page_size: 50, search: undefined })
    expect(wrapper.get('.drawer').text()).toContain('alice')

    const select = wrapper.findAllComponents(Picker).find(c => c.classes().includes('member-select'))!
    expect(select.props('value')).toEqual([5])
    expect(select.findAll('.opt').map(o => o.text())).toEqual(['5', '6'])
    select.vm.$emit('update:value', [5, 6])
    await flushPromises()

    await wrapper.get('.save-members').trigger('click')
    await flushPromises()
    expect(api.setMembers).toHaveBeenCalledWith(4, { user_ids: [5, 6] })
    // The write response may be {id} only, so the page re-reads the list and detail.
    expect(api.list).toHaveBeenCalledTimes(2)
    expect(api.get).toHaveBeenCalledTimes(2)
  })

  it('shows members read-only without write and hides mutating controls', async () => {
    const { wrapper, userApi } = mountList(['system:user_group:read'])
    await flushPromises()
    for (const cls of ['.create-group', '.edit-group', '.delete-group', '.policies-group']) {
      expect(wrapper.find(cls).exists(), cls).toBe(false)
    }
    await wrapper.get('.members-group').trigger('click')
    await flushPromises()
    expect(wrapper.get('.drawer').text()).toContain('alice')
    expect(wrapper.find('.member-select').exists()).toBe(false)
    expect(wrapper.find('.save-members').exists()).toBe(false)
    expect(userApi.list).not.toHaveBeenCalled()
  })

  it('links to the data policy list filtered by the group', async () => {
    const { wrapper } = mountList(['system:user_group:read', 'system:data_policy:read'])
    await flushPromises()
    await wrapper.get('.policies-group').trigger('click')
    expect(push).toHaveBeenCalledWith({
      path: '/system/data-policies',
      query: { subject_type: 'group', subject_id: '4', subject_name: 'Ops' },
    })
  })
})
