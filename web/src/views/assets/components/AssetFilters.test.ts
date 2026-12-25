/* eslint-disable vue/one-component-per-file */
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { Input, Select, InputNumber, Checkbox } from 'ant-design-vue'
import AssetFilters from './AssetFilters.vue'
import { useAssetFilters, type AssetFiltersController } from '@/hooks/use-asset-filters'
import type { AssetFamily, LocationType } from '@/types/assets'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const control = defineComponent({
  props: { value: { type: [String, Number], default: undefined }, options: { type: Array, default: () => [] } },
  emits: ['change'],
  setup(props, { attrs, emit }) { return () => h('input', { ...attrs, value: props.value, onChange: (event: Event) => emit('change', (event.target as HTMLInputElement).value) }) },
})
const textControl = defineComponent({
  props: { value: { type: String, default: undefined } }, emits: ['change'],
  setup(props, { attrs, emit }) { return () => h('input', { ...attrs, value: props.value, onChange: (event: Event) => emit('change', event) }) },
})
function setup(family: AssetFamily = 'instance', allowed = ref(false), locationType?: LocationType) {
  const list = vi.fn().mockResolvedValue({ items: [], total: 0 })
  const change = vi.fn()
  let controller!: AssetFiltersController
  const wrapper = mount(defineComponent({ setup() {
    controller = useAssetFilters({ family, canReadAccounts: allowed, accountApi: { list } })
    return () => h(AssetFilters, { controller, locationType, onChange: change })
  } }), { global: { stubs: { 'a-input': textControl, 'a-select': control, 'a-input-number': control, 'a-checkbox': control } } })
  return { wrapper, controller, list, change }
}
describe('AssetFilters', () => {
  it('offers provider, scope and instance filters and uses numeric account input without permission', async () => {
    const { wrapper, controller, list, change } = setup()
    expect(wrapper.find('[data-testid="account-id"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="account"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="more-filters"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="more-filter-fields"]').attributes('style')).toContain('display: none')
    for (const field of ['provider', 'q', 'project_id', 'region', 'zone', 'state', 'vpc_id', 'ip', 'tag_key', 'tag_value']) expect(wrapper.find(`[data-testid="${field}"]`).exists()).toBe(true)
    expect(wrapper.get('[data-testid="more-filters"]').classes()).not.toContain('more-filters--open')
    await wrapper.get('[data-testid="more-filters"]').trigger('click')
    expect(wrapper.get('[data-testid="more-filters"]').classes()).toContain('more-filters--open')
    expect(wrapper.get('[data-testid="more-filters"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="more-filter-fields"]').attributes('style') ?? '').not.toContain('display: none')
    await wrapper.find('[data-testid="provider"]').setValue('gcp')
    await wrapper.find('[data-testid="region"]').setValue('future-region')
    expect(controller.filters.value).toMatchObject({ provider: 'gcp', region: 'future-region' })
    expect(change).toHaveBeenCalledTimes(2)
    expect(list).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('uses read-authorized account choices and clears scope on account changes', async () => {
    const { wrapper, controller, list } = setup('database', ref(true))
    await flushPromises()
    expect(list).toHaveBeenCalledOnce()
    expect(wrapper.find('[data-testid="account"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="engine"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="status"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="state"]').exists()).toBe(false)
    controller.setFilters({ account_id: 7, region: 'region-a', zone: 'zone-a' })
    await nextTick()
    await wrapper.find('[data-testid="account"]').setValue('8')
    expect(controller.filters.value.region).toBeUndefined()
    wrapper.unmount()
  })
  it('resets every selected filter and emits change', async () => {
    const { wrapper, controller, change } = setup()
    controller.setFilters({ provider: 'gcp', region: 'europe-west4', q: 'web', include_deleted: true })
    await nextTick()
    change.mockClear()
    await wrapper.get('[data-testid="reset-filters"]').trigger('click')
    expect(controller.filters.value).toEqual({})
    expect(change).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('shows global context distinctly without sending a fabricated location filter', async () => {
    const { wrapper, controller } = setup('firewall', ref(false), 'global')
    expect(wrapper.find('[data-testid="location-context"]').text()).toContain('assets.filters.location.global')
    expect(wrapper.find('[data-testid="network_ref"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="vpc_id"]').exists()).toBe(false)
    expect(controller.filters.value).toEqual({})
    wrapper.unmount()
    for (const type of ['region', 'zone'] as const) {
      const next = setup('vpc', ref(false), type)
      expect(next.wrapper.find('[data-testid="location-context"]').text()).toContain(`assets.filters.location.${type}`)
      next.wrapper.unmount()
    }
  })
})


describe('AssetFilters actual Ant Design controls', () => {
  it('preserves intermediate spaces when typing a multi-word query character by character', async () => {
    let controller!: AssetFiltersController
    const wrapper = mount(defineComponent({ setup() {
      controller = useAssetFilters({ family: 'instance', canReadAccounts: false })
      return () => h(AssetFilters, { controller })
    } }), { global: { components: { AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox } } })
    const input = wrapper.get<HTMLInputElement>('[data-testid="q"] input, input[data-testid="q"]')
    for (const character of 'web server') {
      await input.setValue(input.element.value + character)
      await nextTick()
    }
    expect(input.element.value).toBe('web server')
    expect(controller.filters.value.q).toBe('web server')
    wrapper.unmount()
  })
  it('keeps saved advanced filters visible and counts them while the extra row is closed', async () => {
    const list = vi.fn().mockResolvedValue({ items: [], total: 0 })
    let controller!: AssetFiltersController
    const open = mount(defineComponent({ setup() {
      controller = useAssetFilters({ family: 'instance', canReadAccounts: false, accountApi: { list }, defaultFilters: { region: 'saved-region', zone: 'saved-zone' } })
      return () => h(AssetFilters, { controller })
    } }), { global: { stubs: { 'a-input': textControl, 'a-select': control, 'a-input-number': control, 'a-checkbox': control } } })
    expect(open.get('[data-testid="more-filters"]').attributes('aria-expanded')).toBe('true')
    open.unmount()
    const closed = setup()
    closed.controller.setFilters({ region: 'future-region', tag_key: 'env' })
    await nextTick()
    expect(closed.wrapper.get('[data-testid="more-filters"]').attributes('aria-expanded')).toBe('false')
    expect(closed.wrapper.get('[data-testid="more-filters-count"], .more-filters-count').text()).toBe('2')
    closed.wrapper.unmount()
  })
})

describe('AssetFilters tag operators', () => {
  it('offers the tag key, operator and value on the four family lists with operator help', () => {
    for (const family of ['instance', 'vpc', 'database', 'firewall'] as const) {
      const { wrapper } = setup(family)
      for (const field of ['tag_key', 'tag_op', 'tag_value']) expect(wrapper.find(`[data-testid="${field}"]`).exists(), `${family} ${field}`).toBe(true)
      const select = wrapper.getComponent<typeof control>('[data-testid="tag_op"]')
      expect((select.props('options') as Array<{ value: string }>).map(option => option.value)).toEqual(['exists', 'equals', 'empty', 'missing'])
      expect(wrapper.get('[data-testid="tag-op-help"]').text()).toBe('assets.tags.op.help')
      wrapper.unmount()
    }
  })
  it('explains that unknown and not-applicable rows never match empty or missing', async () => {
    const [en, zh] = await Promise.all([import('@/locales/en-US.json'), import('@/locales/zh-CN.json')])
    expect(en.default.assets.tags.op.help).toMatch(/never match/i)
    expect(en.default.assets.tags.op.help).toMatch(/Empty/)
    expect(en.default.assets.tags.op.help).toMatch(/Missing/)
    expect(en.default.assets.tags.status.unknown).toBe('Tags not yet observed')
    expect(zh.default.assets.tags.op.help).toBeTruthy()
  })
  it('clears the value for value-free operators and the operator when the key is removed', async () => {
    const { wrapper, controller } = setup('vpc')
    controller.setFilters({ tag_key: 'env', tag_value: 'prod' })
    await nextTick()
    await wrapper.find('[data-testid="tag_op"]').setValue('missing')
    expect(controller.filters.value).toEqual({ tag_key: 'env', tag_op: 'missing' })
    expect(wrapper.get('[data-testid="tag_value"]').attributes('disabled')).toBeDefined()
    controller.setFilters({ tag_key: undefined })
    expect(controller.filters.value).toEqual({})
    wrapper.unmount()
  })
})
