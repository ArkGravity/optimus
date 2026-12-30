import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useScrollClaim } from '@/hooks/usePageState'
import { useWorkspaceStore } from '@/stores/workspace'
import PageSession from './PageSession.vue'

it('restores scroll per page without retaining component content', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const mountPage = (pageKey: string) => mount(PageSession, {
    props: { pageKey }, global: { plugins: [pinia] }, slots: { default: '<div>Fresh data</div>' },
  })
  const first = mountPage('/a')
  await first.trigger('wheel')
  first.element.scrollTop = 240
  first.element.scrollLeft = 30
  await first.trigger('scroll')
  first.unmount()
  const second = mountPage('/b')
  expect(second.element.scrollTop).toBe(0)
  second.unmount()
  const restored = mountPage('/a')
  expect(restored.element.scrollTop).toBe(240)
  expect(restored.element.scrollLeft).toBe(30)
  expect(useWorkspaceStore().states['/a']?.values).toEqual({})
  restored.unmount()
})

describe('explicit scroll precedence', () => {
  // jsdom has no ResizeObserver: capture the restore callback and fire it as
  // a late content resize would.
  let resize: Array<() => void> = []
  beforeEach(() => {
    resize = []
    vi.stubGlobal('ResizeObserver', class { constructor(callback: () => void) { resize.push(callback) } observe() {} disconnect() {} })
  })
  afterEach(() => { vi.unstubAllGlobals() })

  // A page that scrolls to a target by itself, as Sync Runs does for a run
  // focus: it claims the scroll right before moving it.
  const Focusing = defineComponent({
    setup() {
      const claim = useScrollClaim()
      return () => h('button', { 'data-testid': 'focus', onClick: (event: Event) => {
        claim()
        const container = (event.target as HTMLElement).closest('.page-session') as HTMLElement
        container.scrollTop = 600
      } }, 'focus')
    },
  })

  function mountWithSaved(pinia: ReturnType<typeof createPinia>, slot: unknown) {
    const store = useWorkspaceStore()
    store.state('/runs').scrollTop = 240
    return mount(PageSession, { attachTo: document.body, props: { pageKey: '/runs' }, global: { plugins: [pinia] }, slots: { default: slot as never } })
  }

  it('lets a focus scroll win over a pending restore', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mountWithSaved(pinia, () => h('div', [h(Focusing)]))
    expect(wrapper.element.scrollTop).toBe(240)
    await wrapper.get('[data-testid="focus"]').trigger('click')
    expect(wrapper.element.scrollTop).toBe(600)
    // The list grows afterwards: the restore must not undo the focus.
    resize.forEach(callback => callback())
    expect(wrapper.element.scrollTop).toBe(600)
    await wrapper.trigger('scroll')
    expect(useWorkspaceStore().states['/runs']?.scrollTop).toBe(600)
    wrapper.unmount()
  })

  it('still restores the saved offset while content grows without a claim', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mountWithSaved(pinia, () => h('div', 'rows'))
    expect(resize).toHaveLength(1)
    wrapper.element.scrollTop = 0
    resize.forEach(callback => callback())
    expect(wrapper.element.scrollTop).toBe(240)
    wrapper.unmount()
  })
})
