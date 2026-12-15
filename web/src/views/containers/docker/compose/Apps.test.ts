/* eslint-disable vue/require-prop-types */
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import Apps from './Apps.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))

const row = {
  id: 7, name: 'shop', description: '', repo_id: 1, repo_name: 'infra', branch: 'main', path: 'apps/shop',
  host_id: 2, host_name: 'build-01', project_name: 'shop', env_keys: [], env_revision: 0,
  last_deployed_sha: '0123456789abcdef0123456789abcdef01234567', last_deploy_status: 'succeeded',
  runtime_state: 'deployed', ever_deployed: true, created_at: '', updated_at: '',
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
  'a-badge': { props: ['text', 'status'], template: '<span class="badge" :data-status="status">{{ text }}</span>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-popconfirm': { emits: ['confirm'], template: '<span><slot/></span>' },
  'a-table': ATable,
  'router-link': { props: ['to'], template: '<a :href="to"><slot/></a>' },
  AppForm: true,
}

function mountApps(permissions: string[]) {
  useAuthStore().setPermissions(permissions)
  const api = {
    list: vi.fn().mockResolvedValue({ items: [row], total: 1, page: 1, page_size: 20 }),
    get: vi.fn(), remove: vi.fn(),
    status: vi.fn().mockResolvedValue({ status: 'out_of_sync', reasons: [], head_sha: 'f'.repeat(40), deployed_sha: '', services: [] }),
  }
  const wrapper = mount(Apps, { global: {
    provide: { dockerComposeAppApi: api }, stubs,
    mocks: { $t: (key: string) => key }, directives: { permission: permissionDirective },
  } })
  return { wrapper, api }
}

describe('Compose Apps', () => {
  beforeEach(() => { setActivePinia(createPinia()); success.mockClear(); showError.mockClear() })

  it('renders the stored status, short SHA and a link to the detail page', async () => {
    const { wrapper } = mountApps(['docker:compose:read'])
    await flushPromises()
    expect(wrapper.get('.app-link').attributes('href')).toBe('/containers/docker/compose/7')
    expect(wrapper.text()).toContain('infra@main:apps/shop')
    expect(wrapper.text()).toContain('0123456')
    expect(wrapper.text()).not.toContain('0123456789')
    expect(wrapper.get('.badge').text()).toBe('docker.compose.state.deployed')
  })

  it('hides deploy actions and write controls without the permissions', async () => {
    const { wrapper } = mountApps(['docker:compose:read'])
    await flushPromises()
    expect(wrapper.find('.deploy-app').exists()).toBe(false)
    expect(wrapper.find('.pull-app').exists()).toBe(false)
    expect(wrapper.find('.down-app').exists()).toBe(false)
    expect(wrapper.find('.create-app').exists()).toBe(false)
    expect(wrapper.find('.edit-app').exists()).toBe(false)
    expect(wrapper.find('.check-app').exists()).toBe(true)
  })

  it('shows deploy actions with docker:compose:deploy', async () => {
    const { wrapper } = mountApps(['docker:compose:read', 'docker:compose:write', 'docker:compose:deploy'])
    await flushPromises()
    for (const cls of ['.deploy-app', '.pull-app', '.down-app', '.create-app', '.edit-app']) expect(wrapper.find(cls).exists()).toBe(true)
  })

  it('check calls status and shows the live status', async () => {
    const { wrapper, api } = mountApps(['docker:compose:read'])
    await flushPromises()
    await wrapper.get('.check-app').trigger('click')
    await flushPromises()
    expect(api.status).toHaveBeenCalledWith(7)
    expect(wrapper.text()).toContain('docker.compose.live.out_of_sync')
  })
})
