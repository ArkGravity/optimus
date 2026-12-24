/* eslint-disable vue/one-component-per-file, vue/require-prop-types */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import zhCN from '@/locales/zh-CN.json'
import enUS from '@/locales/en-US.json'
import PolicyForm from './PolicyForm.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { confirm, success, showError } = vi.hoisted(() => ({
  confirm: vi.fn(), success: vi.fn(), showError: vi.fn(),
}))
vi.mock('ant-design-vue', () => ({ Modal: { confirm }, message: { success, error: showError } }))

const Picker = defineComponent({
  name: 'PickerStub',
  props: ['value', 'options', 'disabled', 'mode'],
  emits: ['update:value', 'change', 'search'],
  setup(props) {
    return () => h('div', { 'data-disabled': String(!!props.disabled) },
      (props.options ?? []).map((o: { value: unknown }) => h('span', { class: 'opt' }, String(o.value))))
  },
})
const Input = defineComponent({
  props: ['value'], emits: ['update:value'],
  setup(props, { emit }) {
    return () => h('input', {
      value: props.value,
      onInput: (e: Event) => emit('update:value', (e.target as HTMLInputElement).value),
    })
  },
})
const Form = defineComponent({
  setup(_, { slots, expose }) {
    expose({ validate: async () => undefined, resetFields: () => undefined, clearValidate: () => undefined })
    return () => h('form', slots.default?.())
  },
})
const stubs = {
  'a-modal': {
    props: ['open'], emits: ['ok', 'cancel'],
    template: '<div v-if="open"><slot/><button class="modal-ok" @click="$emit(\'ok\')">ok</button></div>',
  },
  'a-form': Form,
  'a-form-item': { template: '<div><slot/></div>' },
  'a-input': Input, 'a-textarea': Input,
  'a-select': Picker, 'a-radio-group': Picker, 'a-checkbox-group': Picker,
  'a-alert': { props: ['message'], template: '<div class="alert">{{ message }}</div>' },
  'a-button': { template: '<button><slot/></button>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-divider': { template: '<hr/>' },
}

const accounts = [
  { id: 1, name: 'aws-prod', provider: 'aws', enabled_regions: ['us-east-1', 'us-west-2'] },
  { id: 2, name: 'gcp-eu', provider: 'gcp', enabled_regions: ['europe-west1'] },
]
const inputKeys = [
  'account_mode', 'action', 'cloud_account_id', 'confirm_all_accounts', 'description', 'families',
  'kind', 'name', 'name_pattern', 'regions', 'subject_id', 'subject_type', 'tag_exact', 'tag_present',
].sort()

const wrappers: VueWrapper[] = []
function setup() {
  const api = {
    accountOptions: vi.fn().mockResolvedValue(accounts),
    subjectOptions: vi.fn().mockResolvedValue([{ id: 9, name: 'ops' }]),
    preview: vi.fn().mockResolvedValue({ counts: { instance: 3, database: 5 } }),
    create: vi.fn().mockResolvedValue({ id: 11 }),
    update: vi.fn().mockResolvedValue({ id: 11 }),
  }
  const wrapper = mount(PolicyForm, {
    props: { open: true, initial: null },
    global: { provide: { dataPolicyApi: api }, stubs, mocks: { $t: (key: string) => key } },
  })
  wrappers.push(wrapper)
  return { api, wrapper }
}

function picker(wrapper: VueWrapper, cls: string) {
  const found = wrapper.findAllComponents(Picker).find(c => c.classes().includes(cls))
  if (!found) throw new Error(`picker ${cls} not found`)
  return found
}
async function choose(wrapper: VueWrapper, cls: string, value: unknown) {
  const p = picker(wrapper, cls)
  p.vm.$emit('update:value', value)
  p.vm.$emit('change', value)
  await flushPromises()
}
function options(wrapper: VueWrapper, cls: string) {
  return picker(wrapper, cls).findAll('.opt').map(o => o.text())
}

async function fillBasics(wrapper: VueWrapper) {
  await wrapper.get('.policy-name-input').setValue('ops read')
  await choose(wrapper, 'subject-type-select', 'group')
  await choose(wrapper, 'subject-select', 9)
}

describe('PolicyForm', () => {
  beforeEach(() => { confirm.mockReset(); success.mockReset(); showError.mockReset() })
  afterEach(() => { while (wrappers.length) wrappers.pop()?.unmount() })

  it('hides condition fields unless families are a subset of instance and database', async () => {
    const { wrapper } = setup()
    await flushPromises()
    await choose(wrapper, 'families-group', ['network'])
    expect(wrapper.find('.policy-conditions').exists()).toBe(false)
    await choose(wrapper, 'families-group', ['instance', 'network'])
    expect(wrapper.find('.policy-conditions').exists()).toBe(false)
    await choose(wrapper, 'families-group', ['instance', 'database'])
    expect(wrapper.find('.policy-conditions').exists()).toBe(true)
    expect(wrapper.get('.condition-warning').text()).toBe('system.data_policies.condition_warning')
  })

  it('keeps the condition warning copy verbatim in both locales', () => {
    expect(zhCN.system.data_policies.condition_warning).toBe('名称和标签条件跟随云上的值，云上有权限的人可以修改它们')
    expect(enUS.system.data_policies.condition_warning).toBe('Name and tag conditions follow cloud-side values that cloud users can change')
    expect(zhCN.system.data_policies.all_accounts).toBe('全部账号 (含未来账号)')
  })

  it('lists only the selected account regions and disables regions for all accounts', async () => {
    const { wrapper } = setup()
    await flushPromises()
    await choose(wrapper, 'families-group', ['instance'])
    await choose(wrapper, 'account-select', 2)
    expect(options(wrapper, 'region-select')).toEqual(['europe-west1'])
    await choose(wrapper, 'account-select', 1)
    expect(options(wrapper, 'region-select')).toEqual(['us-east-1', 'us-west-2'])
    expect(picker(wrapper, 'region-select').attributes('data-disabled')).toBe('false')

    await choose(wrapper, 'account-select', 'all')
    confirm.mock.calls[0]![0].onOk()
    await flushPromises()
    expect(picker(wrapper, 'region-select').attributes('data-disabled')).toBe('true')
  })

  it('requires confirmation for all accounts and sends confirm_all_accounts', async () => {
    const { api, wrapper } = setup()
    await flushPromises()
    await fillBasics(wrapper)
    await choose(wrapper, 'families-group', ['network', 'network'])

    // Cancelling the confirmation leaves the account unselected.
    await choose(wrapper, 'account-select', 'all')
    expect(confirm).toHaveBeenCalledTimes(1)
    confirm.mock.calls[0]![0].onCancel?.()
    await flushPromises()
    expect(picker(wrapper, 'account-select').props('value')).toBeUndefined()

    await choose(wrapper, 'account-select', 'all')
    expect(confirm).toHaveBeenCalledTimes(2)
    confirm.mock.calls[1]![0].onOk()
    await flushPromises()
    expect(picker(wrapper, 'account-select').props('value')).toBe('all')

    await wrapper.get('.modal-ok').trigger('click')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(1)
    const body = api.create.mock.calls[0]![0]
    expect(Object.keys(body).sort()).toEqual(inputKeys)
    expect(body).toMatchObject({
      name: 'ops read', subject_type: 'group', subject_id: 9, kind: 'resource_read',
      account_mode: 'all', cloud_account_id: null, families: ['network'], regions: [],
      name_pattern: '', tag_exact: {}, tag_present: [], action: '', confirm_all_accounts: true,
    })
    expect(wrapper.emitted('saved')).toHaveLength(1)
  })

  it('sends a single-account policy without the all-accounts flag', async () => {
    const { api, wrapper } = setup()
    await flushPromises()
    await fillBasics(wrapper)
    await choose(wrapper, 'families-group', ['instance'])
    await choose(wrapper, 'account-select', 1)
    expect(confirm).not.toHaveBeenCalled()
    await choose(wrapper, 'region-select', ['us-west-2'])
    await wrapper.get('.modal-ok').trigger('click')
    await flushPromises()
    expect(api.create.mock.calls[0]![0]).toMatchObject({
      account_mode: 'one', cloud_account_id: 1, families: ['instance'], regions: ['us-west-2'],
      confirm_all_accounts: false,
    })
  })

  it('renders per-family preview counts', async () => {
    const { api, wrapper } = setup()
    await flushPromises()
    await choose(wrapper, 'families-group', ['instance', 'database'])
    await choose(wrapper, 'account-select', 1)
    await wrapper.get('.preview-btn').trigger('click')
    await flushPromises()
    expect(api.preview).toHaveBeenCalledTimes(1)
    expect(Object.keys(api.preview.mock.calls[0]![0]).sort()).toEqual(inputKeys)
    const counts = wrapper.findAll('.preview-count').map(c => [c.attributes('data-family'), c.get('.preview-count-value').text()])
    expect(counts).toEqual([['instance', '3'], ['database', '5']])
  })
})
