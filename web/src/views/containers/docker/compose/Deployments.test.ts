import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import Deployments from './Deployments.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('ant-design-vue', () => ({ message: { success: vi.fn(), error: vi.fn() } }))

const dep = (status: string) => ({
  id: 3, app_id: 7, action: 'up', commit_sha: 'a'.repeat(40), remove_volumes: false, status, error: '',
  created_at: '2026-12-14T10:00:00Z',
})
const stubs = {
  'a-button': { template: '<button><slot/></button>' },
  'a-badge': { props: ['text'], template: '<span class="badge">{{ text }}</span>' },
  'a-table': { props: ['dataSource'], template: '<div class="rows"><div v-for="r in dataSource" :key="r.id" class="row">{{ r.id }}</div></div>' },
  'a-spin': { template: '<div><slot/></div>' },
  'a-empty': true,
}

function mountDeployments(statuses: string[]) {
  const list = vi.fn()
  statuses.forEach(s => list.mockResolvedValueOnce({ items: [dep(s)], total: 1, page: 1, page_size: 20 }))
  list.mockResolvedValue({ items: [dep(statuses[statuses.length - 1]!)], total: 1, page: 1, page_size: 20 })
  const api = {
    deployments: list,
    deployment: vi.fn().mockResolvedValue({ ...dep('running'), output: 'pulling...', services: {}, volumes: [], manifest: [] }),
  }
  const wrapper = mount(Deployments, {
    props: { appId: 7 }, global: { provide: { dockerComposeAppApi: api }, stubs, mocks: { $t: (key: string) => key } },
  })
  return { wrapper, api }
}

describe('Deployments', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('polls every 3 seconds while the latest deployment is active and stops when it finishes', async () => {
    const { api } = mountDeployments(['pending', 'running', 'succeeded'])
    await flushPromises()
    expect(api.deployments).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(2999)
    expect(api.deployments).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(api.deployments).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(3000)
    expect(api.deployments).toHaveBeenCalledTimes(3)
    await vi.advanceTimersByTimeAsync(30000)
    expect(api.deployments).toHaveBeenCalledTimes(3)
  })

  it('stops polling when unmounted', async () => {
    const { wrapper, api } = mountDeployments(['running'])
    await flushPromises()
    await vi.advanceTimersByTimeAsync(3000)
    expect(api.deployments).toHaveBeenCalledTimes(2)
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(30000)
    expect(api.deployments).toHaveBeenCalledTimes(2)
  })

  it('shows the output of the latest deployment', async () => {
    const { wrapper, api } = mountDeployments(['succeeded'])
    await flushPromises()
    expect(api.deployment).toHaveBeenCalledWith(7, 3)
    expect(wrapper.get('.deployment-output').text()).toContain('pulling...')
  })
})
