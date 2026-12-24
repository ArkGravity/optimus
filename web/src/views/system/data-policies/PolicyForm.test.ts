/* eslint-disable vue/one-component-per-file, vue/require-prop-types */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { Form as AForm, FormItem as AFormItem } from 'ant-design-vue'
import type * as AntDesignVue from 'ant-design-vue'
import type { PolicyView } from '@/api/data-policy'
import zhCN from '@/locales/zh-CN.json'
import enUS from '@/locales/en-US.json'
import { BizError } from '@/utils/http-error'
import { useAuthStore } from '@/stores/auth'
import PolicyForm from './PolicyForm.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const { confirm, success, showError } = vi.hoisted(() => ({
  confirm: vi.fn(), success: vi.fn(), showError: vi.fn(),
}))
vi.mock('ant-design-vue', async importOriginal => ({
  ...await importOriginal<typeof AntDesignVue>(),
  Modal: { confirm },
  message: { success, error: showError },
}))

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

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>(res => { resolve = res })
  return { promise, resolve }
}
function policy(over: Partial<PolicyView> = {}): PolicyView {
  return {
    id: 21, name: 'web read', description: '', subject_type: 'group', subject_id: 9, subject_name: 'ops',
    kind: 'resource_read', account_mode: 'one', cloud_account_id: 1, account_name: 'aws-prod',
    families: ['instance'], regions: ['us-east-1'], name_pattern: '', tag_exact: {}, tag_present: [],
    action: '', created_by: null, created_at: '', updated_at: '', ...over,
  }
}

const wrappers: VueWrapper[] = []
function setup(initial: PolicyView | null = null, overrides: Record<string, unknown> = {}, realForm = false) {
  const api = {
    accountOptions: vi.fn().mockResolvedValue(accounts),
    subjectOptions: vi.fn().mockResolvedValue([{ id: 9, name: 'ops' }]),
    preview: vi.fn().mockResolvedValue({ counts: { instance: 3, database: 5 } }),
    create: vi.fn().mockResolvedValue({ id: 11 }),
    update: vi.fn().mockResolvedValue({ id: 11 }),
    ...overrides,
  }
  const { 'a-form': _form, 'a-form-item': _item, ...rest } = stubs
  const wrapper = mount(PolicyForm, {
    props: { open: true, initial },
    global: realForm
      ? { provide: { dataPolicyApi: api }, stubs: rest, components: { 'a-form': AForm, 'a-form-item': AFormItem }, mocks: { $t: (key: string) => key } }
      : { provide: { dataPolicyApi: api }, stubs, mocks: { $t: (key: string) => key } },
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

async function ok(wrapper: VueWrapper) {
  await wrapper.get('.modal-ok').trigger('click')
  await flushPromises()
}
function tagRows(wrapper: VueWrapper) {
  return wrapper.findAll('.tag-exact-row')
}
async function setTagRow(wrapper: VueWrapper, i: number, key: string, value: string) {
  const inputs = tagRows(wrapper)[i]!.findAll('input')
  await inputs[0]!.setValue(key)
  await inputs[1]!.setValue(value)
}

async function fillBasics(wrapper: VueWrapper) {
  await wrapper.get('.policy-name-input').setValue('ops read')
  await choose(wrapper, 'subject-type-select', 'group')
  await choose(wrapper, 'subject-select', 9)
}

describe('PolicyForm', () => {
  beforeEach(() => {
    confirm.mockReset(); success.mockReset(); showError.mockReset()
    setActivePinia(createPinia())
    useAuthStore().setPermissions(['system:data_policy:read', 'system:data_policy:write', 'system:user:read', 'system:role:read'])
  })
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

  it('keeps regions on an edit that changes only the name', async () => {
    const { api, wrapper } = setup(policy())
    await flushPromises()
    await wrapper.get('.policy-name-input').setValue('renamed')
    await ok(wrapper)
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(api.update.mock.calls[0]![0]).toBe(21)
    expect(api.update.mock.calls[0]![1]).toMatchObject({ name: 'renamed', regions: ['us-east-1'] })
  })

  it('sends the opened version and keeps the draft when another editor saved first', async () => {
    const version = '2026-12-24T10:00:00.123456Z'
    const update = vi.fn().mockRejectedValue(new BizError(46103, 'data policy changed since it was opened; reload and review', 'data_policy.version_conflict'))
    const { api, wrapper } = setup(policy({ updated_at: version }), { update })
    await flushPromises()
    await wrapper.get('.policy-name-input').setValue('mine')
    await ok(wrapper)
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(api.update.mock.calls[0]![1]).toMatchObject({ name: 'mine', expected_updated_at: version })
    expect(success).not.toHaveBeenCalled()
    expect(wrapper.emitted('update:open')).toBeUndefined()
    expect(wrapper.emitted('saved')).toBeUndefined()
    expect((wrapper.get('.policy-name-input').element as HTMLInputElement).value).toBe('mine')
    expect(wrapper.get('[data-testid="policy-stale"]').text()).toContain('system.data_policies.stale')
  })

  it('shows regions the account no longer enables and blocks saving until they are removed', async () => {
    const { api, wrapper } = setup(policy({ regions: ['ap-old', 'us-east-1'] }))
    await flushPromises()
    expect(options(wrapper, 'region-select')).toEqual(['us-east-1', 'us-west-2', 'ap-old'])
    expect(picker(wrapper, 'region-select').props('value')).toEqual(['ap-old', 'us-east-1'])
    await wrapper.get('.policy-name-input').setValue('renamed')
    await ok(wrapper)
    expect(api.update).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('system.data_policies.regions_stale')

    await choose(wrapper, 'region-select', ['us-east-1'])
    await ok(wrapper)
    expect(api.update.mock.calls[0]![1]).toMatchObject({ regions: ['us-east-1'] })
  })

  it('blocks save and preview until account options load, then keeps the regions', async () => {
    const slow = deferred<typeof accounts>()
    const { api, wrapper } = setup(policy(), { accountOptions: vi.fn().mockReturnValue(slow.promise) })
    await flushPromises()
    await ok(wrapper)
    await wrapper.get('.preview-btn').trigger('click')
    await flushPromises()
    expect(api.update).not.toHaveBeenCalled()
    expect(api.preview).not.toHaveBeenCalled()

    slow.resolve(accounts)
    await flushPromises()
    await ok(wrapper)
    expect(api.update.mock.calls[0]![1]).toMatchObject({ regions: ['us-east-1'] })
  })

  it('ignores account options that arrive for an earlier dialog', async () => {
    const first = deferred<typeof accounts>()
    const second = deferred<typeof accounts>()
    const accountOptions = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const { api, wrapper } = setup(policy(), { accountOptions })
    await flushPromises()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true, initial: policy({ id: 22, regions: ['us-west-2'] }) })
    await flushPromises()
    second.resolve(accounts)
    await flushPromises()
    first.resolve([])
    await flushPromises()
    expect(options(wrapper, 'region-select')).toEqual(['us-east-1', 'us-west-2'])
    await ok(wrapper)
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(api.update.mock.calls[0]![0]).toBe(22)
    expect(api.update.mock.calls[0]![1]).toMatchObject({ regions: ['us-west-2'] })
  })

  it('confirms before switching to all accounts drops regions, and cancel restores them', async () => {
    const { wrapper } = setup(policy())
    await flushPromises()
    await choose(wrapper, 'account-select', 'all')
    expect(confirm.mock.calls[0]![0].content).toContain('system.data_policies.all_accounts_drops_regions')
    confirm.mock.calls[0]![0].onCancel()
    await flushPromises()
    expect(picker(wrapper, 'account-select').props('value')).toBe(1)
    expect(picker(wrapper, 'region-select').props('value')).toEqual(['us-east-1'])
  })

  it('confirms before a family without conditions drops existing conditions', async () => {
    const { api, wrapper } = setup(policy({ name_pattern: 'web-*' }))
    await flushPromises()
    await choose(wrapper, 'families-group', ['instance', 'network'])
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm.mock.calls[0]![0].content).toContain('web-*')
    confirm.mock.calls[0]![0].onCancel()
    await flushPromises()
    expect(picker(wrapper, 'families-group').props('value')).toEqual(['instance'])
    expect(wrapper.find('.policy-conditions').exists()).toBe(true)
    await ok(wrapper)
    expect(api.update.mock.calls[0]![1]).toMatchObject({ families: ['instance'], name_pattern: 'web-*', regions: ['us-east-1'] })

    await choose(wrapper, 'families-group', ['instance', 'network'])
    confirm.mock.calls[1]![0].onOk()
    await flushPromises()
    expect(wrapper.find('.policy-conditions').exists()).toBe(false)
    await ok(wrapper)
    expect(api.update.mock.calls[1]![1]).toMatchObject({ families: ['instance', 'network'], name_pattern: '', regions: [] })
  })

  it('serialises exact tags as own keys, keeps empty values and rejects duplicate or keyless rows', async () => {
    const { api, wrapper } = setup(policy({ regions: [] }))
    await flushPromises()
    await wrapper.get('.add-tag-exact').trigger('click')
    await wrapper.get('.add-tag-exact').trigger('click')
    await setTagRow(wrapper, 0, 'env', 'a')
    await setTagRow(wrapper, 1, 'env', 'b')
    await ok(wrapper)
    expect(api.update).not.toHaveBeenCalled()
    expect(showError).toHaveBeenLastCalledWith('system.data_policies.tag_key_duplicate')

    await setTagRow(wrapper, 1, '', 'b')
    await ok(wrapper)
    expect(api.update).not.toHaveBeenCalled()
    expect(showError).toHaveBeenLastCalledWith('system.data_policies.tag_key_required')

    await setTagRow(wrapper, 0, '__proto__', 'x')
    await setTagRow(wrapper, 1, 'env', '')
    await ok(wrapper)
    const body = api.update.mock.calls[0]![1]
    expect(JSON.parse(JSON.stringify(body)).tag_exact).toEqual(JSON.parse('{"__proto__":"x","env":""}'))
    expect(JSON.stringify(body.tag_exact)).toBe('{"__proto__":"x","env":""}')
  })

  it('asks again before saving an edited all-accounts policy', async () => {
    const { api, wrapper } = setup(policy({ account_mode: 'all', cloud_account_id: null, account_name: '', regions: [], families: ['network'] }))
    await flushPromises()
    await ok(wrapper)
    expect(confirm).toHaveBeenCalledTimes(1)
    confirm.mock.calls[0]![0].onCancel()
    await flushPromises()
    expect(api.update).not.toHaveBeenCalled()

    await ok(wrapper)
    expect(confirm).toHaveBeenCalledTimes(2)
    confirm.mock.calls[1]![0].onOk()
    await flushPromises()
    expect(api.update.mock.calls[0]![1]).toMatchObject({ account_mode: 'all', cloud_account_id: null, confirm_all_accounts: true })
  })

  it('drops a preview response once the draft changes and marks families without a count', async () => {
    const slow = deferred<{ counts: Record<string, number> }>()
    const preview = vi.fn().mockReturnValueOnce(slow.promise).mockResolvedValueOnce({ counts: { instance: 3 } })
    const { wrapper } = setup(null, { preview })
    await flushPromises()
    await choose(wrapper, 'families-group', ['instance', 'database'])
    await choose(wrapper, 'account-select', 1)
    await wrapper.get('.preview-btn').trigger('click')
    await choose(wrapper, 'families-group', ['instance'])
    slow.resolve({ counts: { instance: 99, database: 99 } })
    await flushPromises()
    expect(wrapper.find('.preview-count').exists()).toBe(false)

    await choose(wrapper, 'families-group', ['instance', 'database'])
    await wrapper.get('.preview-btn').trigger('click')
    await flushPromises()
    const counts = wrapper.findAll('.preview-count').map(c => c.get('.preview-count-value').text())
    expect(counts).toEqual(['3', '—'])
  })

  it('labels subjects with their ID', async () => {
    const { wrapper } = setup(policy())
    await flushPromises()
    const p = picker(wrapper, 'subject-select')
    expect(p.props('options')).toEqual([{ value: 9, label: 'ops (#9)' }])
  })

  it('requires an account and families through the real antd form rules', async () => {
    vi.stubGlobal('matchMedia', vi.fn((media: string) => ({
      matches: false, media, addListener: vi.fn(), removeListener: vi.fn(),
      addEventListener: vi.fn(), removeEventListener: vi.fn(),
    })))
    const { api, wrapper } = setup(null, {}, true)
    await flushPromises()
    await fillBasics(wrapper)
    await ok(wrapper)
    expect(api.create).not.toHaveBeenCalled()
    await choose(wrapper, 'account-select', 1)
    await ok(wrapper)
    expect(api.create).not.toHaveBeenCalled()
    await choose(wrapper, 'families-group', ['instance'])
    await ok(wrapper)
    expect(api.create).toHaveBeenCalledTimes(1)
    vi.unstubAllGlobals()
  })
})

describe('PolicyForm subject directory permissions', () => {
  beforeEach(() => { setActivePinia(createPinia()); showError.mockReset() })
  afterEach(() => { while (wrappers.length) wrappers.pop()?.unmount() })

  it('offers user and role subjects only with their read permissions', async () => {
    useAuthStore().setPermissions(['system:data_policy:read', 'system:data_policy:write'])
    const { wrapper } = setup()
    await flushPromises()
    expect(options(wrapper, 'subject-type-select')).toEqual(['group'])
    useAuthStore().setPermissions(['system:data_policy:write', 'system:user:read', 'system:role:read'])
    await flushPromises()
    expect(options(wrapper, 'subject-type-select')).toEqual(['user', 'group', 'role'])
  })

  it('keeps an existing user subject without searching the directory', async () => {
    useAuthStore().setPermissions(['system:data_policy:read', 'system:data_policy:write'])
    const { api, wrapper } = setup(policy({ subject_type: 'user', subject_id: 5, subject_name: 'alice' }))
    await flushPromises()
    expect(api.subjectOptions).not.toHaveBeenCalled()
    expect(picker(wrapper, 'subject-select').props('options')).toEqual([{ value: 5, label: 'alice (#5)' }])
    expect(picker(wrapper, 'subject-select').props('disabled')).toBe(true)
    expect(picker(wrapper, 'subject-type-select').props('options')).toEqual([
      { value: 'user', label: 'system.data_policies.subject_user', disabled: true },
      { value: 'group', label: 'system.data_policies.subject_group', disabled: false },
    ])
    expect(showError).not.toHaveBeenCalled()
  })
})
