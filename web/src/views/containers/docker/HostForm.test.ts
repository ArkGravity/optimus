/* eslint-disable vue/require-prop-types, vue/one-component-per-file */
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import HostForm from './HostForm.vue'
import type { DockerHost } from '@/types/docker'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError, warning } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn(), warning: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError, warning } }))

// The form stub validates successfully so the probe and save paths run.
const AForm = defineComponent({
  setup(_, { expose, slots }) {
    expose({ validate: () => Promise.resolve() })
    return () => h('form', slots.default?.())
  },
})
const AInput = defineComponent({
  props: ['value'],
  emits: ['update:value'],
  setup(props, { emit }) {
    return () => h('input', {
      value: props.value,
      onInput: (e: Event) => emit('update:value', (e.target as HTMLInputElement).value),
    })
  },
})
const stubs = {
  'a-modal': { template: '<div><slot/><slot name="footer"/></div>' },
  'a-form': AForm,
  'a-form-item': { template: '<div><slot/></div>' },
  'a-input': AInput,
  'a-input-password': AInput,
  'a-textarea': AInput,
  'a-input-number': true,
  'a-radio-group': { template: '<div><slot/></div>' },
  'a-radio-button': true,
  'a-select': true,
  'a-button': { template: '<button @click="$emit(\'click\')"><slot/></button>', emits: ['click'] },
}

const saved: DockerHost = {
  id: 7, name: 'edge', description: '', host: '10.0.0.7', port: 22, socket_path: '/var/run/docker.sock',
  auth_type: 'password', username: 'deploy', created_at: '', updated_at: '',
}

function mountForm(initial: DockerHost | null, probe: Record<string, unknown>) {
  const hostApi = {
    probe: vi.fn().mockResolvedValue(probe),
    create: vi.fn().mockResolvedValue({ ...saved, id: 9 }),
    update: vi.fn().mockResolvedValue(saved),
    test: vi.fn().mockResolvedValue({ ok: true, checked_at: '' }),
  }
  const sshKeyApi = { list: vi.fn().mockResolvedValue({ items: [] }) }
  const wrapper = mount(HostForm, {
    props: { open: true, initial },
    global: { provide: { dockerHostApi: hostApi, sshKeyApi }, stubs, mocks: { $t: (key: string) => key } },
  })
  return { wrapper, hostApi }
}

const rootInput = (wrapper: ReturnType<typeof mount>) => wrapper.find('.compose-root input, input.compose-root')
const buttons = (wrapper: ReturnType<typeof mount>) => wrapper.findAll('button')

describe('HostForm compose directory', () => {
  beforeEach(() => {
    success.mockClear()
    showError.mockClear()
    warning.mockClear()
  })

  it('fills the detected directory from the probe and saves it with the host', async () => {
    const { wrapper, hostApi } = mountForm(null, {
      ok: true, server_version: '27.3.1', checked_at: '',
      compose: { ok: true, root: '/home/deploy/optimus-compose', version: '2.29.0' },
    })
    await flushPromises()
    await buttons(wrapper)[1]!.trigger('click') // Test connection
    await flushPromises()
    expect(hostApi.probe).toHaveBeenCalledWith(expect.objectContaining({ compose_root: undefined }))
    expect((rootInput(wrapper).element as HTMLInputElement).value).toBe('/home/deploy/optimus-compose')
    expect(success).toHaveBeenCalledWith('docker.host.test_ok_compose')

    await buttons(wrapper)[2]!.trigger('click') // Save
    await flushPromises()
    expect(hostApi.probe).toHaveBeenLastCalledWith(expect.objectContaining({ compose_root: '/home/deploy/optimus-compose' }))
    expect(hostApi.create).toHaveBeenCalledWith(expect.objectContaining({ compose_root: '/home/deploy/optimus-compose' }))
  })

  it('warns about a failed compose check but still saves the host', async () => {
    const { wrapper, hostApi } = mountForm(null, {
      ok: true, server_version: '27.3.1', checked_at: '',
      compose: { ok: false, root: '/opt/optimus/compose', message_key: 'docker.host.compose.root_not_writable', message: 'x' },
    })
    await flushPromises()
    await rootInput(wrapper).setValue('/opt/optimus/compose')
    await buttons(wrapper)[2]!.trigger('click')
    await flushPromises()
    expect(warning).toHaveBeenCalledWith('docker.host.compose_check.root_not_writable')
    expect(hostApi.create).toHaveBeenCalledWith(expect.objectContaining({ compose_root: '/opt/optimus/compose' }))
  })

  it('sends a changed directory in the update patch only', async () => {
    const initial = { ...saved, compose_root: '/home/deploy/optimus-compose' }
    const probe = { ok: true, checked_at: '', compose: { ok: true, root: '/srv/compose' } }
    const { wrapper, hostApi } = mountForm(initial, probe)
    await flushPromises()
    expect((rootInput(wrapper).element as HTMLInputElement).value).toBe('/home/deploy/optimus-compose')
    await buttons(wrapper)[2]!.trigger('click')
    await flushPromises()
    expect(hostApi.update).not.toHaveBeenCalled()

    await rootInput(wrapper).setValue(' /srv/compose ')
    await buttons(wrapper)[2]!.trigger('click')
    await flushPromises()
    expect(hostApi.update).toHaveBeenCalledWith(7, { compose_root: '/srv/compose' })
  })
})
