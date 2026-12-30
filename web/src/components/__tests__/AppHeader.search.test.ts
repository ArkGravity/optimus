import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { useAuthStore } from '@/stores/auth'
import { resetAppVersion } from '@/hooks/useAppVersion'
import AppHeader from '../AppHeader.vue'

// The locale is a real ref, as from vue-i18n, so components can watch it.
vi.mock('@/hooks/useI18n', async () => {
  const { ref } = await import('vue')
  const locale = ref('en-US')
  return { useI18n: () => ({ t: (key: string) => key, locale }) }
})

const initialWidth = window.innerWidth

afterEach(() => {
  resetAppVersion()
  vi.unstubAllGlobals()
  window.innerWidth = initialWidth
  document.body.innerHTML = ''
})

async function mountHeader(permissions: string[], width = 1280, resizeObserver?: unknown) {
  window.innerWidth = width
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
  if (resizeObserver) vi.stubGlobal('ResizeObserver', resizeObserver)
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(permissions)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/dashboard')
  const wrapper = mount(AppHeader, {
    attachTo: document.body,
    global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('header asset search', () => {
  it('is hidden without assets:resource:read', async () => {
    const { wrapper } = await mountHeader(['assets:account:read'])
    expect(wrapper.find('[data-testid="header-search"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('pushes the trimmed query to the search section on Enter', async () => {
    const { wrapper, router } = await mountHeader(['assets:resource:read'])
    const input = wrapper.get<HTMLInputElement>('[data-testid="header-search-input"]')
    await input.setValue('  10.0.0.1  ')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/assets/inventory/search')
    expect(router.currentRoute.value.query).toEqual({ q: '10.0.0.1' })
    wrapper.unmount()
  })

  it('ignores Enter while an IME composition is active', async () => {
    const { wrapper, router } = await mountHeader(['assets:resource:read'])
    const push = vi.spyOn(router, 'push')
    const input = wrapper.get<HTMLInputElement>('[data-testid="header-search-input"]')
    await input.setValue('ceshi')
    await input.trigger('keydown', { key: 'Enter', isComposing: true })
    await input.trigger('keydown', { key: 'Enter', keyCode: 229 })
    await flushPromises()
    expect(push).not.toHaveBeenCalled()
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'ceshi' })
    wrapper.unmount()
  })

  it('does nothing for an empty or blank query', async () => {
    const { wrapper, router } = await mountHeader(['assets:resource:read'])
    const push = vi.spyOn(router, 'push')
    const input = wrapper.get<HTMLInputElement>('[data-testid="header-search-input"]')
    await input.trigger('keydown', { key: 'Enter' })
    await input.setValue('   ')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(push).not.toHaveBeenCalled()
    expect(router.currentRoute.value.path).toBe('/dashboard')
    wrapper.unmount()
  })

  it('collapses to an icon below 768 px that expands the input', async () => {
    const { wrapper, router } = await mountHeader(['assets:resource:read'], 600)
    expect(wrapper.find('[data-testid="header-search-input"]').exists()).toBe(false)
    await wrapper.get('[data-testid="header-search-toggle"]').trigger('click')
    await flushPromises()
    const input = wrapper.get<HTMLInputElement>('[data-testid="header-search-input"]')
    expect(document.activeElement).toBe(input.element)
    await input.setValue('web')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/search?q=web')
    wrapper.unmount()
  })

  it('follows the viewport width on resize', async () => {
    const { wrapper } = await mountHeader(['assets:resource:read'])
    expect(wrapper.find('[data-testid="header-search-input"]').exists()).toBe(true)
    window.innerWidth = 500
    window.dispatchEvent(new Event('resize'))
    await flushPromises()
    expect(wrapper.find('[data-testid="header-search-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-search-toggle"]').exists()).toBe(true)
    wrapper.unmount()
  })
})

describe('header compaction by available width', () => {
  // jsdom has no layout: capture the header's ResizeObserver and report the
  // width the browser measured (800 px viewport, English sidebar expanded).
  it('collapses the search and the tool labels so the section tabs keep room', async () => {
    const observers: Array<(entries: Array<{ contentRect: { width: number } }>) => void> = []
    const stub = class { constructor(callback: (entries: Array<{ contentRect: { width: number } }>) => void) { observers.push(callback) } observe() {} disconnect() {} }
    const { wrapper } = await mountHeader(['assets:resource:read'], 1280, stub)
    expect(wrapper.find('[data-testid="header-search-input"]').exists()).toBe(true)
    expect(wrapper.classes()).not.toContain('is-compact')
    observers.forEach(callback => callback([{ contentRect: { width: 496 } }]))
    await flushPromises()
    expect(wrapper.find('[data-testid="header-search-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-search-toggle"]').exists()).toBe(true)
    expect(wrapper.classes()).toContain('is-compact')
    // Wider again (sidebar collapsed): labels stay hidden, search returns.
    observers.forEach(callback => callback([{ contentRect: { width: 690 } }]))
    await flushPromises()
    expect(wrapper.find('[data-testid="header-search-input"]').exists()).toBe(true)
    expect(wrapper.classes()).toContain('is-compact')
    observers.forEach(callback => callback([{ contentRect: { width: 1150 } }]))
    await flushPromises()
    expect(wrapper.classes()).not.toContain('is-compact')
    wrapper.unmount()
  })
})
