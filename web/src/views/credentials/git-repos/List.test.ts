/* eslint-disable vue/require-prop-types */
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import List from './List.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))

const row = {
  id: 4, name: 'infra', description: '', url: 'git@git.example.com:team/infra.git', auth_type: 'ssh_key',
  ssh_key_name: 'deploy-key', username: '', has_token: false, host_key_fingerprint: 'SHA256:abc',
  last_check_ok: true, created_at: '', updated_at: '',
}
const ATable = defineComponent({
  props: ['columns', 'dataSource'],
  setup(props, { slots }) {
    return () => h('div', (props.dataSource ?? []).map((record: unknown) =>
      h('div', { class: 'table-row' }, (props.columns ?? []).map((column: unknown) => slots.bodyCell?.({ column, record })))))
  },
})
const stubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-input-search': true, 'a-pagination': true, 'a-tooltip': { template: '<span><slot/></span>' },
  'a-badge': { props: ['text'], template: '<span>{{ text }}</span>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-popconfirm': { template: '<span><slot/></span>' },
  'a-table': ATable,
  GitRepoEditModal: true,
}

function mountRepos(permissions: string[]) {
  useAuthStore().setPermissions(permissions)
  const api = {
    list: vi.fn().mockResolvedValue({ items: [row], total: 1, page: 1, page_size: 20 }),
    test: vi.fn().mockResolvedValue({ ok: true, branches: ['main'], checked_at: '' }),
  }
  const wrapper = mount(List, { global: {
    provide: { gitRepoApi: api }, stubs,
    mocks: { $t: (key: string) => key }, directives: { permission: permissionDirective },
  } })
  return { wrapper, api }
}

const writeControls = ['.test-repo', '.retrust-repo', '.edit-repo', '.create-repo']
const controls = [...writeControls, '.delete-repo']

describe('Credentials Git repositories list', () => {
  beforeEach(() => { setActivePinia(createPinia()); success.mockClear(); showError.mockClear() })

  it('renders no mutating controls with credentials:git_repo:read only', async () => {
    const { wrapper } = mountRepos(['credentials:git_repo:read'])
    await flushPromises()
    expect(wrapper.text()).toContain('SHA256:abc')
    for (const cls of controls) expect(wrapper.find(cls).exists(), cls).toBe(false)
  })

  it('renders write controls but not delete with write only, and Test calls the test API', async () => {
    const { wrapper, api } = mountRepos(['credentials:git_repo:read', 'credentials:git_repo:write'])
    await flushPromises()
    for (const cls of writeControls) expect(wrapper.find(cls).exists(), cls).toBe(true)
    expect(wrapper.find('.delete-repo').exists()).toBe(false)
    await wrapper.get('.test-repo').trigger('click')
    await flushPromises()
    expect(api.test).toHaveBeenCalledWith(4)
  })

  it('renders delete only with credentials:git_repo:delete', async () => {
    const { wrapper } = mountRepos(['credentials:git_repo:read', 'credentials:git_repo:delete'])
    await flushPromises()
    expect(wrapper.find('.delete-repo').exists()).toBe(true)
    for (const cls of writeControls) expect(wrapper.find(cls).exists(), cls).toBe(false)
  })
})
