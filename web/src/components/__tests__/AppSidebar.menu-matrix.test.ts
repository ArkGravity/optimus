// Rendered gating of the Assets menus for every relevant permission mix:
// sidebar entries, the section each workspace opens, the selected menu, the
// header section switcher (hidden with a single section) and the requests
// the opened pages send.
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { Menu } from 'ant-design-vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AxiosInstance } from 'axios'
import type { MeApi } from '@/api/me'
import type { MeMenuNode } from '@/types/api'
import { makeAssetsAccountApi } from '@/api/assets/account'
import { makeAssetsHistoryApi } from '@/api/assets/history'
import { makeAssetsResourceApi } from '@/api/assets/resource'
import { makeAssetsScopeApi } from '@/api/assets/scope'
import { makeAssetsSearchApi } from '@/api/assets/search'
import { makeAssetsSyncApi } from '@/api/assets/sync'
import { makeCloudKeyApi } from '@/api/credentials/cloud-key'
import { permissionDirective } from '@/directives/permission'
import { installGuards } from '@/router/guards'
import { staticRoutes } from '@/router/static-routes'
import { useAuthStore } from '@/stores/auth'
import { canOpenSection, type SectionAccess } from '@/utils/section-access'
import { inventorySections, syncSections } from '@/views/assets/sections'
import AppHeader from '../AppHeader.vue'
import AppSidebar from '../AppSidebar.vue'

// The locale is a real ref, as from vue-i18n, so components can watch it.
vi.mock('@/hooks/useI18n', async () => {
  const { ref } = await import('vue')
  const locale = ref('en-US')
  return { useI18n: () => ({ t: (key: string) => key, te: () => false, locale }) }
})

const ACCOUNT = 'assets:account:read'
const RESOURCE = 'assets:resource:read'
const SYNC = 'assets:sync:read'

// The raw tree /me/menus returns: Inventory needs resource read, the parent
// and Sync Center carry no code.
function menus(codes: string[]): MeMenuNode[] {
  const children: MeMenuNode[] = []
  if (codes.includes(RESOURCE)) children.push({ id: 21, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', permission_code: RESOURCE, icon: '', sort_order: 1, hidden: false })
  children.push({ id: 22, code: 'assets.sync', name: 'menu.assets.sync_center', path: '/assets/sync', component: 'assets/SyncCenter', icon: '', sort_order: 2, hidden: false })
  return [
    { id: 1, code: 'dashboard', name: 'menu.dashboard', path: '/dashboard', component: 'dashboard/Index', icon: 'dashboard', sort_order: 0, hidden: false },
    { id: 20, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: 'cloud-server', sort_order: 1, hidden: false, children },
  ]
}

// Every API request the pages send, by path.
function fakeClient(requests: string[]) {
  const reply = (url: string) => {
    requests.push(url)
    if (url === '/assets/scope') return { data: { code: 0, data: { has_read_grant: true, families: ['database', 'firewall', 'instance', 'network'], can_create_account: false } } }
    if (url === '/assets/changes') {
      const window = { since: '2026-12-23T10:00:00.000000Z', until: '2026-12-30T10:00:00.000000Z' }
      const history = { schema_installed_on: null, recording_enabled: true, retention_days: 0, retention_horizon: null }
      return { data: { code: 0, data: { as_of: window.until, window, items: [], older_cursor: null, newer_cursor: null, history } } }
    }
    return { data: { code: 0, data: { items: [], total: 0 } } }
  }
  return {
    get: vi.fn(async (url: string) => reply(url)),
    post: vi.fn(async (url: string) => reply(url)),
  } as unknown as AxiosInstance
}

// The codes the server checks for each request path.
function permitted(url: string, codes: string[]): boolean {
  if (url === '/assets/scope') return true
  if (url.startsWith('/assets/cloud-accounts')) return codes.includes(ACCOUNT)
  if (url.startsWith('/assets/sync-')) return codes.includes(SYNC) && codes.includes(RESOURCE)
  if (url.startsWith('/assets/')) return codes.includes(RESOURCE)
  return false
}

const Shell = defineComponent({
  setup: () => () => h('div', [h(AppSidebar, { collapsed: false }), h(AppHeader), h(RouterView)]),
})

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
})

async function open(codes: string[], path: string) {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() })))
  const pinia = createPinia()
  setActivePinia(pinia)
  const requests: string[] = []
  const client = fakeClient(requests)
  const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
  const meApi = {
    get: vi.fn().mockResolvedValue({ id: 1, username: 'u' }),
    menus: vi.fn().mockResolvedValue(menus(codes)),
    permissions: vi.fn().mockResolvedValue(codes),
  } as unknown as MeApi
  installGuards(router, meApi)
  useAuthStore().setActiveTokens('access', 'refresh')
  await router.push(path)
  await router.isReady()
  wrapper = mount(Shell, {
    global: {
      plugins: [pinia, router],
      components: { AMenu: Menu },
      directives: { permission: permissionDirective },
      mocks: { $t: (key: string) => key },
      provide: {
        assetsAccountApi: makeAssetsAccountApi(client),
        assetsResourceApi: makeAssetsResourceApi(client),
        assetsSyncApi: makeAssetsSyncApi(client),
        assetsScopeApi: makeAssetsScopeApi(client),
        assetsSearchApi: makeAssetsSearchApi(client),
        assetsHistoryApi: makeAssetsHistoryApi(client),
        cloudKeyApi: makeCloudKeyApi(client),
      },
      // The account form drives a real a-form instance; it is not under test.
      stubs: { Form: true },
      config: { warnHandler: () => {} },
    },
  })
  // Lazy page components resolve over several ticks.
  for (let i = 0; i < 5; i++) {
    await flushPromises()
    await new Promise(resolve => setTimeout(resolve, 0))
  }
  return { router, requests, wrapper }
}

interface Case {
  name: string
  codes: string[]
  sidebar: string[]
  // Expected landing per workspace base; null means denied.
  inventory: { section: string; tabs: string[] } | null
  sync: { section: string; tabs: string[] } | null
}

const inventoryTabs = ['menu.assets.search', 'menu.assets.compute', 'menu.assets.network', 'menu.assets.databases', 'menu.assets.changes']
const cases: Case[] = [
  { name: 'none', codes: [], sidebar: [], inventory: null, sync: null },
  { name: 'account only', codes: [ACCOUNT], sidebar: ['menu.assets.sync_center'], inventory: null, sync: { section: '/assets/cloud-accounts', tabs: [] } },
  { name: 'resource only', codes: [RESOURCE], sidebar: ['menu.assets.inventory'], inventory: { section: '/assets/instances', tabs: inventoryTabs }, sync: null },
  { name: 'sync only', codes: [SYNC], sidebar: [], inventory: null, sync: null },
  { name: 'sync + resource', codes: [SYNC, RESOURCE], sidebar: ['menu.assets.inventory', 'menu.assets.sync_center'], inventory: { section: '/assets/instances', tabs: inventoryTabs }, sync: { section: '/assets/sync-rounds', tabs: ['menu.assets.sync_rounds', 'menu.assets.sync_runs'] } },
  { name: 'account + sync without resource', codes: [ACCOUNT, SYNC], sidebar: ['menu.assets.sync_center'], inventory: null, sync: { section: '/assets/cloud-accounts', tabs: [] } },
  {
    name: 'all', codes: [ACCOUNT, RESOURCE, SYNC], sidebar: ['menu.assets.inventory', 'menu.assets.sync_center'],
    inventory: { section: '/assets/instances', tabs: inventoryTabs }, sync: { section: '/assets/cloud-accounts', tabs: ['menu.assets.cloud_accounts', 'menu.assets.sync_rounds', 'menu.assets.sync_runs'] },
  },
]

describe('assets menu matrix', () => {
  for (const testCase of cases) {
    describe(testCase.name, () => {
      for (const [base, menuName, expected] of [
        ['/assets/inventory', 'menu.assets.inventory', testCase.inventory],
        ['/assets/sync', 'menu.assets.sync_center', testCase.sync],
      ] as const) {
        it(`renders the sidebar and ${base}`, async () => {
          const { router, requests, wrapper: shell } = await open(testCase.codes, base)
          const sidebar = shell.getComponent(AppSidebar)
          const assetItems = sidebar.findAll('.ant-menu-item').map(item => item.text()).filter(text => text !== 'menu.dashboard')
          // The Assets parent renders only with a visible child.
          expect(sidebar.text().includes('menu.assets_group')).toBe(testCase.sidebar.length > 0)
          if (expected === null) {
            // /me/menus leaves Inventory out without resource read (no route);
            // the Sync Center route exists for everyone and the guard denies it.
            expect(router.currentRoute.value.name).toBe(base === '/assets/inventory' && !testCase.codes.includes(RESOURCE) ? 'catchall' : 'forbidden')
            expect(assetItems).toEqual(testCase.sidebar)
            expect(requests.filter(url => url !== '/assets/scope')).toEqual([])
            return
          }
          // Inventory opens its default section, compute; the Sync Center
          // base shows its first readable section in place.
          const inventory = base === '/assets/inventory'
          expect(router.currentRoute.value.path).toBe(inventory ? '/assets/inventory/compute' : base)
          expect(assetItems).toEqual(testCase.sidebar)
          expect(shell.get('.ant-menu-item-selected').text()).toBe(menuName)
          const tabs = shell.findAll('.section-tab').map(tab => tab.text())
          expect(tabs).toEqual(expected.tabs)
          if (expected.tabs.length) expect(shell.get('.section-tab.is-active').text()).toBe(inventory ? 'menu.assets.compute' : expected.tabs[0])
          else expect(shell.get('.page-title').text()).toBe(menuName)
          // The first accessible section loaded its list, and nothing else
          // the user may not read was requested.
          expect(requests.some(url => url === expected.section)).toBe(true)
          for (const url of requests) expect(permitted(url, testCase.codes), url).toBe(true)
          if (testCase.name === 'sync + resource') expect(requests.some(url => url.startsWith('/assets/cloud-accounts'))).toBe(false)
        })
      }

      // Opening a section route directly selects the same workspace menu and
      // switcher tab as navigating to it; a denied one keeps the sidebar.
      for (const [workspace, menuName, sections, expected] of [
        ['/assets/inventory', 'menu.assets.inventory', inventorySections, testCase.inventory],
        ['/assets/sync', 'menu.assets.sync_center', syncSections, testCase.sync],
      ] as const) {
        for (const section of sections as readonly (SectionAccess & { key: string; label: string })[]) {
          const path = `${workspace}/${section.key}`
          it(`renders ${path}`, async () => {
            const { router, requests, wrapper: shell } = await open(testCase.codes, path)
            const sidebar = shell.getComponent(AppSidebar)
            const assetItems = sidebar.findAll('.ant-menu-item').map(item => item.text()).filter(text => text !== 'menu.dashboard')
            expect(assetItems).toEqual(testCase.sidebar)
            if (!canOpenSection(section, testCase.codes)) {
              expect(router.currentRoute.value.name).toBe('forbidden')
              expect(requests.filter(url => url !== '/assets/scope')).toEqual([])
              return
            }
            expect(expected).not.toBeNull()
            // The network section lands on its first type in scope.
            expect(router.currentRoute.value.path).toBe(path === '/assets/inventory/network' ? '/assets/inventory/network/vpcs' : path)
            expect(shell.get('.ant-menu-item-selected').text()).toBe(menuName)
            expect(shell.findAll('.section-tab').map(tab => tab.text())).toEqual(expected!.tabs)
            if (expected!.tabs.length) expect(shell.get('.section-tab.is-active').text()).toBe(section.label)
            else expect(shell.get('.page-title').text()).toBe(menuName)
            for (const url of requests) expect(permitted(url, testCase.codes), url).toBe(true)
          })
        }
      }
    })
  }
})
