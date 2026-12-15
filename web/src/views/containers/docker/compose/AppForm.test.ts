/* eslint-disable vue/require-prop-types */
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import AppForm from './AppForm.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('ant-design-vue', () => ({ message: { success: vi.fn(), error: vi.fn() } }))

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

describe('AppForm', () => {
  it('loads branches and compose directories for the selected repository', async () => {
    const repoApi = {
      list: vi.fn().mockResolvedValue({ items: [{ id: 1, name: 'infra' }] }),
      branches: vi.fn().mockResolvedValue({ branches: ['main'], default_branch: 'main' }),
      composeDirs: vi.fn().mockResolvedValue({ branch: 'main', dirs: ['apps/shop'] }),
    }
    const initial = { id: 7, name: 'shop', description: '', repo_id: 1, branch: 'main', path: 'apps/shop', host_id: 2, project_name: 'shop', ever_deployed: true }
    const wrapper = mount(AppForm, {
      props: { open: true, initial: initial as never },
      global: { stubs, mocks: { $t: (key: string) => key }, provide: {
        dockerGitRepoApi: repoApi, dockerComposeAppApi: { update: vi.fn() },
        dockerHostApi: { list: vi.fn().mockResolvedValue({ items: [{ id: 2, name: 'build-01' }] }) },
      } },
    })
    await flushPromises()
    expect(repoApi.branches).toHaveBeenCalledWith(1)
    expect(repoApi.composeDirs).toHaveBeenCalledWith(1, 'main')
    expect(wrapper.text()).toContain('apps/shop')
    // Host and project are immutable after the first deployment.
    expect(wrapper.get('.f-host').attributes('data-disabled')).toBe('true')
    expect(wrapper.get('.f-project').attributes('disabled')).toBeDefined()
  })
})
