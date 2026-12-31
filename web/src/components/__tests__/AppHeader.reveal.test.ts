import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { permissionDirective } from '@/directives/permission'
import { resetAppVersion } from '@/hooks/useAppVersion'
import { useAuthStore } from '@/stores/auth'
import { useMenuStore } from '@/stores/menu'
import AppHeader from '../AppHeader.vue'

// A reactive locale, so a language switch can be simulated.
const i18n = vi.hoisted(() => ({ locale: undefined as undefined | { value: string } }))
vi.mock('@/hooks/useI18n', async () => {
  const { ref } = await import('vue')
  i18n.locale = ref('en-US')
  return { useI18n: () => ({ t: (key: string) => key, locale: i18n.locale }) }
})

// jsdom has no layout: the strip is `strip` px wide from x=0 and the active
// (last) link spans [407, 494) of the strip's content.
const LINK = { left: 407, right: 494 }
let strip = 494
type Observer = { callback: () => void; targets: Element[] }
let observers: Observer[] = []
let frames: Array<() => void> = []
const flushFrames = () => { const queued = frames.splice(0); queued.forEach(frame => frame()) }

beforeEach(() => {
  strip = 494
  observers = []
  frames = []
  vi.stubGlobal('ResizeObserver', class {
    entry: Observer
    constructor(callback: () => void) { this.entry = { callback, targets: [] }; observers.push(this.entry) }
    observe(target: Element) { this.entry.targets.push(target) }
    disconnect() { this.entry.targets = [] }
  })
  vi.stubGlobal('requestAnimationFrame', (frame: () => void) => { frames.push(frame); return frames.length })
  vi.stubGlobal('cancelAnimationFrame', () => {})
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
})
afterEach(() => {
  resetAppVersion()
  vi.unstubAllGlobals()
  i18n.locale!.value = 'en-US'
  document.body.innerHTML = ''
})

async function mountChanges(width = 1280) {
  window.innerWidth = width
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(['assets:account:read', 'assets:resource:read', 'assets:sync:read'])
  useMenuStore().setTree([{
    id: 1, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: '', sort_order: 0, hidden: false,
    children: [{ id: 2, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', icon: '', sort_order: 0, hidden: false }],
  }])
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/assets/inventory/:section', component: { template: '<div />' }, meta: {} },
    { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
  ] })
  router.beforeEach(to => { to.meta.assetsSection = to.params.section })
  await router.push('/assets/inventory/changes')
  const wrapper = mount(AppHeader, { attachTo: document.body, global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } } })
  await flushPromises()
  const nav = wrapper.get('.section-tabs').element as HTMLElement
  nav.getBoundingClientRect = () => ({ left: 0, right: strip, width: strip }) as DOMRect
  const active = wrapper.get('.section-tab.is-active').element as HTMLElement
  active.getBoundingClientRect = () => ({ left: LINK.left - nav.scrollLeft, right: LINK.right - nav.scrollLeft, width: LINK.right - LINK.left }) as DOMRect
  flushFrames()
  return { wrapper, nav }
}
const resizeStrip = (nav: Element, width: number) => {
  strip = width
  observers.filter(observer => observer.targets.includes(nav)).forEach(observer => observer.callback())
}

describe('header section strip keeps the active tab in view', () => {
  it('observes the strip and reveals the active link by the minimum after it shrinks', async () => {
    const { wrapper, nav } = await mountChanges()
    expect(observers.some(observer => observer.targets.includes(nav))).toBe(true)
    expect(nav.scrollLeft).toBe(0)
    // The sidebar expands: the strip shrinks from 494 to 380 px.
    resizeStrip(nav, 380)
    // Coalesced: nothing moves until layout has settled.
    expect(nav.scrollLeft).toBe(0)
    flushFrames()
    expect(nav.scrollLeft).toBe(114)
    wrapper.unmount()
  })

  it('leaves a manual horizontal scroll alone until the layout changes', async () => {
    const { wrapper, nav } = await mountChanges()
    resizeStrip(nav, 380); flushFrames()
    nav.scrollLeft = 0
    nav.dispatchEvent(new Event('scroll'))
    await nextTick(); flushFrames()
    expect(nav.scrollLeft).toBe(0)
    resizeStrip(nav, 370); flushFrames()
    expect(nav.scrollLeft).toBe(124)
    wrapper.unmount()
  })

  it('re-checks after a language switch changes the labels', async () => {
    const { wrapper, nav } = await mountChanges()
    strip = 380
    nav.scrollLeft = 0
    i18n.locale!.value = 'zh-CN'
    await nextTick(); await nextTick(); flushFrames()
    expect(nav.scrollLeft).toBe(114)
    wrapper.unmount()
  })

  it('re-checks when the search icon expands into the box', async () => {
    const { wrapper, nav } = await mountChanges(500)
    strip = 300
    await wrapper.get('[data-testid="header-search-toggle"]').trigger('click')
    await flushPromises(); flushFrames()
    expect(nav.scrollLeft).toBe(194)
    wrapper.unmount()
  })
})

// A synthetic layout of the five Inventory tabs: per-locale label widths,
// the tools' width from the header's compaction state, and a strip that
// takes the rest of the measured header content width.
const TAB_WIDTHS: Record<string, Record<string, number>> = {
  'en-US': { search: 72, compute: 84, network: 82, databases: 96, changes: 86 },
  'zh-CN': { search: 52, compute: 52, network: 52, databases: 64, changes: 52 },
}
const GAP = 16

describe('header section strip across header widths', () => {
  async function mountLayout(width: number, locale: string) {
    window.innerWidth = 1280
    i18n.locale!.value = locale
    const pinia = createPinia()
    setActivePinia(pinia)
    useAuthStore().setPermissions(['assets:resource:read'])
    useMenuStore().setTree([{
      id: 1, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: '', sort_order: 0, hidden: false,
      children: [{ id: 2, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', icon: '', sort_order: 0, hidden: false }],
    }])
    const router = createRouter({ history: createMemoryHistory(), routes: [
      { path: '/assets/inventory/:section', component: { template: '<div />' }, meta: {} },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ] })
    router.beforeEach(to => { to.meta.assetsSection = to.params.section })
    await router.push('/assets/inventory/changes')
    const wrapper = mount(AppHeader, { attachTo: document.body, global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } } })
    await flushPromises()
    const root = wrapper.element as HTMLElement
    const nav = wrapper.get('.section-tabs').element as HTMLElement
    let header = width
    const tools = () => wrapper.find('[data-testid="header-search-toggle"]').exists() ? 110 : root.classList.contains('is-compact') ? 300 : 480
    const stripWidth = () => header - tools() - GAP
    nav.getBoundingClientRect = () => ({ left: 0, right: stripWidth(), width: stripWidth() }) as DOMRect
    const links = () => [...nav.querySelectorAll<HTMLAnchorElement>('.section-tab')]
    const keyOf = (link: HTMLAnchorElement) => link.getAttribute('href')!.split('/').pop()!
    for (const link of links()) {
      link.getBoundingClientRect = () => {
        let left = 0
        for (const other of links()) {
          if (other === link) break
          left += TAB_WIDTHS[i18n.locale!.value]![keyOf(other)]!
        }
        const span = TAB_WIDTHS[i18n.locale!.value]![keyOf(link)]!
        return { left: left - nav.scrollLeft, right: left + span - nav.scrollLeft, width: span } as DOMRect
      }
    }
    // The header's own observer reports its content width; the strip's
    // observer fires when its width follows.
    async function relayout(next = header) {
      header = next
      observers.filter(observer => observer.targets.includes(root)).forEach(observer => (observer.callback as (entries: unknown[]) => void)([{ contentRect: { width: header } }]))
      await nextTick(); await nextTick()
      observers.filter(observer => observer.targets.includes(nav)).forEach(observer => observer.callback())
      flushFrames()
    }
    await relayout()
    return { wrapper, router, nav, links, relayout, stripWidth }
  }

  async function expectActiveUsable(ctx: Awaited<ReturnType<typeof mountLayout>>) {
    const active = ctx.wrapper.get('.section-tab.is-active').element as HTMLAnchorElement
    const bounds = active.getBoundingClientRect()
    expect(bounds.left).toBeGreaterThanOrEqual(0)
    expect(bounds.right).toBeLessThanOrEqual(ctx.stripWidth())
    // A click at the centre of the visible tab lands on the active link.
    const centre = (bounds.left + bounds.right) / 2
    const hit = ctx.links().find(link => { const rect = link.getBoundingClientRect(); return rect.left <= centre && centre < rect.right })
    expect(hit).toBe(active)
    hit!.click()
    await flushPromises()
    expect(ctx.router.currentRoute.value.path).toBe('/assets/inventory/changes')
  }

  for (const locale of ['en-US', 'zh-CN']) {
    for (const width of [600, 800, 1000, 1440]) {
      it(`keeps Changes usable at a ${width} px header in ${locale} through a sidebar toggle, search expansion and a manual scroll`, async () => {
        const ctx = await mountLayout(width, locale)
        expect(ctx.links().map(link => link.getAttribute('href'))).toEqual(['search', 'compute', 'network', 'databases', 'changes'].map(key => `/assets/inventory/${key}`))
        expect(ctx.wrapper.find('[data-testid="header-search-toggle"]').exists()).toBe(width < 640)
        await expectActiveUsable(ctx)
        // The sidebar expands and collapses again.
        await ctx.relayout(width - 160)
        await expectActiveUsable(ctx)
        await ctx.relayout(width)
        await expectActiveUsable(ctx)
        // The collapsed search expands into the box and takes room.
        const toggle = ctx.wrapper.find('[data-testid="header-search-toggle"]')
        if (toggle.exists()) {
          await toggle.trigger('click')
          await flushPromises()
          await ctx.relayout()
          expect(ctx.wrapper.find('[data-testid="header-search-input"]').exists()).toBe(true)
          await expectActiveUsable(ctx)
        }
        // A manual scroll is left alone until the layout changes again.
        const before = ctx.nav.scrollLeft
        ctx.nav.scrollLeft = 0
        ctx.nav.dispatchEvent(new Event('scroll'))
        await nextTick(); flushFrames()
        expect(ctx.nav.scrollLeft).toBe(0)
        await ctx.relayout(width - 160)
        await expectActiveUsable(ctx)
        if (before > 0) expect(ctx.nav.scrollLeft).toBeGreaterThan(0)
        ctx.wrapper.unmount()
      })
    }
  }
})
