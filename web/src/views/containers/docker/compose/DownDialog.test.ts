import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import DownDialog from './DownDialog.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const stubs = {
  'a-modal': {
    props: ['open', 'okButtonProps'],
    emits: ['ok', 'cancel'],
    template: '<div v-if="open"><slot/><button class="ok" :disabled="okButtonProps?.disabled" @click="$emit(\'ok\')">ok</button></div>',
  },
  'a-checkbox': {
    props: ['checked'],
    emits: ['update:checked'],
    template: '<input type="checkbox" :checked="checked" @change="$emit(\'update:checked\', $event.target.checked)" />',
  },
  'a-input': {
    props: ['value'],
    emits: ['update:value'],
    template: '<input type="text" :value="value" @input="$emit(\'update:value\', $event.target.value)" />',
  },
  'a-radio-group': {
    props: ['value', 'options'],
    emits: ['update:value'],
    template: '<div><button v-for="o in options" :key="o.value" class="opt" :data-v="o.value" @click="$emit(\'update:value\', o.value)">{{ o.label }}</button></div>',
  },
  'a-alert': { template: '<div class="alert"><slot/></div>' },
}

function mountDialog(props: Record<string, unknown> = {}) {
  return mount(DownDialog, {
    props: { open: true, projectName: 'shop', volumes: ['shop_db', 'shop_cache'], mode: 'down', ...props },
    global: { stubs, mocks: { $t: (key: string) => key } },
  })
}

describe('DownDialog', () => {
  it('keeps volumes by default and confirms without remove_volumes', async () => {
    const wrapper = mountDialog()
    expect((wrapper.get('input[type=checkbox]').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.find('.volume-list').exists()).toBe(false)
    expect(wrapper.find('.confirm-input').exists()).toBe(false)
    await wrapper.get('.ok').trigger('click')
    expect(wrapper.emitted('confirm')![0]).toEqual([{ remove_volumes: false }])
  })

  it('lists named volumes, notes kept volumes and gates OK on the typed project name', async () => {
    const wrapper = mountDialog()
    await wrapper.get('input[type=checkbox]').setValue(true)
    expect(wrapper.findAll('.volume-list li').map(li => li.text())).toEqual(['shop_db', 'shop_cache'])
    expect(wrapper.get('.kept-note').text()).toBe('docker.compose.down_kept_note')
    expect(wrapper.get('.ok').attributes('disabled')).toBeDefined()
    await wrapper.get('.confirm-input').setValue('shop-x')
    expect(wrapper.get('.ok').attributes('disabled')).toBeDefined()
    await wrapper.get('.confirm-input').setValue('shop')
    expect(wrapper.get('.ok').attributes('disabled')).toBeUndefined()
    await wrapper.get('.ok').trigger('click')
    expect(wrapper.emitted('confirm')![0]).toEqual([{ remove_volumes: true, confirm_project: 'shop' }])
  })

  it('offers remove-from-Optimus-only in delete mode and sends mode with the volume options', async () => {
    const wrapper = mountDialog({ mode: 'delete' })
    await wrapper.get('input[type=checkbox]').setValue(true)
    await wrapper.get('.confirm-input').setValue('shop')
    await wrapper.get('.ok').trigger('click')
    expect(wrapper.emitted('confirm')![0]).toEqual([{ mode: 'teardown', remove_volumes: true, confirm_project: 'shop' }])

    await wrapper.get('.opt[data-v=detach]').trigger('click')
    expect(wrapper.find('input[type=checkbox]').exists()).toBe(false)
    await wrapper.get('.ok').trigger('click')
    expect(wrapper.emitted('confirm')![1]).toEqual([{ mode: 'detach', remove_volumes: false }])
  })

  it('warns visibly when the volume list could not be loaded', () => {
    expect(mountDialog().find('.volume-load-error').exists()).toBe(false)
    expect(mountDialog({ loadError: true }).find('.volume-load-error').exists()).toBe(true)
  })
})
