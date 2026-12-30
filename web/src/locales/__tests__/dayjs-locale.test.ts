import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import dayjs from 'dayjs'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { i18n } from '@/locales'
import { useAppStore } from '@/stores/app'
import App from '@/App.vue'

// Ant Design's pickers take month and weekday names from Day.js, so the
// Day.js locale must follow the app locale with the Ant locale provider.
describe('Day.js locale follows the app locale', () => {
  afterEach(() => { dayjs.locale('en'); vi.unstubAllGlobals() })

  it('switches to zh-cn with zh-CN and back to en', async () => {
    vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn() })))
    const pinia = createPinia()
    setActivePinia(pinia)
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { template: '<div />' } }] })
    await router.push('/')
    const app = useAppStore()
    app.setLocale('en-US')
    const wrapper = mount(App, { global: { plugins: [pinia, router, i18n], stubs: { 'a-config-provider': { template: '<div><slot /></div>' }, DefaultLayout: true, BlankLayout: true, AppTheme: true, 'router-view': true } } })
    expect(dayjs.locale()).toBe('en')
    app.setLocale('zh-CN')
    await wrapper.vm.$nextTick()
    expect(dayjs.locale()).toBe('zh-cn')
    expect(dayjs('2026-12-01').format('MMMM dd')).toBe('十二月 二')
    // The Chinese calendar starts its week on Monday.
    expect(dayjs('2026-12-03').startOf('week').day()).toBe(1)
    app.setLocale('en-US')
    await wrapper.vm.$nextTick()
    expect(dayjs.locale()).toBe('en')
    expect(dayjs('2026-12-01').format('MMMM dd')).toBe('December Tu')
    expect(dayjs('2026-12-03').startOf('week').day()).toBe(0)
    wrapper.unmount()
  })
})
