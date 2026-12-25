import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Form, Input } from 'ant-design-vue'
import UserEditModal from '../UserEditModal.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string, args?: Record<string, unknown>) => args ? `${key}:${JSON.stringify(args)}` : key }) }))

beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => { document.body.innerHTML = ''; vi.unstubAllGlobals() })

function setup() {
  const userApi = { create: vi.fn().mockResolvedValue({ id: 1 }), update: vi.fn() }
  const wrapper = mount(UserEditModal, { attachTo: document.body, props: { open: true, initial: null }, global: {
    provide: { userApi },
    components: { AForm: Form, AFormItem: Form.Item, AInput: Input, AInputPassword: Input.Password },
    stubs: { 'a-modal': { emits: ['ok'], template: '<div><slot/><button class="ok" @click="$emit(\'ok\')">ok</button></div>' } },
    mocks: { $t: (key: string) => key },
  } })
  return { wrapper, userApi }
}

async function usernameError(value: string) {
  const { wrapper, userApi } = setup()
  const inputs = wrapper.findAll('input')
  await inputs[0]!.setValue(value)
  await inputs[1]!.setValue('v1@example.com')
  await inputs[2]!.setValue('password-123')
  await wrapper.get('.ok').trigger('click')
  await flushPromises()
  await new Promise(resolve => setTimeout(resolve, 0))
  await flushPromises()
  const error = wrapper.find('.ant-form-item-explain-error')
  const text = error.exists() ? error.text() : ''
  wrapper.unmount()
  return { text, userApi }
}

describe('user edit modal username rules', () => {
  it('reports the 3–64 character range, not "required", for a short username', async () => {
    const { text, userApi } = await usernameError('v1')
    expect(text).toBe('form.length_range:{"min":3,"max":64}')
    expect(userApi.create).not.toHaveBeenCalled()
  })
  it('reports "required" for an empty username', async () => {
    const { text } = await usernameError('')
    expect(text).toBe('form.required')
  })
})
