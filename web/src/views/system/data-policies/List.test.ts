/* eslint-disable vue/one-component-per-file, vue/require-prop-types */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import type { PolicyView } from '@/api/data-policy'
import List from './List.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError, route } = vi.hoisted(() => ({
  success: vi.fn(), showError: vi.fn(), route: { query: {} as Record<string, string> },
}))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }))

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}
function policy(id: number, name: string): PolicyView {
  return {
    id, name, description: '', subject_type: 'group', subject_id: 9, subject_name: 'ops',
    kind: 'resource_read', account_mode: 'one', cloud_account_id: 1, account_name: 'aws-prod',
    families: ['instance'], regions: [], name_pattern: '', tag_exact: {}, tag_present: [],
    action: '', created_by: null, created_at: '', updated_at: '',
  }
}

const ATable = defineComponent({
  props: ['columns', 'dataSource'],
  setup(props, { slots }) {
    return () => h('div', (props.dataSource ?? []).map((record: { id: number }) =>
      h('div', { class: `table-row row-${record.id}` }, (props.columns ?? []).map((column: unknown) => slots.bodyCell?.({ column, record })))))
  },
})
const FormStub = defineComponent({
  name: 'PolicyFormStub',
  props: ['open', 'initial'],
  emits: ['update:open', 'saved'],
  setup: () => () => h('div'),
})
const stubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-popconfirm': { template: '<span><slot/></span>' },
  'a-tag': { template: '<span class="tag"><slot/></span>' },
  'a-select': true,
  'a-table': ATable,
  PolicyForm: FormStub,
}

const wrappers: VueWrapper[] = []
function mountList(get: ReturnType<typeof vi.fn>) {
  useAuthStore().setPermissions(['system:data_policy:read', 'system:data_policy:write'])
  const api = {
    list: vi.fn().mockResolvedValue([policy(1, 'A'), policy(2, 'B')]),
    accountOptions: vi.fn().mockResolvedValue([]),
    get,
  }
  const wrapper = mount(List, { global: {
    provide: { dataPolicyApi: api }, stubs,
    mocks: { $t: (key: string) => key }, directives: { permission: permissionDirective },
  } })
  wrappers.push(wrapper)
  return { wrapper, api }
}
const form = (w: VueWrapper) => w.findComponent(FormStub)

describe('Data policies list', () => {
  beforeEach(() => { setActivePinia(createPinia()); route.query = {}; showError.mockClear() })
  afterEach(() => { while (wrappers.length) wrappers.pop()?.unmount() })

  it('opens only the latest edit when detail responses arrive in reverse order', async () => {
    const a = deferred<PolicyView>()
    const b = deferred<PolicyView>()
    const get = vi.fn((id: number) => (id === 1 ? a.promise : b.promise))
    const { wrapper } = mountList(get)
    await flushPromises()
    await wrapper.get('.row-1 .edit-policy').trigger('click')
    await wrapper.get('.row-2 .edit-policy').trigger('click')
    b.resolve(policy(2, 'B'))
    await flushPromises()
    a.resolve(policy(1, 'A'))
    await flushPromises()
    expect(form(wrapper).props('open')).toBe(true)
    expect(form(wrapper).props('initial')).toMatchObject({ id: 2, name: 'B' })
  })

  it('drops a pending edit once New is chosen', async () => {
    const a = deferred<PolicyView>()
    const { wrapper } = mountList(vi.fn().mockReturnValue(a.promise))
    await flushPromises()
    await wrapper.get('.row-1 .edit-policy').trigger('click')
    await wrapper.get('.create-policy').trigger('click')
    a.resolve(policy(1, 'A'))
    await flushPromises()
    expect(form(wrapper).props('open')).toBe(true)
    expect(form(wrapper).props('initial')).toBeNull()
  })

  it('drops a pending edit once the form is closed', async () => {
    const a = deferred<PolicyView>()
    const b = deferred<PolicyView>()
    const get = vi.fn((id: number) => (id === 1 ? a.promise : b.promise))
    const { wrapper } = mountList(get)
    await flushPromises()
    await wrapper.get('.row-2 .edit-policy').trigger('click')
    b.resolve(policy(2, 'B'))
    await flushPromises()
    await wrapper.get('.row-1 .edit-policy').trigger('click')
    form(wrapper).vm.$emit('update:open', false)
    await flushPromises()
    a.resolve(policy(1, 'A'))
    await flushPromises()
    expect(form(wrapper).props('open')).toBe(false)
  })

  it('shows the subject ID next to its name', async () => {
    const { wrapper } = mountList(vi.fn())
    await flushPromises()
    expect(wrapper.get('.row-1').text()).toContain('ops #9')
  })
})
