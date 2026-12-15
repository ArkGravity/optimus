import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import EnvEditor from './EnvEditor.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { success, showError } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))

const stubs = {
  'a-textarea': {
    props: ['value'], emits: ['update:value'],
    template: '<textarea :value="value" @input="$emit(\'update:value\', $event.target.value)" />',
  },
  'a-input': {
    props: ['value'], emits: ['update:value'],
    template: '<input type="text" :value="value" @input="$emit(\'update:value\', $event.target.value)" />',
  },
  'a-input-password': {
    props: ['value'], emits: ['update:value'],
    template: '<input type="password" :value="value" @input="$emit(\'update:value\', $event.target.value)" />',
  },
  'a-button': { template: '<button><slot/></button>' },
  'a-tag': { template: '<span class="key"><slot/></span>' },
  'a-alert': { template: '<div class="alert"><slot/></div>' },
  'a-popconfirm': { emits: ['confirm'], template: '<span><slot/><button class="confirm" @click="$emit(\'confirm\')">ok</button></span>' },
}

function mountEditor(keys = ['DB_PASSWORD', 'API_TOKEN']) {
  const api = { putEnv: vi.fn().mockResolvedValue({ keys: ['API_TOKEN', 'NEW'], revision: 4 }) }
  const wrapper = mount(EnvEditor, {
    props: { appId: 7, keys },
    global: { provide: { dockerComposeAppApi: api }, stubs, mocks: { $t: (key: string) => key } },
  })
  return { wrapper, api }
}

describe('EnvEditor', () => {
  beforeEach(() => { success.mockClear(); showError.mockClear() })

  it('shows key names only and never prefills any value field', () => {
    const { wrapper } = mountEditor()
    expect(wrapper.findAll('.key').map(k => k.text())).toEqual(['DB_PASSWORD', 'API_TOKEN'])
    for (const el of wrapper.findAll('input, textarea')) expect((el.element as HTMLInputElement).value).toBe('')
  })

  it('removing one key sends only unset for that key', async () => {
    const { wrapper, api } = mountEditor()
    await wrapper.findAll('.confirm')[0]!.trigger('click')
    await flushPromises()
    expect(api.putEnv).toHaveBeenCalledTimes(1)
    expect(api.putEnv).toHaveBeenCalledWith(7, { unset: ['DB_PASSWORD'] })
    expect(wrapper.findAll('.key').map(k => k.text())).toEqual(['API_TOKEN', 'NEW'])
    expect(wrapper.emitted('saved')![0]).toEqual([{ keys: ['API_TOKEN', 'NEW'], revision: 4 }])
  })

  it('adding a variable sends only set, clears the value and never renders it', async () => {
    const { wrapper, api } = mountEditor()
    await wrapper.get('.env-key').setValue('NEW')
    await wrapper.get('.env-value').setValue('s3cret=1')
    await wrapper.get('.add-env').trigger('click')
    await flushPromises()
    expect(api.putEnv).toHaveBeenCalledWith(7, { set: { NEW: 's3cret=1' } })
    expect((wrapper.get('.env-value').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('.env-key').element as HTMLInputElement).value).toBe('')
    expect(wrapper.html()).not.toContain('s3cret')
  })

  it('blocks empty and malformed submissions client-side', async () => {
    const { wrapper, api } = mountEditor()
    await wrapper.get('.add-env').trigger('click')
    await wrapper.get('.apply-bulk').trigger('click')
    await wrapper.get('.env-key').setValue('1bad')
    await wrapper.get('.add-env').trigger('click')
    await wrapper.get('.env-bulk').setValue('not a pair')
    await wrapper.get('.apply-bulk').trigger('click')
    await flushPromises()
    expect(api.putEnv).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledTimes(4)
  })

  it('bulk paste sends set only and never implies removal', async () => {
    const { wrapper, api } = mountEditor()
    await wrapper.get('.env-bulk').setValue('# comment\nA=1\nB=two=2\n\n')
    await wrapper.get('.apply-bulk').trigger('click')
    await flushPromises()
    expect(api.putEnv).toHaveBeenCalledWith(7, { set: { A: '1', B: 'two=2' } })
    expect((wrapper.get('.env-bulk').element as HTMLTextAreaElement).value).toBe('')
  })
})
