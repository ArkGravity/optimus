/* eslint-disable vue/require-prop-types, vue/one-component-per-file */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import GitRepoEditModal from './GitRepoEditModal.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))

const AInput = defineComponent({
  props: ['value'], emits: ['update:value'],
  setup: (props, { emit, attrs }) => () => h('input', { ...attrs, value: props.value, onInput: (e: Event) => emit('update:value', (e.target as HTMLInputElement).value) }),
})
const ASelect = defineComponent({
  props: ['value', 'options'], emits: ['update:value'],
  setup: (props) => () => h('div', { class: 'ssh-select' }, (props.options ?? []).map((o: { label: string }) => h('span', { class: 'opt' }, o.label))),
})
const stubs = {
  'a-modal': { template: '<div><slot/><slot name="footer"/></div>' },
  'a-form': { template: '<form><slot/></form>', methods: { validate: () => Promise.resolve() } },
  'a-form-item': { template: '<div><slot/></div>' },
  'a-radio-group': { props: ['value'], emits: ['update:value'], template: '<div class="auth" :data-value="value"><button class="pick-ssh" @click="$emit(\'update:value\', \'ssh_key\')"/><slot/></div>' },
  'a-radio-button': { template: '<span><slot/></span>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-alert': { template: '<div class="alert"><slot/></div>' },
  'a-textarea': true,
  'a-input': AInput, 'a-input-password': AInput, 'a-select': ASelect,
}

const keys = { items: [{ id: 9, name: 'deploy-key', username: 'git' }], total: 1, page: 1, page_size: 200 }

function mountForm(initial: unknown = null) {
  const repoApi = {
    probe: vi.fn().mockResolvedValue({ ok: true, branches: ['main', 'dev'], default_branch: 'main', host_key_fingerprint: 'SHA256:abc', checked_at: '' }),
    create: vi.fn().mockResolvedValue({ id: 1 }), update: vi.fn().mockResolvedValue({ id: 1 }),
  }
  const sshKeyApi = { list: vi.fn().mockResolvedValue(keys) }
  const wrapper = mount(GitRepoEditModal, {
    props: { open: true, initial: initial as never },
    global: { provide: { gitRepoApi: repoApi, sshKeyApi }, stubs, mocks: { $t: (key: string, params?: object) => key + (params ? JSON.stringify(params) : '') } },
  })
  return { wrapper, repoApi, sshKeyApi }
}
const auth = (w: ReturnType<typeof mountForm>['wrapper']) => w.get('.auth').attributes('data-value')

describe('GitRepoEditModal', () => {
  beforeEach(() => { success.mockClear(); showError.mockClear() })

  it('preselects the auth type from the URL scheme', async () => {
    const { wrapper } = mountForm()
    await flushPromises()
    await wrapper.get('.f-url').setValue('git@git.example.com:team/app.git')
    expect(auth(wrapper)).toBe('ssh_key')
    await wrapper.get('.f-url').setValue('https://git.example.com/team/app.git')
    expect(auth(wrapper)).toBe('none')
  })

  it('shows a validation error on a scheme and auth mismatch and blocks the probe', async () => {
    const { wrapper, repoApi } = mountForm()
    await flushPromises()
    await wrapper.get('.f-url').setValue('https://git.example.com/team/app.git')
    await wrapper.get('.pick-ssh').trigger('click')
    await flushPromises()
    expect(wrapper.find('.url-auth-error').exists()).toBe(true)
    await wrapper.get('.test-connection').trigger('click')
    await flushPromises()
    expect(repoApi.probe).not.toHaveBeenCalled()
  })

  it('loads SSH key options and has no username field in SSH mode', async () => {
    const { wrapper, sshKeyApi } = mountForm()
    await flushPromises()
    await wrapper.get('.f-url').setValue('git@git.example.com:team/app.git')
    await flushPromises()
    expect(sshKeyApi.list).toHaveBeenCalled()
    expect(wrapper.text()).toContain('deploy-key')
    expect(wrapper.find('.f-username').exists()).toBe(false)
    expect(wrapper.find('a.ssh-keys-link').attributes('target')).toBe('_blank')
  })

  it('Test connection shows branch count, default branch and fingerprint', async () => {
    const { wrapper, repoApi } = mountForm()
    await flushPromises()
    await wrapper.get('.f-name').setValue('app')
    await wrapper.get('.f-url').setValue('git@git.example.com:team/app.git')
    await wrapper.get('.test-connection').trigger('click')
    await flushPromises()
    expect(repoApi.probe).toHaveBeenCalledOnce()
    expect(wrapper.get('.probe-result').text()).toContain('SHA256:abc')
    expect(wrapper.get('.probe-result').text()).toContain('main')
  })

  it('Save probes before creating', async () => {
    const { wrapper, repoApi } = mountForm()
    const order: string[] = []
    repoApi.probe.mockImplementation(async () => { order.push('probe'); return { ok: true, branches: [], checked_at: '' } })
    repoApi.create.mockImplementation(async () => { order.push('create'); return { id: 1 } })
    await flushPromises()
    await wrapper.get('.f-name').setValue('app')
    await wrapper.get('.f-url').setValue('https://git.example.com/team/app.git')
    await wrapper.get('.save-repo').trigger('click')
    await flushPromises()
    expect(order).toEqual(['probe', 'create'])
    expect(repoApi.create.mock.calls[0]?.[0]).toMatchObject({ name: 'app', auth_type: 'none' })
  })

  it('does not save when the probe fails', async () => {
    const { wrapper, repoApi } = mountForm()
    repoApi.probe.mockResolvedValue({ ok: false, message: 'denied', checked_at: '' })
    await flushPromises()
    await wrapper.get('.f-name').setValue('app')
    await wrapper.get('.f-url').setValue('https://git.example.com/team/app.git')
    await wrapper.get('.save-repo').trigger('click')
    await flushPromises()
    expect(repoApi.create).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('denied')
  })

  it('keeps the stored token on edit when the token field is empty', async () => {
    const initial = { id: 3, name: 'app', description: '', url: 'https://git.example.com/a.git', auth_type: 'token', username: 'bot', has_token: true, host_key_fingerprint: '', created_at: '', updated_at: '' }
    const { wrapper, repoApi } = mountForm(initial)
    await flushPromises()
    await wrapper.get('.f-name').setValue('renamed')
    await wrapper.get('.save-repo').trigger('click')
    await flushPromises()
    expect(repoApi.probe.mock.calls[0]?.[0]).toMatchObject({ repo_id: 3 })
    expect(repoApi.update).toHaveBeenCalledWith(3, { name: 'renamed' })
  })
})
