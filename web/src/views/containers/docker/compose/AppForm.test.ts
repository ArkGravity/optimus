/* eslint-disable vue/require-prop-types */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { BizError } from '@/utils/http-error'
import AppForm from './AppForm.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { showError } = vi.hoisted(() => ({ showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success: vi.fn(), error: showError } }))

const AInput = defineComponent({
  props: ['value'], emits: ['update:value'],
  setup: (props, { emit, attrs }) => () => h('input', { ...attrs, value: props.value, onInput: (e: Event) => emit('update:value', (e.target as HTMLInputElement).value) }),
})
const stubs = {
  'a-modal': { template: '<div><slot/><slot name="footer"/></div>' },
  'a-form': { template: '<form><slot/></form>', methods: { validate: () => Promise.resolve() } },
  'a-form-item': { template: '<div><slot/></div>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-textarea': true, 'a-input': AInput,
  'a-select': { props: ['value', 'options', 'disabled'], template: '<div class="sel" :data-disabled="disabled"><i v-for="o in options" class="o">{{ o.label }}</i></div>' },
}

const initial = { id: 7, name: 'shop', description: '', repo_id: 1, branch: 'main', path: 'apps/shop', host_id: 2, project_name: 'shop', ever_deployed: true }
const hostApi = { list: vi.fn().mockResolvedValue({ items: [{ id: 2, name: 'build-01' }] }) }

function mountForm(repoApi: object, appApi: object, props: object = { open: true, initial }) {
  return mount(AppForm, {
    props: props as never,
    global: { stubs, mocks: { $t: (key: string) => key }, provide: {
      gitRepoApi: repoApi, dockerComposeAppApi: appApi, dockerHostApi: hostApi,
    } },
  })
}

describe('AppForm', () => {
  beforeEach(() => { showError.mockClear() })

  it('loads branches from Credentials and compose directories from repo-dirs', async () => {
    const repoApi = {
      list: vi.fn().mockResolvedValue({ items: [{ id: 1, name: 'infra' }] }),
      branches: vi.fn().mockResolvedValue({ branches: ['main'], default_branch: 'main' }),
    }
    const appApi = { update: vi.fn(), repoDirs: vi.fn().mockResolvedValue({ branch: 'main', dirs: ['apps/shop', 'apps/cart'] }) }
    const wrapper = mountForm(repoApi, appApi)
    await flushPromises()
    expect(repoApi.branches).toHaveBeenCalledWith(1)
    expect(appApi.repoDirs).toHaveBeenCalledWith(1, 'main')
    expect(wrapper.text()).toContain('apps/cart')
    // Host and project are immutable after the first deployment.
    expect(wrapper.get('.f-host').attributes('data-disabled')).toBe('true')
    expect(wrapper.get('.f-project').attributes('disabled')).toBeDefined()
  })

  it('links to the Credentials Git repositories page', async () => {
    const repoApi = { list: vi.fn().mockResolvedValue({ items: [] }), branches: vi.fn() }
    const wrapper = mountForm(repoApi, { repoDirs: vi.fn() }, { open: true, initial: null })
    await flushPromises()
    const link = wrapper.get('a.manage-git-repos')
    expect(link.attributes('href')).toBe('/credentials/git-repos')
    expect(link.text()).toBe('docker.compose.manage_git_repos')
  })

  it('shows an error instead of an empty picker when listing repositories is forbidden', async () => {
    const forbidden = new BizError(40301, 'forbidden', 'auth.forbidden')
    const repoApi = { list: vi.fn().mockRejectedValue(forbidden), branches: vi.fn() }
    const wrapper = mountForm(repoApi, { repoDirs: vi.fn() }, { open: true, initial: null })
    await flushPromises()
    expect(wrapper.get('.repos-error').text()).toBe('docker.compose.git_repos_load_failed')
  })
})
