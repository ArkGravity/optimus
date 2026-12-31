/* eslint-disable vue/one-component-per-file */
// Rendered gating of the Assets menus for the seven spec roles in both
// locales: sidebar entries, the landing of each workspace base, the selected
// menu, the header section switcher, the cards each page shows and the exact
// requests the opened pages send. Every text is the real, interpolated
// locale message; every role has its own expected record.
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, type PropType } from 'vue'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { Button, Checkbox, Input, InputNumber, Menu, Pagination, Select } from 'ant-design-vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AxiosInstance } from 'axios'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { MeApi } from '@/api/me'
import type { MeMenuNode } from '@/types/api'
import type { AssetsOverview, ChangeItem, SyncRoundSummary, UnitCoverage } from '@/types/assets'
import { makeAssetsAccountApi } from '@/api/assets/account'
import { makeAssetsHistoryApi } from '@/api/assets/history'
import { makeAssetsOverviewApi } from '@/api/assets/overview'
import { makeAssetsResourceApi } from '@/api/assets/resource'
import { makeAssetsScopeApi } from '@/api/assets/scope'
import { makeAssetsSearchApi } from '@/api/assets/search'
import { makeAssetsSyncApi } from '@/api/assets/sync'
import { makeCloudKeyApi } from '@/api/credentials/cloud-key'
import { permissionDirective } from '@/directives/permission'
import { installGuards } from '@/router/guards'
import { staticRoutes } from '@/router/static-routes'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import menuContract from '@/test/fixtures/menu-contract.json'
import { formatDateTime } from '@/utils/date-time'
import { canOpenSection, type SectionAccess } from '@/utils/section-access'
import { database, firewall, instance, vpc } from '@/views/assets/components/__tests__/fixtures'
import { ListTable } from '@/views/assets/components/__tests__/resource-list-contract'
import { inventorySections, syncRunsSection, syncSections } from '@/views/assets/sections'
import AppHeader from '../AppHeader.vue'
import AppSidebar from '../AppSidebar.vue'

type Locale = 'en-US' | 'zh-CN'
const locales: Locale[] = ['en-US', 'zh-CN']

const ACCOUNT = 'assets:account:read'
const RESOURCE = 'assets:resource:read'
const SYNC = 'assets:sync:read'

// Request paths.
const SCOPE = '/assets/scope'
const OVERVIEW = '/assets/overview'
const INSTANCES = '/assets/instances'
const ACCOUNTS = '/assets/cloud-accounts'
const SYNC_RUNS = '/assets/sync-runs'
const SYNC_ROUNDS = '/assets/sync-rounds'
const ROUND_SUMMARY = '/assets/sync-rounds/summary'
const CHANGES = '/assets/changes'
const VPCS = '/assets/vpcs'
const SUBNETS = '/assets/subnets'
const FIREWALLS = '/assets/firewalls'
const DATABASES = '/assets/databases'
const LISTS = [INSTANCES, VPCS, SUBNETS, FIREWALLS, DATABASES]

const ALL_FAMILIES = ['database', 'firewall', 'instance', 'network']
const INSTANCE_KEY = instance.asset_key
const DETAIL = `${INSTANCES}/${encodeURIComponent(INSTANCE_KEY)}`
const TIMELINE = `${DETAIL}/changes`
const BASELINE = '2026-12-01T08:00:00.000000Z'

// The raw tree /me/menus returns: Overview and Inventory need resource
// read, the parent and Sync Center carry no code. Paths follow the seed's
// menu contract.
function menus(codes: string[]): MeMenuNode[] {
  const children: MeMenuNode[] = []
  if (codes.includes(RESOURCE)) {
    children.push({ id: 23, code: 'assets.overview', name: 'menu.assets.overview', path: '/assets/overview', component: 'assets/Overview', permission_code: RESOURCE, icon: '', sort_order: 1, hidden: false })
    children.push({ id: 21, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', permission_code: RESOURCE, icon: '', sort_order: 2, hidden: false })
  }
  children.push({ id: 22, code: 'assets.sync', name: 'menu.assets.sync_center', path: '/assets/sync', component: 'assets/SyncCenter', icon: '', sort_order: 3, hidden: false })
  return [
    { id: 1, code: 'dashboard', name: 'menu.dashboard', path: '/dashboard', component: 'dashboard/Index', icon: 'dashboard', sort_order: 0, hidden: false },
    { id: 20, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: 'cloud-server', sort_order: 1, hidden: false, children },
  ]
}

// What the fake server holds: the caller's data scope, whether the read
// grant covers whole accounts, the recording setting and the list data.
interface World {
  families: string[]
  hasReadGrant: boolean
  grant: 'whole' | 'partial'
  recording: boolean
  // Whether the overview carries a sync tile (the page applies its own gate).
  overviewSync: boolean
  emptyInstances: boolean
}
const defaultWorld: World = { families: ALL_FAMILIES, hasReadGrant: true, grant: 'whole', recording: true, overviewSync: true, emptyInstances: false }

interface Request { url: string; params?: Record<string, unknown> }

const roundSummary = (): SyncRoundSummary => ({
  as_of: '2026-12-31T02:00:00.000000Z', accounts: 2, missing: 0, legacy: 0, prior_revision: 0, failed: 0, partial: 0,
  running: 0, complete: 2, progress: { succeeded: 0, planned: 0 }, newest_complete_at: '2026-12-31T01:00:00.000000Z', oldest_complete_at: '2026-12-31T00:30:00.000000Z',
})
const runRef = { trigger: 'cron' as const, run_id: 41, round_id: 9 }
function change(id: number, patch: Partial<ChangeItem> = {}): ChangeItem {
  return {
    id, asset_key: INSTANCE_KEY, provider: 'gcp', family: 'instance', native_id: `i-${id}`, name: `web-${id}`,
    cloud_account_id: 7, cloud_account_name: 'prod', region: 'europe-west4', kind: 'updated', evidence: 'sweep', source: 'sync',
    changed_fields: ['status'], before: null, after: null, projection_version: 1, observed_at: '2026-12-31T01:30:00.000000Z',
    previous_observed_at: null, asset_deleted_at: null, asset_deleted: false, sync: null, ...patch,
  }
}
const subnet = {
  ...vpc, id: 5, asset_key: 'gcp:subnet:5', subnet_id: 'subnet-5', vpc_id: 'vpc-1', availability_zone: '', native_details: {},
}

// Every API request the pages send, by path, with its parameters. Sync
// refs and coverage follow the server: only a whole-account grant read with
// both codes carries them.
function fakeClient(world: World, codes: string[], requests: Request[]) {
  const syncVisible = world.grant === 'whole' && codes.includes(SYNC) && codes.includes(RESOURCE)
  const history = { schema_installed_on: '2026-12-01', recording_enabled: world.recording, retention_days: 0, retention_horizon: null }
  const page = (items: unknown[], total = items.length) => ({ items, total })
  const body = (url: string): unknown => {
    if (url === SCOPE) return { has_read_grant: world.hasReadGrant, families: world.families, can_create_account: false }
    if (url === OVERVIEW) {
      const overview: AssetsOverview = {
        as_of: '2026-12-31T02:00:00.123456Z',
        counts_mode: 'inline',
        accounts: { in_read_scope: 3 },
        counts: [{ family: 'instance', provider: 'gcp', region: 'europe-west4', live: 4 }],
        tag_gaps: [{ family: 'instance', provider: 'gcp', capability: 'supported', live: 4, unknown: 1, untagged: 0 }],
        sync: world.overviewSync ? { whole_account_accounts: 2, summary: roundSummary() } : null,
        recent_changes: {
          window_hours: 24,
          window: { since: '2026-12-30T02:00:00.123456Z', until: '2026-12-31T02:00:00.123456Z' },
          by_kind: { first_seen: 0, updated: 2, missing_sweep: 0, reappeared: 0, scope_removed: 0 },
          items: [change(1, { sync: runRef }), change(2, { source: 'scope_change' })],
        },
        history,
      }
      return overview
    }
    if (url === CHANGES) {
      const window = { since: '2026-12-30T10:00:00.000000Z', until: '2026-12-31T10:00:00.000000Z' }
      return { as_of: window.until, window, items: [change(1, { sync: syncVisible ? runRef : null }), change(2)], older_cursor: null, newer_cursor: null, history }
    }
    if (url === TIMELINE) {
      const coverage: UnitCoverage = {
        unit: { resource_type: 'instance', location_type: 'zone', location: 'europe-west4-a' }, unit_known: true,
        baseline_at: BASELINE, baseline_run_id: 3, gap_open_since: null, previous_gap_ended_at: null,
      }
      return {
        as_of: '2026-12-31T02:00:00.000000Z', asset: { asset_key: INSTANCE_KEY, name: instance.name, deleted: false },
        items: [change(1, { sync: syncVisible ? runRef : null })], older_cursor: null, newer_cursor: null, history,
        earliest_retained_at: null, coverage: syncVisible ? coverage : null,
      }
    }
    if (url === DETAIL) return instance
    if (url === INSTANCES) return world.emptyInstances ? page([]) : page([instance])
    if (url === VPCS) return page([vpc], 45)
    if (url === SUBNETS) return page([subnet])
    if (url === FIREWALLS) return page([firewall])
    if (url === DATABASES) return page([database])
    if (url === ROUND_SUMMARY) return roundSummary()
    return page([])
  }
  const reply = (url: string, config?: { params?: Record<string, unknown> }) => {
    requests.push({ url, params: config?.params })
    return { data: { code: 0, data: body(url) } }
  }
  return {
    get: vi.fn(async (url: string, config?: { params?: Record<string, unknown> }) => reply(url, config)),
    post: vi.fn(async (url: string) => reply(url)),
  } as unknown as AxiosInstance
}

// The codes the server checks for each request path.
function permitted(url: string, codes: string[]): boolean {
  if (url === SCOPE) return true
  if (url === OVERVIEW) return codes.includes(RESOURCE)
  if (url.startsWith(ACCOUNTS)) return codes.includes(ACCOUNT)
  if (url.startsWith('/assets/sync-')) return codes.includes(SYNC) && codes.includes(RESOURCE)
  if (url.startsWith('/assets/')) return codes.includes(RESOURCE)
  return false
}

// The type switch as buttons, so a click emits the change the real
// segmented control emits.
const Segmented = defineComponent({
  props: { value: { type: String, default: undefined }, options: { type: Array as PropType<Array<{ value: string; label: string }>>, default: () => [] } },
  emits: ['change'],
  setup(props, { emit }) {
    return () => h('div', { 'data-testid': 'network-type' }, props.options.map(option => h('button', { 'data-type': option.value, 'aria-pressed': String(option.value === props.value), onClick: () => emit('change', option.value) }, option.label)))
  },
})
const stubs = {
  // The account form drives a real a-form instance; it is not under test.
  Form: true,
  'a-table': ListTable,
  'a-segmented': Segmented,
  'a-card': { props: ['title'], template: '<section><h3 v-if="title">{{ title }}</h3><slot name="extra" /><slot/></section>' },
  'a-spin': { template: '<div class="spin"><slot/></div>' },
  'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
  'a-alert': { props: ['message'], template: '<div class="alert"><p role="alert">{{ message }}</p><slot name="action" /></div>' },
  'a-tabs': { template: '<div class="tabs"><slot/></div>' },
  'a-tab-pane': { props: ['tab'], template: '<section class="tab-pane"><slot/></section>' },
  'a-tag': { template: '<span><slot/></span>' },
  'a-tooltip': { template: '<span><slot/></span>' },
}
const components = { AMenu: Menu, AButton: Button, AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination }

const Shell = defineComponent({
  setup: () => () => h('div', [h(AppSidebar, { collapsed: false }), h(AppHeader), h(RouterView)]),
})

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

// Lazy page components and chained requests resolve over several ticks.
async function settle() {
  for (let i = 0; i < 6; i++) {
    await flushPromises()
    await new Promise(resolve => setTimeout(resolve, 0))
  }
}

async function open(codes: string[], path: string, locale: Locale, world: Partial<World> = {}) {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() })))
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().setLocale(locale)
  const requests: Request[] = []
  const client = fakeClient({ ...defaultWorld, ...world }, codes, requests)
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
  // The locale is the reactive ref vue-i18n keeps; t interpolates and
  // pluralizes the real messages.
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  wrapper = mount(Shell, {
    attachTo: document.body,
    global: {
      plugins: [i18n, pinia, router],
      components,
      directives: { permission: permissionDirective },
      provide: {
        assetsAccountApi: makeAssetsAccountApi(client),
        assetsResourceApi: makeAssetsResourceApi(client),
        assetsSyncApi: makeAssetsSyncApi(client),
        assetsScopeApi: makeAssetsScopeApi(client),
        assetsSearchApi: makeAssetsSearchApi(client),
        assetsHistoryApi: makeAssetsHistoryApi(client),
        assetsOverviewApi: makeAssetsOverviewApi(client),
        cloudKeyApi: makeCloudKeyApi(client),
      },
      stubs,
      config: { warnHandler: () => {} },
    },
  })
  await settle()
  const t = (key: string, named: Record<string, unknown> = {}, plural?: number) =>
    plural === undefined ? i18n.global.t(key, named) : i18n.global.t(key, named, plural)
  // The exact set of request paths, sorted.
  const endpoints = () => [...new Set(requests.map(request => request.url))].sort()
  return { router, requests, endpoints, wrapper: wrapper!, i18n, t }
}

type Opened = Awaited<ReturnType<typeof open>>

const sorted = (urls: string[]) => [...urls].sort()

function assetItems(shell: VueWrapper, t: Opened['t']) {
  return shell.getComponent(AppSidebar).findAll('.ant-menu-item').map(item => item.text()).filter(text => text !== t('menu.dashboard'))
}

// Every recorded request is one the role may send.
function expectPermitted(requests: Request[], codes: string[]) {
  for (const { url } of requests) expect(permitted(url, codes), url).toBe(true)
}

const OV = 'menu.assets.overview'
const INV = 'menu.assets.inventory'
const SC = 'menu.assets.sync_center'
const inventoryTabs = ['menu.assets.search', 'menu.assets.compute', 'menu.assets.network', 'menu.assets.databases', 'menu.assets.changes']

interface Role {
  name: string
  codes: string[]
  // Sidebar Assets items, in order (menu keys).
  sidebar: string[]
  // /assets/overview; null: no dynamic route, so the catch-all.
  overview: { requests: string[]; syncCard: boolean; runLinks: boolean } | null
  // /assets/inventory, which lands on compute; null: the catch-all.
  inventory: { requests: string[]; emptyListRequests: string[] } | null
  // /assets/sync shown in place; null: forbidden. active null: no switcher.
  sync: { tabs: string[]; active: string | null; requests: string[] } | null
  // Changes and the detail History tab under a whole-account grant.
  // noScopeRequests: Changes on a scope without a read grant. The list is
  // mounted while the scope loads (the PR 1 rule for an unknown scope) and
  // sends its one request before the no-scope state replaces it.
  history: { runLinks: boolean; coverage: boolean; noScopeRequests: string[] } | null
}

const roles: Role[] = [
  { name: 'none', codes: [], sidebar: [], overview: null, inventory: null, sync: null, history: null },
  {
    name: 'account only', codes: [ACCOUNT], sidebar: [SC], overview: null, inventory: null,
    sync: { tabs: [], active: null, requests: [ACCOUNTS, SCOPE] }, history: null,
  },
  {
    name: 'resource only', codes: [RESOURCE], sidebar: [OV, INV],
    overview: { requests: [OVERVIEW, SCOPE], syncCard: false, runLinks: false },
    inventory: { requests: [INSTANCES, SCOPE], emptyListRequests: [INSTANCES, SCOPE] },
    sync: null, history: { runLinks: false, coverage: false, noScopeRequests: [CHANGES, SCOPE] },
  },
  { name: 'sync only', codes: [SYNC], sidebar: [], overview: null, inventory: null, sync: null, history: null },
  {
    name: 'sync + resource', codes: [SYNC, RESOURCE], sidebar: [OV, INV, SC],
    overview: { requests: [OVERVIEW, SCOPE], syncCard: true, runLinks: true },
    inventory: { requests: [INSTANCES, SCOPE], emptyListRequests: [INSTANCES, SCOPE, SYNC_RUNS] },
    sync: { tabs: ['menu.assets.sync_rounds', 'menu.assets.sync_runs'], active: 'menu.assets.sync_rounds', requests: [SCOPE, SYNC_ROUNDS] },
    history: { runLinks: true, coverage: true, noScopeRequests: [CHANGES, SCOPE] },
  },
  {
    name: 'account + sync without resource', codes: [ACCOUNT, SYNC], sidebar: [SC], overview: null, inventory: null,
    sync: { tabs: [], active: null, requests: [ACCOUNTS, SCOPE] }, history: null,
  },
  {
    name: 'all', codes: [ACCOUNT, RESOURCE, SYNC], sidebar: [OV, INV, SC],
    overview: { requests: [OVERVIEW, SCOPE], syncCard: true, runLinks: true },
    inventory: { requests: [ACCOUNTS, INSTANCES, SCOPE], emptyListRequests: [ACCOUNTS, INSTANCES, SCOPE, SYNC_RUNS] },
    sync: { tabs: ['menu.assets.cloud_accounts', 'menu.assets.sync_rounds', 'menu.assets.sync_runs'], active: 'menu.assets.cloud_accounts', requests: [ACCOUNTS, SCOPE] },
    history: { runLinks: true, coverage: true, noScopeRequests: [ACCOUNTS, CHANGES, SCOPE] },
  },
]

// Old list URLs and the target each settles on.
const legacy: [string, string][] = [
  ['/assets/inventory/instances', '/assets/inventory/compute'],
  ['/assets/instances', '/assets/inventory/compute'],
  ['/assets/inventory/vpcs', '/assets/inventory/network/vpcs'],
  ['/assets/vpcs', '/assets/inventory/network/vpcs'],
  ['/assets/inventory/firewalls', '/assets/inventory/network/firewalls'],
  ['/assets/firewalls', '/assets/inventory/network/firewalls'],
  ['/assets/security-groups', '/assets/inventory/network/firewalls'],
  ['/assets/databases', '/assets/inventory/databases'],
]

describe('assets menu matrix setup', () => {
  it('mirrors the seed menu contract order', () => {
    const contract = menuContract.menus.map(menu => menu.path).filter(path => path.startsWith('/assets/'))
    expect(menus([RESOURCE])[1]!.children!.map(menu => menu.path)).toEqual(contract)
  })

  // A missing key would render as itself in both locales and pass vacuously.
  it('asserts only keys both locales define', () => {
    const i18n = createI18n({ legacy: false, locale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
    const keys = [
      'menu.dashboard', 'menu.assets_group', OV, INV, SC, ...inventoryTabs, 'menu.assets.cloud_accounts', 'menu.assets.sync_rounds', 'menu.assets.sync_runs',
      'menu.assets.vpcs', 'menu.assets.subnets', 'menu.assets.firewalls', 'assets.scope.none', 'assets.scope.family_none',
      'assets.overview.sync.title', 'assets.overview.sync.denominator', 'assets.overview.recent.title',
      'assets.changes.coverage.recording_disabled', 'assets.changes.coverage.hidden', 'assets.changes.coverage.baseline',
    ]
    for (const locale of locales) for (const key of keys) expect(i18n.global.te(key, locale), `${locale} ${key}`).toBe(true)
  })

  it('keeps each role\'s empty-list probe in step with the sync runs section', () => {
    for (const role of roles) {
      if (!role.inventory) continue
      expect(role.inventory.emptyListRequests.includes(SYNC_RUNS), role.name).toBe(canOpenSection(syncRunsSection, role.codes))
    }
  })
})

describe('assets menu matrix', () => {
  for (const role of roles) {
    for (const locale of locales) {
      describe(`${role.name} (${locale})`, () => {
        const hasRead = role.codes.includes(RESOURCE)

        it('renders Overview, Inventory and Sync Center in order where readable, following the locale', async () => {
          const { wrapper: shell, t, i18n } = await open(role.codes, '/dashboard', locale)
          const sidebar = shell.getComponent(AppSidebar)
          expect(sidebar.text().includes(t('menu.assets_group'))).toBe(role.sidebar.length > 0)
          expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
          // The locale is reactive: the sidebar re-renders in the other one.
          const other: Locale = locale === 'en-US' ? 'zh-CN' : 'en-US'
          i18n.global.locale.value = other
          await settle()
          expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
          if (role.sidebar.length) expect(t(role.sidebar[0]!)).not.toBe(i18n.global.t(role.sidebar[0]!, {}, { locale }))
        })

        // --- /assets/overview -------------------------------------------
        describe('/assets/overview', () => {
          if (role.overview === null) {
            it('has no dynamic route, so the catch-all, with no request', async () => {
              const { router, endpoints, wrapper: shell, t } = await open(role.codes, OVERVIEW, locale)
              expect(router.currentRoute.value.name).toBe('catchall')
              expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
              expect(endpoints()).toEqual([])
            })
            return
          }
          const expected = role.overview

          it('selects the menu and sends exactly the scope and the overview', async () => {
            const { router, requests, endpoints, wrapper: shell, t } = await open(role.codes, OVERVIEW, locale)
            expect(router.currentRoute.value.path).toBe(OVERVIEW)
            expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
            expect(shell.get('.ant-menu-item-selected').text()).toBe(t(OV))
            expect(shell.findAll('.section-tab')).toHaveLength(0)
            expect(shell.get('.page-title').text()).toBe(t(OV))
            expect(endpoints()).toEqual(sorted(expected.requests))
            expect(requests.filter(request => request.url === OVERVIEW).map(request => request.params)).toEqual([{}])
            expectPermitted(requests, role.codes)
            // Cards: the sync card and the Run links only with both codes.
            const card = shell.find('[data-testid="overview-sync"]')
            expect(card.exists()).toBe(expected.syncCard)
            if (expected.syncCard) {
              expect(card.text()).toContain(t('assets.overview.sync.title'))
              expect(card.text()).toContain(t('assets.overview.sync.denominator', { n: 2 }, 2))
            }
            expect(shell.findAll('[data-testid="change-run"]').map(link => link.attributes('href'))).toEqual(expected.runLinks ? ['/assets/sync/runs?round_id=9&focus_run=41'] : [])
            expect(shell.get('[data-testid="overview-recent"]').text()).toContain(t('assets.overview.recent.title'))
            expect(shell.find('[data-testid="overview-recording-disabled"]').exists()).toBe(false)
          })

          it('shows no sync card for anyone when the overview has no sync tile', async () => {
            const { endpoints, wrapper: shell } = await open(role.codes, OVERVIEW, locale, { overviewSync: false })
            expect(endpoints()).toEqual(sorted(expected.requests))
            expect(shell.find('[data-testid="overview-sync"]').exists()).toBe(false)
            expect(shell.findAll('[data-testid="change-run"]')).toHaveLength(expected.runLinks ? 1 : 0)
          })

          it('shows the recording-disabled copy whenever recording is off', async () => {
            const { wrapper: shell, t } = await open(role.codes, OVERVIEW, locale, { recording: false })
            expect(shell.get('[data-testid="overview-recording-disabled"]').text()).toBe(t('assets.changes.coverage.recording_disabled'))
          })

          it('sends only the scope on a scope without a read grant', async () => {
            const { endpoints, wrapper: shell, t } = await open(role.codes, OVERVIEW, locale, { hasReadGrant: false, families: [] })
            expect(endpoints()).toEqual([SCOPE])
            expect(shell.get('[data-testid="no-asset-scope"]').text()).toContain(t('assets.scope.none'))
            expect(shell.find('[data-testid="overview-tiles"]').exists()).toBe(false)
          })
        })

        // --- /assets/inventory and /assets/sync -------------------------
        it('settles /assets/inventory on compute', async () => {
          const { router, requests, endpoints, wrapper: shell, t } = await open(role.codes, '/assets/inventory', locale)
          expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
          if (role.inventory === null) {
            expect(router.currentRoute.value.name).toBe('catchall')
            expect(endpoints()).toEqual([])
            return
          }
          expect(router.currentRoute.value.path).toBe('/assets/inventory/compute')
          expect(shell.get('.ant-menu-item-selected').text()).toBe(t(INV))
          expect(shell.findAll('.section-tab').map(tab => tab.text())).toEqual(inventoryTabs.map(key => t(key)))
          // Compute is active, not the first tab.
          expect(shell.get('.section-tab.is-active').text()).toBe(t('menu.assets.compute'))
          expect(endpoints()).toEqual(sorted(role.inventory.requests))
          expectPermitted(requests, role.codes)
        })

        if (role.inventory) {
          const inventory = role.inventory
          it('probes the latest sync run for an empty compute list only with the sync runs section', async () => {
            const { router, requests, endpoints } = await open(role.codes, '/assets/inventory', locale, { emptyInstances: true })
            expect(router.currentRoute.value.path).toBe('/assets/inventory/compute')
            expect(endpoints()).toEqual(sorted(inventory.emptyListRequests))
            expectPermitted(requests, role.codes)
          })
        }

        it('applies the Sync Center 403 and default rules at /assets/sync', async () => {
          const { router, requests, endpoints, wrapper: shell, t } = await open(role.codes, '/assets/sync', locale)
          expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
          if (role.sync === null) {
            expect(router.currentRoute.value.name).toBe('forbidden')
            expect(endpoints()).toEqual([])
            return
          }
          // The base shows its first readable section in place.
          expect(router.currentRoute.value.path).toBe('/assets/sync')
          expect(shell.get('.ant-menu-item-selected').text()).toBe(t(SC))
          expect(shell.findAll('.section-tab').map(tab => tab.text())).toEqual(role.sync.tabs.map(key => t(key)))
          if (role.sync.active) expect(shell.get('.section-tab.is-active').text()).toBe(t(role.sync.active))
          else expect(shell.get('.page-title').text()).toBe(t(SC))
          expect(endpoints()).toEqual(sorted(role.sync.requests))
          expectPermitted(requests, role.codes)
        })

        // Opening a section route directly selects the same workspace menu
        // and switcher tab as navigating to it; a denied one keeps the
        // sidebar.
        for (const [workspace, menuName, sections, tabs] of [
          ['/assets/inventory', INV, inventorySections, role.inventory ? inventoryTabs : null],
          ['/assets/sync', SC, syncSections, role.sync?.tabs ?? null],
        ] as const) {
          for (const section of sections as readonly (SectionAccess & { key: string; label: string })[]) {
            const path = `${workspace}/${section.key}`
            it(`renders ${path}`, async () => {
              const { router, requests, wrapper: shell, t } = await open(role.codes, path, locale)
              expect(assetItems(shell, t)).toEqual(role.sidebar.map(key => t(key)))
              if (!canOpenSection(section, role.codes)) {
                expect(router.currentRoute.value.name).toBe('forbidden')
                expect(requests).toEqual([])
                return
              }
              expect(tabs).not.toBeNull()
              // The network section lands on its first type in scope.
              expect(router.currentRoute.value.path).toBe(path === '/assets/inventory/network' ? '/assets/inventory/network/vpcs' : path)
              expect(shell.get('.ant-menu-item-selected').text()).toBe(t(menuName))
              expect(shell.findAll('.section-tab').map(tab => tab.text())).toEqual(tabs!.map(key => t(key)))
              if (tabs!.length) expect(shell.get('.section-tab.is-active').text()).toBe(t(section.label))
              else expect(shell.get('.page-title').text()).toBe(t(menuName))
              expectPermitted(requests, role.codes)
            })
          }
        }

        // --- Network landing, type URLs and legacy mappings -------------
        describe('network', () => {
          const NETWORK = '/assets/inventory/network'
          if (!hasRead) {
            it('denies the section, every type URL and every legacy mapping', async () => {
              for (const path of [NETWORK, `${NETWORK}/vpcs`, `${NETWORK}/subnets`, `${NETWORK}/firewalls`, ...legacy.map(([from]) => from)]) {
                const { router, requests } = await open(role.codes, `${path}?x=1#h`, locale)
                expect(router.currentRoute.value.name, path).toBe('forbidden')
                expect(requests, path).toEqual([])
                wrapper?.unmount()
                wrapper = undefined
              }
            })
            return
          }

          const listCalls = (requests: Request[]) => requests.filter(request => [VPCS, SUBNETS, FIREWALLS].includes(request.url))
          const typeSwitch = (shell: VueWrapper, t: Opened['t']) => {
            expect(shell.findAll('[data-testid="network-type"] [data-type]').map(button => button.text())).toEqual(['menu.assets.vpcs', 'menu.assets.subnets', 'menu.assets.firewalls'].map(key => t(key)))
          }

          it('lands a firewall-only scope on firewalls', async () => {
            const { router, requests, endpoints } = await open(role.codes, NETWORK, locale, { families: ['firewall'] })
            expect(router.currentRoute.value.path).toBe(`${NETWORK}/firewalls`)
            expect(listCalls(requests).map(request => request.url)).toEqual([FIREWALLS])
            expect(endpoints()).toContain(FIREWALLS)
            expectPermitted(requests, role.codes)
          })

          it('lands a full scope on vpcs', async () => {
            const { router, requests, wrapper: shell, t } = await open(role.codes, NETWORK, locale)
            expect(router.currentRoute.value.path).toBe(`${NETWORK}/vpcs`)
            expect(listCalls(requests).map(request => request.url)).toEqual([VPCS])
            typeSwitch(shell, t)
            expectPermitted(requests, role.codes)
          })

          it('lands an instance-only scope on vpcs with no vpcs request', async () => {
            const { router, requests, wrapper: shell, t } = await open(role.codes, NETWORK, locale, { families: ['instance'] })
            expect(router.currentRoute.value.path).toBe(`${NETWORK}/vpcs`)
            expect(requests.some(request => request.url === VPCS)).toBe(false)
            expect(listCalls(requests)).toEqual([])
            expect(shell.get('[data-testid="no-family-scope"]').text()).toContain(t('assets.scope.family_none'))
            typeSwitch(shell, t)
          })

          it('lands a scope without a read grant on vpcs with the switch and the no-scope hint, and no list call', async () => {
            const { router, requests, wrapper: shell, t } = await open(role.codes, NETWORK, locale, { hasReadGrant: false, families: [] })
            expect(router.currentRoute.value.path).toBe(`${NETWORK}/vpcs`)
            expect(shell.get('[data-testid="no-asset-scope"]').text()).toContain(t('assets.scope.none'))
            typeSwitch(shell, t)
            expect(requests.filter(request => LISTS.includes(request.url))).toEqual([])
          })

          for (const type of ['vpcs', 'subnets', 'firewalls']) {
            it(`keeps query and hash on ${NETWORK}/${type}`, async () => {
              const { router, requests, wrapper: shell } = await open(role.codes, `${NETWORK}/${type}?x=1#h`, locale)
              expect(router.currentRoute.value.fullPath).toBe(`${NETWORK}/${type}?x=1#h`)
              expect(shell.get(`[data-type="${type}"]`).attributes('aria-pressed')).toBe('true')
              expect(listCalls(requests).map(request => request.url)).toEqual([{ vpcs: VPCS, subnets: SUBNETS, firewalls: FIREWALLS }[type]])
              expectPermitted(requests, role.codes)
            })
          }

          for (const [from, to] of legacy) {
            it(`settles ${from} on ${to} with query and hash`, async () => {
              const { router, requests, wrapper: shell, t } = await open(role.codes, `${from}?x=1#h`, locale)
              expect(router.currentRoute.value.fullPath).toBe(`${to}?x=1#h`)
              expect(shell.get('.ant-menu-item-selected').text()).toBe(t(INV))
              const list = { '/assets/inventory/compute': INSTANCES, '/assets/inventory/network/vpcs': VPCS, '/assets/inventory/network/firewalls': FIREWALLS, '/assets/inventory/databases': DATABASES }[to]
              expect(requests.filter(request => LISTS.includes(request.url)).map(request => request.url)).toEqual([list])
              expectPermitted(requests, role.codes)
            })
          }

          it('keeps a filter and an explicit non-first page on /network/vpcs across a visit to compute', async () => {
            const { router, requests, wrapper: shell } = await open(role.codes, `${NETWORK}/vpcs`, locale)
            const q = () => shell.get<HTMLInputElement>('[data-testid="q"] input, input[data-testid="q"]')
            await q().setValue('prod')
            await settle()
            await shell.get('.ant-pagination-item-2').trigger('click')
            await settle()
            const vpcParams = () => requests.filter(request => request.url === VPCS).map(request => request.params)
            expect(vpcParams().at(-1)).toMatchObject({ q: 'prod', page: 2 })
            await router.push('/assets/inventory/compute')
            await settle()
            expect(router.currentRoute.value.path).toBe('/assets/inventory/compute')
            await router.push(`${NETWORK}/vpcs`)
            await settle()
            expect(q().element.value).toBe('prod')
            expect(shell.get('.ant-pagination-item-active').text()).toBe('2')
            expect(vpcParams().at(-1)).toMatchObject({ q: 'prod', page: 2 })
            expectPermitted(requests, role.codes)
          })
        })

        // --- Changes and the detail History tab -------------------------
        describe('changes and history', () => {
          const CHANGES_PATH = '/assets/inventory/changes'
          const HISTORY_PATH = `/assets/instances/${INSTANCE_KEY}?tab=history`
          const runLinks = (shell: VueWrapper) => shell.findAll('a[href^="/assets/sync/runs?"]').map(link => link.attributes('href'))

          if (role.history === null) {
            it('denies Changes and the detail with no request', async () => {
              for (const path of [CHANGES_PATH, HISTORY_PATH]) {
                const { router, requests } = await open(role.codes, path, locale)
                expect(router.currentRoute.value.name, path).toBe('forbidden')
                expect(requests, path).toEqual([])
                wrapper?.unmount()
                wrapper = undefined
              }
            })
            return
          }
          const expected = role.history

          it('shows Run links on Changes only with a whole grant and both codes', async () => {
            const { requests, endpoints, wrapper: shell } = await open(role.codes, CHANGES_PATH, locale)
            expect(endpoints()).toContain(CHANGES)
            expect(shell.findAll('[data-row]')).toHaveLength(2)
            expect(runLinks(shell)).toEqual(expected.runLinks ? ['/assets/sync/runs?round_id=9&focus_run=41'] : [])
            expectPermitted(requests, role.codes)
          })

          it('shows Run links and coverage on the History tab only with a whole grant and both codes', async () => {
            const { requests, endpoints, wrapper: shell, t } = await open(role.codes, HISTORY_PATH, locale)
            expect(endpoints()).toEqual(sorted([DETAIL, TIMELINE]))
            const facts = shell.get('[data-testid="history-facts"]').text()
            const baseline = t('assets.changes.coverage.baseline', { time: formatDateTime(BASELINE, '—') })
            if (expected.coverage) {
              expect(facts).toContain(baseline)
              expect(facts).not.toContain(t('assets.changes.coverage.hidden'))
            } else {
              expect(facts).toContain(t('assets.changes.coverage.hidden'))
              expect(facts).not.toContain(baseline)
            }
            expect(runLinks(shell)).toEqual(expected.runLinks ? ['/assets/sync/runs?round_id=9&focus_run=41'] : [])
            expectPermitted(requests, role.codes)
          })

          it('shows neither under a partial grant', async () => {
            const changes = await open(role.codes, CHANGES_PATH, locale, { grant: 'partial' })
            expect(changes.wrapper.findAll('[data-row]')).toHaveLength(2)
            expect(runLinks(changes.wrapper)).toEqual([])
            changes.wrapper.unmount()
            wrapper = undefined
            const detail = await open(role.codes, HISTORY_PATH, locale, { grant: 'partial' })
            expect(detail.wrapper.get('[data-testid="history-facts"]').text()).toContain(detail.t('assets.changes.coverage.hidden'))
            expect(runLinks(detail.wrapper)).toEqual([])
          })

          it('shows the recording-disabled copy on Changes and History when recording is off', async () => {
            const changes = await open(role.codes, CHANGES_PATH, locale, { recording: false })
            expect(changes.wrapper.get('[data-testid="history-facts"]').text()).toContain(changes.t('assets.changes.coverage.recording_disabled'))
            changes.wrapper.unmount()
            wrapper = undefined
            const detail = await open(role.codes, HISTORY_PATH, locale, { recording: false })
            expect(detail.wrapper.get('[data-testid="history-facts"]').text()).toContain(detail.t('assets.changes.coverage.recording_disabled'))
          })

          it('shows the no-scope state on Changes for a missing scope', async () => {
            const { requests, endpoints, wrapper: shell, t } = await open(role.codes, CHANGES_PATH, locale, { hasReadGrant: false, families: [] })
            expect(shell.get('[data-testid="no-asset-scope"]').text()).toContain(t('assets.scope.none'))
            expect(shell.find('[data-testid="history-facts"]').exists()).toBe(false)
            expect(shell.findAll('[data-row]')).toHaveLength(0)
            expect(endpoints()).toEqual(sorted(expected.noScopeRequests))
            expectPermitted(requests, role.codes)
          })
        })
      })
    }
  }
})
