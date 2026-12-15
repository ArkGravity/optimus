import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import AppDetail from './AppDetail.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('ant-design-vue', () => ({ message: { success: vi.fn(), error: vi.fn(), warning: vi.fn() } }))
const route = vi.hoisted(() => ({ params: { id: '7' } as Record<string, string>, query: {} as Record<string, string> }))
const router = vi.hoisted(() => ({ replace: vi.fn(), push: vi.fn() }))
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => router }))

const app = {
  id: 7, name: 'shop', description: '', repo_id: 1, repo_name: 'infra', branch: 'main', path: 'apps/shop',
  host_id: 2, host_name: 'build-01', project_name: 'shop', env_keys: ['A'], env_revision: 1,
  last_deployed_sha: '', last_deploy_status: '', runtime_state: 'not_deployed', ever_deployed: false,
  created_at: '', updated_at: '',
}
const stubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-spin': { template: '<div><slot/></div>' },
  'a-tabs': { emits: ['update:activeKey'], template: '<div><button class="goto-file" @click="$emit(\'update:activeKey\', \'file\')"/><slot/></div>' },
  'a-tab-pane': { props: ['tab'], template: '<section class="pane" :data-tab="tab"><slot/></section>' },
  'a-radio-group': {
    props: ['value', 'options'], emits: ['update:value'],
    template: '<div class="file-ref"><button v-for="o in options" :key="o.value" class="opt" :data-v="o.value" @click="$emit(\'update:value\', o.value)"/></div>',
  },
  'a-button': { template: '<button><slot/></button>' },
  'a-badge': { props: ['text'], template: '<span>{{ text }}</span>' },
  'a-descriptions': { template: '<div><slot/></div>' }, 'a-descriptions-item': { template: '<div><slot/></div>' },
  'a-table': true, 'a-empty': true, 'a-tag': true, 'a-alert': true,
  'router-link': { props: ['to'], template: '<a><slot/></a>' },
  Deployments: true, EnvEditor: true, DeployDialog: true, DownDialog: true,
}

function mountDetail(permissions: string[] = ['docker:compose:read', 'docker:compose:deploy', 'docker:compose:write']) {
  useAuthStore().setPermissions(permissions)
  const api = {
    get: vi.fn().mockResolvedValue(app),
    status: vi.fn().mockResolvedValue({ status: 'not_deployed', reasons: [], head_sha: 'f'.repeat(40), deployed_sha: '', services: [] }),
    files: vi.fn().mockResolvedValue({ ref: 'head', sha: 'f'.repeat(40), path: 'apps/shop', files: [{ path: 'compose.yaml', content: 'services: {}' }] }),
    remove: vi.fn(), deploy: vi.fn(), deployments: vi.fn().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20 }),
    deployment: vi.fn(),
  }
  const wrapper = mount(AppDetail, { global: {
    provide: { dockerComposeAppApi: api }, stubs, mocks: { $t: (key: string) => key },
    directives: { permission: permissionDirective },
  } })
  return { wrapper, api }
}

describe('AppDetail', () => {
  beforeEach(() => { setActivePinia(createPinia()); route.query = {}; router.replace.mockClear() })

  it('renders the five tabs', async () => {
    const { wrapper } = mountDetail()
    await flushPromises()
    expect(wrapper.findAll('.pane').map(p => p.attributes('data-tab'))).toEqual([
      'docker.compose.tab_overview', 'docker.compose.tab_services', 'docker.compose.tab_file',
      'docker.compose.tab_env', 'docker.compose.tab_deployments',
    ])
  })

  it('switches the Compose file between head and deployed refs', async () => {
    const { wrapper, api } = mountDetail()
    await flushPromises()
    expect(api.files).not.toHaveBeenCalled()
    await wrapper.get('.goto-file').trigger('click')
    await flushPromises()
    expect(api.files).toHaveBeenLastCalledWith(7, 'head')
    await wrapper.get('.opt[data-v=deployed]').trigger('click')
    await flushPromises()
    expect(api.files).toHaveBeenLastCalledWith(7, 'deployed')
    await wrapper.get('.opt[data-v=head]').trigger('click')
    await flushPromises()
    expect(api.files).toHaveBeenLastCalledWith(7, 'head')
  })

  it('opens the requested action dialog once and clears the query', async () => {
    route.query = { action: 'down' }
    const { wrapper } = mountDetail()
    await flushPromises()
    expect(wrapper.findComponent({ name: 'DownDialog' }).props('open')).toBe(true)
    expect(router.replace).toHaveBeenCalledWith({ query: {} })
  })

  it('ignores the action query without deploy permission', async () => {
    route.query = { action: 'up' }
    const { wrapper } = mountDetail(['docker:compose:read'])
    await flushPromises()
    expect(wrapper.findComponent({ name: 'DeployDialog' }).props('open')).toBe(false)
    expect(router.replace).toHaveBeenCalledWith({ query: {} })
  })

  describe('down dialog volumes', () => {
    const summary = (id: number, action: string, status: string) => ({ id, app_id: 7, action, status, commit_sha: '', remove_volumes: false, error: '', created_at: '' })
    const detail = (id: number, volumes: string[]) => ({ ...summary(id, 'up', 'failed'), output: '', services: {}, volumes, manifest: [] })

    it('uses the newest up deployment with volumes even when it failed', async () => {
      const { wrapper, api } = mountDetail()
      api.deployments.mockResolvedValue({ items: [summary(9, 'down', 'succeeded'), summary(8, 'up', 'failed'), summary(5, 'up', 'succeeded')], total: 3, page: 1, page_size: 50 })
      api.deployment.mockImplementation(async (_: number, id: number) => detail(id, id === 8 ? ['new_vol'] : ['old_vol']))
      await flushPromises()
      await wrapper.get('.down-app').trigger('click')
      await flushPromises()
      expect(wrapper.findComponent({ name: 'DownDialog' }).props('volumes')).toEqual(['new_vol'])
      expect(wrapper.findComponent({ name: 'DownDialog' }).props('loadError')).toBe(false)
    })

    it('skips ups without volumes and keeps walking later pages', async () => {
      const { wrapper, api } = mountDetail()
      api.deployments.mockImplementation(async (_: number, params: { page?: number }) =>
        params.page === 2
          ? { items: [summary(2, 'up', 'succeeded')], total: 3, page: 2, page_size: 2 }
          : { items: [summary(4, 'up', 'failed'), summary(3, 'pull', 'succeeded')], total: 3, page: 1, page_size: 2 })
      api.deployment.mockImplementation(async (_: number, id: number) => detail(id, id === 2 ? ['page2_vol'] : []))
      await flushPromises()
      await wrapper.get('.down-app').trigger('click')
      await flushPromises()
      expect(api.deployments).toHaveBeenCalledWith(7, expect.objectContaining({ page: 2 }))
      expect(wrapper.findComponent({ name: 'DownDialog' }).props('volumes')).toEqual(['page2_vol'])
    })

    it('flags a load failure to the dialog', async () => {
      const { wrapper, api } = mountDetail()
      api.deployments.mockRejectedValue(new Error('boom'))
      await flushPromises()
      await wrapper.get('.down-app').trigger('click')
      await flushPromises()
      expect(wrapper.findComponent({ name: 'DownDialog' }).props('loadError')).toBe(true)
      expect(wrapper.findComponent({ name: 'DownDialog' }).props('volumes')).toEqual([])
    })
  })
})
