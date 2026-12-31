import { h } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { MeApi } from '@/api/me'
import WorkspaceView from '@/components/layout/WorkspaceView.vue'
import { permissionDirective } from '@/directives/permission'
import { installGuards } from '@/router/guards'
import { staticRoutes } from '@/router/static-routes'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import menuContract from '@/test/fixtures/menu-contract.json'
import type { MeUser } from '@/types/api'
import type { AssetsOverview, AssetsScopeSummary, ChangeItem, Provider, SyncRoundSummary } from '@/types/assets'
import { choose, listStubs, pending, signedInPinia } from '../../components/__tests__/resource-list-contract'
import Overview from '../../Overview.vue'
import { allChangesLink, familyListLink, installedProviders } from '../model'

type Locale = 'en-US' | 'zh-CN'
const RESOURCE = 'assets:resource:read'
const SYNC = 'assets:sync:read'
const BOTH = [RESOURCE, SYNC]
const allFamilies = ['database', 'firewall', 'instance', 'network']
const scopeOf = (families: string[] = allFamilies, hasReadGrant = true): AssetsScopeSummary => ({ has_read_grant: hasReadGrant, families, can_create_account: false })

const summary = (patch: Partial<SyncRoundSummary> = {}): SyncRoundSummary => ({
  as_of: '2026-12-31T03:00:00.123456789+01:00', accounts: 5, missing: 0, legacy: 0, prior_revision: 0, failed: 0, partial: 0,
  running: 0, complete: 5, progress: { succeeded: 0, planned: 0 }, newest_complete_at: '2026-12-31T01:00:00.000000Z', oldest_complete_at: null, ...patch,
})
function change(id: number, patch: Partial<ChangeItem> = {}): ChangeItem {
  return {
    id, asset_key: `aws:instance:${id}`, provider: 'aws', family: 'instance', native_id: `i-${id}`, name: `web-${id}`,
    cloud_account_id: 7, cloud_account_name: 'prod', region: 'eu-west-1', kind: 'updated', evidence: 'sweep', source: 'sync',
    changed_fields: ['status'], before: null, after: null, projection_version: 1, observed_at: '2026-12-31T01:30:00.000000Z',
    previous_observed_at: null, asset_deleted_at: null, asset_deleted: false, sync: null, ...patch,
  }
}
function overview(patch: Partial<AssetsOverview> = {}): AssetsOverview {
  return {
    as_of: '2026-12-31T02:00:00.123456Z',
    counts_mode: 'inline',
    accounts: { in_read_scope: 7 },
    counts: [
      { family: 'instance', provider: 'aws', region: 'eu-west-1', live: 3 },
      { family: 'instance', provider: 'gcp', region: 'us-central1', live: 4 },
      { family: 'vpc', provider: 'gcp', region: '', live: 2 },
    ],
    tag_gaps: [
      { family: 'instance', provider: 'aws', capability: 'supported', live: 3, unknown: 2, untagged: 1 },
      { family: 'vpc', provider: 'gcp', capability: 'not_applicable', live: 2 },
    ],
    sync: null,
    recent_changes: {
      window_hours: 24,
      window: { since: '2026-12-30T02:00:00.123456Z', until: '2026-12-31T02:00:00.123456Z' },
      by_kind: { first_seen: 1, updated: 2, missing_sweep: 0, reappeared: 0, scope_removed: 0 },
      items: [change(1, { sync: { trigger: 'cron', run_id: 41, round_id: 9 } }), change(2, { source: 'scope_change' })],
    },
    history: { schema_installed_on: '2026-12-01', recording_enabled: true, retention_days: 0, retention_horizon: null },
    ...patch,
  }
}
const withSync = (sync: AssetsOverview['sync'], patch: Partial<AssetsOverview> = {}) => overview({ sync, ...patch })

const stubs = {
  'a-card': { props: ['title'], template: '<section><h3 v-if="title">{{ title }}</h3><slot name="extra" /><slot/></section>' },
  'a-spin': { template: '<div class="spin"><slot/></div>' },
  'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
  'a-alert': { props: ['message'], template: '<div class="alert"><p role="alert">{{ message }}</p><slot name="action" /></div>' },
}
const components = { AButton: Button, ASelect: Select }

const mounted: VueWrapper[] = []
beforeEach(() => { vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() }))) })
afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()); document.body.innerHTML = ''; vi.unstubAllGlobals() })

const blank = { render: () => h('p') }
function pageRouter(): Router {
  return createRouter({ history: createMemoryHistory(), routes: [
    { path: '/assets/overview', component: blank },
    { path: '/assets/inventory/:section(compute|databases|changes)', component: blank },
    { path: '/assets/inventory/network/:type', component: blank },
    ...['instances', 'vpcs', 'subnets', 'firewalls', 'databases'].map(family => ({ path: `/assets/${family}/:id`, name: `assets.${family}.detail`, component: blank })),
    { path: '/assets/sync/runs', component: blank },
    { path: '/system/data-policies', component: blank },
    { path: '/login', component: blank },
  ] })
}

interface OpenOptions {
  href?: string
  codes?: string[]
  locale?: Locale
  scope?: ReturnType<typeof vi.fn>
  get?: ReturnType<typeof vi.fn>
  installed?: typeof installedProviders
}
async function open(options: OpenOptions = {}) {
  const pinia = signedInPinia(options.codes ?? [RESOURCE])
  const auth = useAuthStore()
  const app = useAppStore()
  app.setLocale(options.locale ?? 'en-US')
  const scope = options.scope ?? vi.fn().mockResolvedValue(scopeOf())
  const get = options.get ?? vi.fn().mockResolvedValue(overview())
  const router = pageRouter()
  await router.push(options.href ?? '/assets/overview')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: options.locale ?? 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const wrapper = mount(Overview, {
    attachTo: document.body,
    props: options.installed ? { installed: options.installed } : {},
    global: {
      plugins: [i18n, pinia, router],
      provide: { assetsScopeApi: { get: scope }, assetsOverviewApi: { get } },
      directives: { permission: permissionDirective },
      components,
      stubs,
    },
  })
  mounted.push(wrapper)
  await flushPromises()
  const setLocale = async (locale: Locale) => { i18n.global.locale.value = locale; app.setLocale(locale); await flushPromises() }
  return { wrapper, router, auth, scope, get, setLocale }
}
const text = (wrapper: VueWrapper) => wrapper.text()
const tiles = (wrapper: VueWrapper) => wrapper.find('[data-testid="overview-tiles"]').exists()
const href = (wrapper: VueWrapper, selector: string) => wrapper.get(selector).attributes('href')

const copy = {
  'en-US': {
    visible: 'Visible assets', accounts: 'Accounts in your data scope', changes: 'Changes in 24 h', unknown: 'Assets without tag evidence',
    rounds: 'Rounds complete', one: '1 account you read whole', five: '5 accounts you read whole', synced: 'Synced',
    wholeNone: 'No account is in your whole-account scope', outside: 'Outside your data scope', notCollected: 'Not collected for Aliyun yet',
    scopeFailed: 'Could not load your asset data scope.', failed: 'Could not load the overview.', noScope: 'No asset scope has been granted yet',
    recording: 'Recording is disabled', all: 'All changes', tagTitle: 'Tag gaps', notApplicable: 'Tags not applicable', global: 'Global',
    recent: 'Recent changes', empty: 'No changes in the last 24 hours', gapsEmpty: 'No tag gaps to show', providerAll: 'All providers', noAccess: 'You do not have access to asset resources', syncTitle: 'Sync health', retry: 'Retry', never: 'Never synced in retention',
  },
  'zh-CN': {
    visible: '可见资产', accounts: '数据范围内的账号', changes: '24 小时内的变更', unknown: '缺少标签证据的资产',
    rounds: '已完成轮次', one: '您可完整读取的 1 个账号', five: '您可完整读取的 5 个账号', synced: '同步于',
    wholeNone: '您的整账号范围内没有账号', outside: '不在您的数据范围内', notCollected: '尚未采集 Aliyun 的此类资源',
    scopeFailed: '无法加载您的资产数据范围。', failed: '无法加载概览。', noScope: '尚未授予资产范围',
    recording: '变更记录已停用', all: '全部变更', tagTitle: '标签缺口', notApplicable: '标签不适用', global: '全局',
    recent: '最近变更', empty: '最近 24 小时内没有变更', gapsEmpty: '暂无标签缺口', providerAll: '全部云服务商', noAccess: '您没有访问资产资源的权限', syncTitle: '同步状况', retry: '重试', never: '保留期内从未同步',
  },
} as const

describe('Overview page', () => {
  describe.each(['en-US', 'zh-CN'] as const)('in %s', locale => {
    const c = copy[locale]

    it('resource only: no sync card and the labels render', async () => {
      const { wrapper, get, setLocale } = await open({ locale })
      expect(get).toHaveBeenCalledTimes(1)
      expect(get).toHaveBeenCalledWith({})
      expect(wrapper.find('[data-testid="overview-sync"]').exists()).toBe(false)
      for (const label of [c.visible, c.accounts, c.changes, c.unknown, c.recent, c.tagTitle]) expect(text(wrapper)).toContain(label)
      expect(text(wrapper)).not.toContain(c.rounds)
      expect(wrapper.get('[data-testid="overview-provider"]').text()).toContain(c.providerAll)
      expect(wrapper.get('[data-testid="kpi-visible"]').text()).toContain('9')
      expect(wrapper.get('[data-testid="kpi-accounts"]').text()).toContain('7')
      expect(wrapper.get('[data-testid="kpi-changes"]').text()).toContain('3')
      expect(wrapper.get('[data-testid="kpi-tag-unknown"]').text()).toContain('2')
      // The locale switches reactively.
      const other = locale === 'en-US' ? 'zh-CN' : 'en-US'
      await setLocale(other)
      expect(text(wrapper)).toContain(copy[other].visible)
    })

    it('both codes: singular and plural denominators, Synced only when complete', async () => {
      const one = await open({ locale, codes: BOTH, get: vi.fn().mockResolvedValue(withSync({ whole_account_accounts: 1, summary: summary({ accounts: 1, complete: 1 }) })) })
      const card = () => one.wrapper.get('[data-testid="overview-sync"]').text()
      expect(card()).toContain(c.syncTitle)
      expect(card()).toContain(c.one)
      expect(card()).toContain(c.synced)
      expect(one.wrapper.get('[data-testid="kpi-rounds"]').text()).toContain(c.rounds)
      expect(one.wrapper.get('[data-testid="kpi-rounds"]').text()).toContain('1 / 1')
      one.wrapper.unmount()

      const five = await open({ locale, codes: BOTH, get: vi.fn().mockResolvedValue(withSync({ whole_account_accounts: 5, summary: summary({ complete: 4, missing: 1 }) })) })
      const fiveCard = five.wrapper.get('[data-testid="overview-sync"]').text()
      expect(fiveCard).toContain(c.five)
      expect(fiveCard).toContain(c.never)
      expect(fiveCard).not.toContain(c.synced)
      expect(five.wrapper.get('[data-testid="kpi-rounds"]').text()).toContain('4 / 5')
    })

    it('null summary: the whole-account-none state and no rounds KPI', async () => {
      const { wrapper } = await open({ locale, codes: BOTH, get: vi.fn().mockResolvedValue(withSync({ whole_account_accounts: 0, summary: null })) })
      expect(wrapper.get('[data-testid="overview-sync"]').text()).toContain(c.wholeNone)
      expect(wrapper.find('[data-testid="kpi-rounds"]').exists()).toBe(false)
      expect(text(wrapper)).not.toContain(c.rounds)
    })

    it('grid and zeros: a GCP-only grid, zero versus outside-scope cells', async () => {
      const { wrapper } = await open({ locale, href: '/assets/overview?provider=gcp', scope: vi.fn().mockResolvedValue(scopeOf(['instance', 'network'])) })
      const grid = wrapper.get('[data-testid="overview-grid"]')
      expect(grid.findAll('th[data-provider]').map(th => th.attributes('data-provider'))).toEqual(['gcp'])
      expect(grid.find('[data-cell="instance-aws"]').exists()).toBe(false)
      expect(grid.get('[data-cell="instance-gcp"]').text()).toBe('4')
      expect(grid.get('[data-cell="vpc-gcp"]').text()).toBe('2')
      // In scope without rows is a zero link, never "outside".
      expect(grid.get('[data-cell="subnet-gcp"]').text()).toBe('0')
      expect(grid.find('[data-cell="subnet-gcp"] a').exists()).toBe(true)
      expect(grid.get('[data-cell="firewall-gcp"]').text()).toBe(c.outside)
      expect(grid.get('[data-cell="database-gcp"]').text()).toBe(c.outside)
      expect(grid.get('[data-cell="database-gcp"]').find('a').exists()).toBe(false)
    })

    it('grid: a provider not collected for a family', async () => {
      const installed = { ...installedProviders, vpc: ['aws', 'gcp'] as Provider[] }
      const { wrapper } = await open({ locale, installed })
      expect(wrapper.get('[data-cell="vpc-aliyun"]').text()).toBe(c.notCollected)
      expect(wrapper.get('[data-cell="subnet-aliyun"]').text()).toBe('0')
    })

    it('tag gaps and the region breakdown render', async () => {
      const { wrapper } = await open({ locale })
      const gaps = wrapper.get('[data-testid="overview-tag-gaps"]')
      expect(gaps.text()).toContain(c.tagTitle)
      const supported = gaps.get('[data-gap="instance-aws"]')
      expect(supported.get('[data-column="live"]').text()).toBe('3')
      expect(supported.get('[data-column="unknown"]').text()).toBe('2')
      expect(supported.get('[data-column="untagged"]').text()).toBe('1')
      expect(gaps.get('[data-gap="vpc-gcp"]').text()).toContain(c.notApplicable)
      const regions = wrapper.get('[data-testid="overview-regions"]')
      expect(regions.findAll('[data-region]').map(row => row.attributes('data-region'))).toEqual(['us-central1', 'eu-west-1', 'global'])
      expect(regions.get('[data-region="global"]').text()).toContain(c.global)
    })

    it('tag gaps: an empty list says so', async () => {
      const { wrapper } = await open({ locale, get: vi.fn().mockResolvedValue(overview({ tag_gaps: [] })) })
      const gaps = wrapper.get('[data-testid="overview-tag-gaps"]')
      expect(gaps.get('[data-testid="overview-tag-gaps-empty"]').text()).toBe(c.gapsEmpty)
      expect(gaps.find('table').exists()).toBe(false)
    })

    it('losing resource read shows the no-access state, not a spinner', async () => {
      const { wrapper, auth, get } = await open({ locale, codes: BOTH })
      expect(tiles(wrapper)).toBe(true)
      auth.setPermissions([SYNC])
      await flushPromises()
      expect(wrapper.get('[data-testid="overview-no-access"]').text()).toContain(c.noAccess)
      expect(wrapper.find('[data-testid="overview-loading"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="overview-scope-pending"]').exists()).toBe(false)
      expect(get).toHaveBeenCalledTimes(1)
    })

    it('recording off: the notice shows for a resource-only reader', async () => {
      const facts = { schema_installed_on: null, recording_enabled: false, retention_days: 0, retention_horizon: null }
      const { wrapper } = await open({ locale, get: vi.fn().mockResolvedValue(overview({ history: facts })) })
      expect(wrapper.get('[data-testid="overview-recording-disabled"]').text()).toBe(c.recording)
      expect(wrapper.find('[data-testid="overview-sync"]').exists()).toBe(false)
    })

    it('recent changes: an empty window says so', async () => {
      const empty = overview()
      empty.recent_changes = { ...empty.recent_changes, items: [] }
      const { wrapper } = await open({ locale, get: vi.fn().mockResolvedValue(empty) })
      expect(wrapper.get('[data-testid="overview-recent"]').text()).toContain(c.empty)
      expect(wrapper.find('[data-testid="overview-recording-disabled"]').exists()).toBe(false)
    })

    it('scope error: one retry that refreshes the scope, then requests the overview', async () => {
      const scope = vi.fn().mockRejectedValueOnce(new Error('down')).mockResolvedValue(scopeOf())
      const { wrapper, get } = await open({ locale, scope })
      expect(wrapper.get('[data-testid="overview-scope-error"]').text()).toContain(c.scopeFailed)
      expect(wrapper.findAll('button').filter(b => b.text().replace(/\s/g, '') === c.retry.replace(/\s/g, ''))).toHaveLength(1)
      expect(get).not.toHaveBeenCalled()
      await wrapper.get('[data-testid="overview-scope-retry"]').trigger('click')
      await flushPromises()
      expect(scope).toHaveBeenCalledTimes(2)
      expect(get).toHaveBeenCalledTimes(1)
      expect(tiles(wrapper)).toBe(true)
    })

    it('a rejected base request: one error, one retry, no earlier tiles; retry refreshes once and fetches once', async () => {
      const get = vi.fn().mockResolvedValueOnce(overview()).mockRejectedValueOnce(new Error('down')).mockResolvedValue(overview({ accounts: { in_read_scope: 11 } }))
      const { wrapper, router, scope } = await open({ locale, get })
      expect(tiles(wrapper)).toBe(true)
      await router.replace('/assets/overview?provider=aws')
      await flushPromises()
      expect(get).toHaveBeenCalledTimes(2)
      expect(wrapper.get('[data-testid="overview-error"]').text()).toContain(c.failed)
      expect(wrapper.findAll('button').filter(b => b.text().replace(/\s/g, '') === c.retry.replace(/\s/g, ''))).toHaveLength(1)
      expect(tiles(wrapper)).toBe(false)
      const scopeCalls = scope.mock.calls.length
      await wrapper.get('[data-testid="overview-retry"]').trigger('click')
      await flushPromises()
      expect(scope).toHaveBeenCalledTimes(scopeCalls + 1)
      expect(get).toHaveBeenCalledTimes(3)
      expect(get).toHaveBeenLastCalledWith({ provider: 'aws' })
      expect(wrapper.get('[data-testid="kpi-accounts"]').text()).toContain('11')
    })

    it('no read grant: the no-scope state with the policy link and no request', async () => {
      const { wrapper, get } = await open({ locale, codes: [RESOURCE, 'system:data_policy:read', 'system:data_policy:write'], scope: vi.fn().mockResolvedValue(scopeOf([], false)) })
      expect(wrapper.get('[data-testid="no-asset-scope"]').text()).toContain(c.noScope)
      expect(wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(true)
      expect(get).not.toHaveBeenCalled()
      // Without the policy codes the hint stays, the link does not.
      const plain = await open({ locale, scope: vi.fn().mockResolvedValue(scopeOf([], false)) })
      expect(plain.wrapper.get('[data-testid="no-asset-scope"]').text()).toContain(c.noScope)
      expect(plain.wrapper.find('[data-testid="configure-data-policies"]').exists()).toBe(false)
      expect(plain.get).not.toHaveBeenCalled()
    })

    it('links: All changes keeps the window and provider, Run only with sync, cells carry overview_provider', async () => {
      const { wrapper, router } = await open({ locale, codes: BOTH, href: '/assets/overview?provider=aws', get: vi.fn().mockResolvedValue(withSync({ whole_account_accounts: 5, summary: summary() })) })
      const all = wrapper.get('[data-testid="overview-all-changes"]')
      expect(all.text()).toBe(c.all)
      expect(all.attributes('href')).toBe(router.resolve(allChangesLink(overview(), 'aws')).href)
      const query = new URLSearchParams(all.attributes('href')!.split('?')[1])
      expect(query.get('since')).toBe('2026-12-30T02:00:00.123456Z')
      expect(query.get('until')).toBe('2026-12-31T02:00:00.123456Z')
      expect(query.get('provider')).toBe('aws')
      expect(href(wrapper, '[data-change="1"] [data-testid="change-run"]')).toBe('/assets/sync/runs?round_id=9&focus_run=41')
      expect(wrapper.find('[data-change="2"] [data-testid="change-run"]').exists()).toBe(false)
      expect(href(wrapper, '[data-change="1"] [data-testid="change-asset"]')).toBe(router.resolve({ name: 'assets.instances.detail', params: { id: 'aws:instance:1' } }).href)
      expect(href(wrapper, '[data-cell="instance-aws"] a')).toBe(router.resolve(familyListLink('instance', 'aws')).href)
      expect(href(wrapper, '[data-cell="instance-aws"] a')).toContain('overview_provider=aws')
    })
  })

  it('drops an invalid provider', async () => {
    const { router, get } = await open({ href: '/assets/overview?provider=azure&x=1' })
    expect(router.currentRoute.value.fullPath).toBe('/assets/overview?x=1')
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith({})
  })

  it('the provider control replaces the URL; All providers removes it', async () => {
    const { wrapper, router, get } = await open({ href: '/assets/overview?x=1' })
    const push = vi.spyOn(router, 'push')
    await choose(wrapper, 'overview-provider', 'GCP')
    expect(router.currentRoute.value.fullPath).toBe('/assets/overview?x=1&provider=gcp')
    expect(get).toHaveBeenLastCalledWith({ provider: 'gcp' })
    await choose(wrapper, 'overview-provider', 'All providers')
    expect(router.currentRoute.value.fullPath).toBe('/assets/overview?x=1')
    expect(get).toHaveBeenLastCalledWith({})
    expect(push).not.toHaveBeenCalled()
  })

  it('provider change: tiles clear before the response and the scope is refreshed', async () => {
    const next = pending<AssetsOverview>()
    const get = vi.fn().mockResolvedValueOnce(overview()).mockReturnValueOnce(next.promise)
    const { wrapper, router, scope } = await open({ get })
    expect(tiles(wrapper)).toBe(true)
    expect(scope).toHaveBeenCalledTimes(1)
    await router.replace('/assets/overview?provider=gcp')
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenLastCalledWith({ provider: 'gcp' })
    expect(tiles(wrapper)).toBe(false)
    next.resolve(overview({ accounts: { in_read_scope: 2 } }))
    await flushPromises()
    expect(wrapper.get('[data-testid="kpi-accounts"]').text()).toContain('2')
  })

  it('a provider deep link loads the scope once and the overview once', async () => {
    const { scope, get } = await open({ href: '/assets/overview?provider=gcp' })
    expect(scope).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith({ provider: 'gcp' })
  })

  it('provider change: a late old response is dropped', async () => {
    const first = pending<AssetsOverview>()
    const second = pending<AssetsOverview>()
    const get = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const { wrapper, router } = await open({ get })
    await router.replace('/assets/overview?provider=gcp')
    await flushPromises()
    expect(get).toHaveBeenCalledTimes(2)
    first.resolve(overview({ accounts: { in_read_scope: 99 } }))
    await flushPromises()
    expect(tiles(wrapper)).toBe(false)
    second.resolve(overview({ accounts: { in_read_scope: 3 } }))
    await flushPromises()
    expect(wrapper.get('[data-testid="kpi-accounts"]').text()).toContain('3')
    expect(text(wrapper)).not.toContain('99')
  })

  it('revoking resource read clears the page with no request', async () => {
    const { wrapper, auth, get } = await open({ codes: BOTH })
    expect(tiles(wrapper)).toBe(true)
    auth.setPermissions([SYNC])
    await flushPromises()
    expect(tiles(wrapper)).toBe(false)
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('revoking resource read sends neither a scope nor an overview request; restoring loads once', async () => {
    const { wrapper, auth, scope, get } = await open({ codes: BOTH })
    expect(scope).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledTimes(1)
    auth.setPermissions([SYNC])
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="overview-scope-pending"]').exists()).toBe(false)
    auth.setPermissions(BOTH)
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenCalledTimes(2)
    expect(tiles(wrapper)).toBe(true)
  })

  it('sign-out and navigation to Login send nothing; signing in again loads once', async () => {
    const { wrapper, router, auth, scope, get } = await open({ codes: BOTH })
    expect(scope).toHaveBeenCalledTimes(1)
    auth.reset()
    await router.push('/login')
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledTimes(1)
    expect(tiles(wrapper)).toBe(false)
    await router.push('/assets/overview')
    auth.setUser({ id: 1, username: 'reader' } as MeUser)
    auth.setPermissions(BOTH)
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenCalledTimes(2)
    expect(tiles(wrapper)).toBe(true)
  })

  it('a pending scope is dropped on sign-out without another request', async () => {
    const first = pending<AssetsScopeSummary>()
    const { wrapper, auth, scope, get } = await open({ scope: vi.fn().mockReturnValueOnce(first.promise) })
    auth.reset()
    await flushPromises()
    first.resolve(scopeOf())
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(1)
    expect(get).not.toHaveBeenCalled()
    expect(tiles(wrapper)).toBe(false)
  })

  it('revoking sync read hides the card and the Run links', async () => {
    const get = vi.fn().mockResolvedValue(withSync({ whole_account_accounts: 5, summary: summary() }))
    const { wrapper, auth } = await open({ codes: BOTH, get })
    expect(wrapper.find('[data-testid="overview-sync"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="change-run"]').exists()).toBe(true)
    auth.setPermissions([RESOURCE])
    await flushPromises()
    expect(wrapper.find('[data-testid="overview-sync"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="change-run"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="kpi-rounds"]').exists()).toBe(false)
    expect(tiles(wrapper)).toBe(true)
  })

  it('a pending scope shows a spinner and sends no request', async () => {
    const scope = pending<AssetsScopeSummary>()
    const { wrapper, get } = await open({ scope: vi.fn().mockReturnValue(scope.promise) })
    expect(wrapper.find('[data-testid="overview-scope-pending"]').exists()).toBe(true)
    expect(get).not.toHaveBeenCalled()
  })

  it('an identity swap with the same codes drops results', async () => {
    const first = pending<AssetsOverview>()
    const get = vi.fn().mockReturnValueOnce(first.promise).mockResolvedValue(overview({ accounts: { in_read_scope: 4 } }))
    const { wrapper, auth, scope } = await open({ get })
    expect(get).toHaveBeenCalledTimes(1)
    auth.setUser({ id: 2, username: 'other' } as MeUser)
    await flushPromises()
    expect(scope).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenCalledTimes(2)
    first.resolve(overview({ accounts: { in_read_scope: 99 } }))
    await flushPromises()
    expect(wrapper.get('[data-testid="kpi-accounts"]').text()).toContain('4')
    expect(text(wrapper)).not.toContain('99')
  })

  it('an identity swap clears shown tiles at once', async () => {
    const next = pending<AssetsScopeSummary>()
    const scope = vi.fn().mockResolvedValueOnce(scopeOf()).mockReturnValue(next.promise)
    const { wrapper, auth, get } = await open({ scope })
    expect(tiles(wrapper)).toBe(true)
    auth.setUser({ id: 2, username: 'other' } as MeUser)
    await flushPromises()
    expect(tiles(wrapper)).toBe(false)
    expect(get).toHaveBeenCalledTimes(1)
  })
})

describe('Overview links in a fresh tab with the real routes', () => {
  const emptyPage = (_params?: Record<string, unknown>) => Promise.resolve({ items: [], total: 0 })
  const contractMenus = () => menuContract.menus.map((menu, index) => ({
    id: index + 1, code: { '/assets/overview': 'assets.overview', '/assets/inventory': 'assets.inventory', '/assets/sync': 'assets.sync' }[menu.path] ?? menu.path,
    name: menu.path, path: menu.path, component: menu.component, icon: '', permission_code: menu.permission || undefined, sort_order: index, hidden: false,
  }))
  const tabStubs = {
    ...listStubs,
    'a-segmented': { props: ['value'], template: '<div data-testid="network-type" :data-value="value" />' },
    'a-spin': { template: '<div class="spin"><slot/></div>' },
    'a-empty': { props: ['description'], template: '<div class="empty">{{ description }}<slot/></div>' },
    'a-tooltip': { template: '<span><slot/></span>' },
  }

  // A fresh Pinia, router and workspace opened at href, like a new tab.
  async function openTab(href: string) {
    const codes = [RESOURCE, 'assets:account:read']
    const pinia = signedInPinia(codes)
    useAuthStore().setActiveTokens('access', 'refresh')
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    const meApi = {
      get: vi.fn().mockResolvedValue({ id: 1, username: 'reader' }),
      menus: vi.fn().mockResolvedValue(contractMenus()),
      permissions: vi.fn().mockResolvedValue(codes),
    } as unknown as MeApi
    installGuards(router, meApi)
    await router.push(href)
    await router.isReady()
    const api = {
      listVPCs: vi.fn(emptyPage), listStandaloneSubnets: vi.fn(emptyPage), listFirewalls: vi.fn(emptyPage),
      listInstances: vi.fn(emptyPage), listDatabases: vi.fn(emptyPage),
    }
    const accounts = vi.fn(emptyPage)
    const i18n = createI18n({ legacy: false, locale: 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
    const wrapper = mount(WorkspaceView, { attachTo: document.body, global: {
      plugins: [i18n, pinia, router],
      provide: {
        assetsScopeApi: { get: vi.fn().mockResolvedValue(scopeOf()) },
        assetsResourceApi: api,
        assetsAccountApi: { list: accounts },
        assetsSyncApi: { listRuns: vi.fn(emptyPage) },
      },
      directives: { permission: permissionDirective },
      components: { AButton: Button, AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination },
      stubs: tabStubs,
    } })
    mounted.push(wrapper)
    for (let i = 0; i < 5; i++) {
      await flushPromises()
      await new Promise(resolve => setTimeout(resolve, 0))
    }
    return { router, api, accounts }
  }

  it('opens the resolved cell href with the provider applied and the field consumed', async () => {
    const resolver = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    const target = resolver.resolve(familyListLink('instance', 'gcp')).href
    expect(target).toBe('/assets/inventory/compute?overview_provider=gcp')
    const { router, api, accounts } = await openTab(target)
    expect(api.listInstances.mock.calls[0]?.[0]).toEqual({ provider: 'gcp', page: 1, size: 20 })
    expect(accounts.mock.calls[0]?.[0]).toMatchObject({ provider: 'gcp' })
    expect(accounts.mock.calls.every(call => call[0]?.provider === 'gcp')).toBe(true)
    expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/compute')
  })

  it('keeps the one-shot field through a legacy redirect until the list consumes it', async () => {
    const { router, api } = await openTab('/assets/instances?overview_provider=aws&x=1#h')
    expect(api.listInstances.mock.calls[0]?.[0]).toEqual({ provider: 'aws', page: 1, size: 20 })
    expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/compute?x=1#h')
  })

  it('keeps the one-shot field through the network landing until the list consumes it', async () => {
    const { router, api } = await openTab('/assets/inventory/network?overview_provider=aws')
    expect(api.listVPCs.mock.calls[0]?.[0]).toEqual({ provider: 'aws', page: 1, size: 20 })
    expect(api.listVPCs).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/network/vpcs')
  })
})
