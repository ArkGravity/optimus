import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { ref } from 'vue'
import { createMemoryHistory, createRouter, RouterView, type Router } from 'vue-router'
import { createI18n } from 'vue-i18n'
import dayjs from 'dayjs'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Input, InputNumber, Select } from 'ant-design-vue'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { useAuthStore } from '@/stores/auth'
import type { ChangeListParams } from '@/api/assets/history'
import type { AssetsScopeSummary, ChangeItem, ChangeListResponse } from '@/types/assets'
import { assetsScopeKey } from '../../scope'
import { ListTable, listStubs, pending } from '../../components/__tests__/resource-list-contract'
import List from '../List.vue'

type Locale = 'en-US' | 'zh-CN'
const changesPath = '/assets/inventory/changes'
const AS_OF = '2026-12-30T10:00:00.123456Z'
const SINCE = '2026-12-23T10:00:00.123456Z'
const UNTIL = AS_OF
const frozen = { since: SINCE, until: UNTIL }

function item(id: number, extra: Partial<ChangeItem> = {}): ChangeItem {
  return {
    id, asset_key: `aws:instance:${id}` as ChangeItem['asset_key'], provider: 'aws', family: 'instance', native_id: `i-${id}`, name: `web-${id}`,
    cloud_account_id: 7, cloud_account_name: 'account-seven', region: 'eu-west-1', kind: 'updated', evidence: 'sweep', source: 'sync',
    changed_fields: ['status'], before: { status: 'running' }, after: { status: 'stopped' }, projection_version: 1,
    observed_at: '2026-12-30T09:00:00.000000Z', previous_observed_at: null, asset_deleted_at: null, asset_deleted: false,
    sync: { trigger: 'cron', run_id: 991, round_id: 990 }, ...extra,
  }
}
function response(params: ChangeListParams, extra: Partial<ChangeListResponse> = {}): ChangeListResponse {
  return {
    as_of: AS_OF, window: { since: params.since ?? SINCE, until: params.until ?? UNTIL }, items: [item(1)], older_cursor: null, newer_cursor: null,
    history: { schema_installed_on: '2026-12-30', recording_enabled: true, retention_days: 180, retention_horizon: '2026-07-03T10:00:00.123456Z' }, ...extra,
  }
}

const RangePicker = { name: 'RangePicker', props: { value: { type: Array, default: undefined } }, emits: ['change'], template: '<div data-testid="changes-range" />' }
const stubs = {
  ...listStubs,
  'a-alert': { props: ['message'], template: '<p role="alert">{{ message }}</p>' },
  'a-empty': { props: ['description'], template: '<p data-testid="changes-empty">{{ description }}</p>' },
  'a-range-picker': RangePicker,
}

const mounted: VueWrapper[] = []
beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

async function setup(options: {
  query?: Record<string, string>
  locale?: Locale
  families?: string[]
  permissions?: string[]
  listChanges?: ReturnType<typeof vi.fn>
  accountList?: ReturnType<typeof vi.fn>
  router?: Router
} = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setPermissions(options.permissions ?? ['assets:resource:read', 'assets:account:read'])
  const scope = ref<AssetsScopeSummary | null>({ has_read_grant: true, families: options.families ?? ['database', 'firewall', 'instance', 'network'], can_create_account: false })
  const listChanges = options.listChanges ?? vi.fn((params: ChangeListParams) => Promise.resolve(response(params)))
  const accountApi = { list: options.accountList ?? vi.fn().mockResolvedValue({ items: [{ id: 7, name: 'account-seven' }], total: 1 }) }
  const router = options.router ?? createRouter({ history: createMemoryHistory(), routes: [
    { path: changesPath, component: List },
    ...['instances', 'databases', 'vpcs', 'subnets', 'firewalls'].map(path => ({ path: `/assets/${path}/:id`, name: `assets.${path}.detail`, component: { template: '<div data-testid="detail" />' } })),
  ] })
  if (!options.router) {
    await router.push({ path: changesPath, query: options.query ?? {} })
    await router.isReady()
  }
  const i18n = createI18n({ legacy: false, locale: options.locale ?? 'en-US', fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  // The section renders through the router view, so leaving for a detail
  // unmounts it and Back mounts it again, as in the app.
  const wrapper = mount(RouterView, { attachTo: document.body, global: {
    plugins: [i18n, pinia, router],
    provide: { assetsHistoryApi: { listChanges }, assetsAccountApi: accountApi, [assetsScopeKey as symbol]: scope },
    components: { AInput: Input, ASelect: Select, AInputNumber: InputNumber, AButton: Button },
    stubs,
  } })
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, router, listChanges, accountApi, scope, auth }
}

function sent(listChanges: ReturnType<typeof vi.fn>) {
  return listChanges.mock.calls.map(call => call[0] as ChangeListParams)
}
function select(wrapper: VueWrapper, testid: string) {
  return wrapper.findAllComponents(Select).find(component => component.attributes('data-testid') === testid)!
}
function rows(wrapper: VueWrapper) {
  return wrapper.findAll('[data-row]').map(node => node.attributes('data-row'))
}

describe('changes list: frozen window', () => {
  it.each([
    ['no bounds', {}, frozen],
    ['only since', { since: '2026-12-24T00:00:00Z' }, { since: '2026-12-24T00:00:00.000000Z', until: UNTIL }],
    ['an offset until', { until: '2026-12-30T12:00:00.123456+02:00' }, { since: '2026-12-23T10:00:00.123456Z', until: '2026-12-30T10:00:00.123456Z' }],
  ])('replaces %s with the echoed window once', async (_name, query, echoed) => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: changesPath, component: List }] })
    await router.push({ path: changesPath, query: { ...query, kind: 'updated' } })
    await router.isReady()
    const replace = vi.spyOn(router, 'replace')
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { window: echoed })))
    await setup({ router, listChanges })
    for (let i = 0; i < 3; i++) await flushPromises()
    expect(replace).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.query).toEqual({ kind: 'updated', since: echoed.since, until: echoed.until })
    // The replaced URL is the answered window: no second request.
    expect(listChanges).toHaveBeenCalledTimes(1)
  })

  it('leaves a canonical URL alone', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: changesPath, component: List }] })
    await router.push({ path: changesPath, query: frozen })
    await router.isReady()
    const replace = vi.spyOn(router, 'replace')
    const { listChanges } = await setup({ router })
    expect(replace).not.toHaveBeenCalled()
    expect(sent(listChanges)).toEqual([{ ...frozen }])
  })

  it('reloads on Back when the normalization did not change the request', async () => {
    // A padded bound parses to the same request, so the replace answers
    // nothing new and must not suppress a later load of that request.
    const { router, listChanges } = await setup({ query: { since: ` ${SINCE}`, until: UNTIL } })
    expect(router.currentRoute.value.query).toEqual(frozen)
    expect(listChanges).toHaveBeenCalledTimes(1)
    await router.push({ path: changesPath, query: { ...frozen, provider: 'aws' } })
    await flushPromises()
    expect(listChanges).toHaveBeenCalledTimes(2)
    router.back()
    await flushPromises(); await flushPromises()
    expect(router.currentRoute.value.query).toEqual(frozen)
    expect(listChanges).toHaveBeenCalledTimes(3)
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen })
  })

  it('ignores a stale response that arrives during normalization', async () => {
    const first = pending<ChangeListResponse>()
    const listChanges = vi.fn().mockReturnValueOnce(first.promise)
      .mockImplementation((params: ChangeListParams) => Promise.resolve(response(params, { items: [item(2)] })))
    const { router, wrapper } = await setup({ listChanges })
    const replace = vi.spyOn(router, 'replace')
    await router.push({ path: changesPath, query: { provider: 'aws' } })
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ provider: 'aws', ...frozen })
    first.resolve(response({}, { window: { since: '2026-12-01T00:00:00.000000Z', until: '2026-12-02T00:00:00.000000Z' }, items: [item(1)] }))
    await flushPromises()
    expect(replace).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.query).toEqual({ provider: 'aws', ...frozen })
    expect(rows(wrapper)).toEqual(['2'])
    expect(listChanges).toHaveBeenCalledTimes(2)
  })
})

describe('changes list: history and reload', () => {
  it('restores the window and cursor after Older, a detail and Back, and Forward works', async () => {
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { older_cursor: params.cursor ? 'C3' : 'C2', newer_cursor: params.cursor ? 'N1' : null })))
    const { wrapper, router } = await setup({ query: frozen, listChanges })
    await wrapper.get('[data-testid="changes-older"]').trigger('click')
    await flushPromises()
    const paged = { ...frozen, cursor: 'C2', direction: 'older' }
    expect(router.currentRoute.value.query).toEqual(paged)
    expect(sent(listChanges).at(-1)).toEqual(paged)
    await router.push({ name: 'assets.instances.detail', params: { id: 'aws:instance:1' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="detail"]').exists()).toBe(true)
    router.back()
    await flushPromises(); await flushPromises()
    expect(router.currentRoute.value.query).toEqual(paged)
    expect(sent(listChanges).at(-1)).toEqual(paged)
    router.forward()
    await flushPromises(); await flushPromises()
    expect(router.currentRoute.value.path).toBe('/assets/instances/aws:instance:1')
  })

  it('requests the same absolute bounds on reload after time advances', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-30T10:00:00Z'))
    const first = await setup({})
    const bounds = first.router.currentRoute.value.query
    expect(bounds).toEqual(frozen)
    vi.setSystemTime(new Date('2027-01-02T10:00:00Z'))
    const reloaded = await setup({ query: bounds as Record<string, string> })
    expect(sent(reloaded.listChanges)).toEqual([{ ...frozen }])
    expect(reloaded.router.currentRoute.value.query).toEqual(frozen)
  })
})

describe('changes list: window and filters', () => {
  it('rejects a custom range longer than 31 days without a request', async () => {
    const { wrapper, router, listChanges } = await setup({ query: frozen })
    wrapper.getComponent(RangePicker).vm.$emit('change', [dayjs('2026-11-01T00:00:00Z'), dayjs('2026-12-30T00:00:00Z')])
    await flushPromises()
    expect(wrapper.get('[data-testid="changes-range-error"]').text()).toBe('The range cannot exceed 31 days')
    expect(listChanges).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.query).toEqual(frozen)
    wrapper.getComponent(RangePicker).vm.$emit('change', [dayjs('2026-12-01T00:00:00Z'), dayjs('2026-12-31T00:00:00Z')])
    await flushPromises()
    expect(wrapper.find('[data-testid="changes-range-error"]').exists()).toBe(false)
    expect(sent(listChanges).at(-1)).toEqual({ since: '2026-12-01T00:00:00.000Z', until: '2026-12-31T00:00:00.000Z' })
  })

  it('rejects a long custom range in zh-CN too', async () => {
    const { wrapper } = await setup({ query: frozen, locale: 'zh-CN' })
    wrapper.getComponent(RangePicker).vm.$emit('change', [dayjs('2026-11-01T00:00:00Z'), dayjs('2026-12-30T00:00:00Z')])
    await flushPromises()
    expect(wrapper.get('[data-testid="changes-range-error"]').text()).toBe('时间范围不能超过 31 天')
  })

  it('applies a preset from the server clock and drops the cursor', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-30T10:00:00.123Z'))
    const { wrapper, router } = await setup({ query: { ...frozen, cursor: 'C2', direction: 'older' } })
    await wrapper.get('[data-testid="changes-window-24h"]').trigger('click')
    await flushPromises()
    const query = router.currentRoute.value.query
    expect(query.cursor).toBeUndefined()
    expect(query.direction).toBeUndefined()
    expect(Date.parse(query.until as string) - Date.parse(query.since as string)).toBe(24 * 3_600_000)
    expect(Math.abs(Date.parse(query.until as string) - Date.parse(AS_OF))).toBeLessThan(1000)
  })

  const shown = (wrapper: VueWrapper) => (wrapper.getComponent(RangePicker).props('value') as dayjs.Dayjs[] | undefined)?.map(value => value.toISOString())

  it('shows the actual bounds of a historical custom range of exactly one day', async () => {
    const { wrapper, router, listChanges } = await setup({ query: frozen })
    expect(shown(wrapper)).toEqual(['2026-12-23T10:00:00.123Z', '2026-12-30T10:00:00.123Z'])
    wrapper.getComponent(RangePicker).vm.$emit('change', [dayjs('2026-11-01T00:00:00Z'), dayjs('2026-11-02T00:00:00Z')])
    await flushPromises()
    const bounds = { since: '2026-11-01T00:00:00.000Z', until: '2026-11-02T00:00:00.000Z' }
    expect(router.currentRoute.value.query).toEqual(bounds)
    expect(sent(listChanges).at(-1)).toEqual(bounds)
    // The control shows that day, not a "Last 24 hours" label.
    expect(shown(wrapper)).toEqual([bounds.since, bounds.until])
    expect(wrapper.text()).not.toContain('Custom range')
  })

  it('keeps showing and requesting the bookmarked bounds of an aged bookmark', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2027-01-05T10:00:00Z'))
    const { wrapper, listChanges } = await setup({ query: frozen })
    expect(sent(listChanges)).toEqual([{ ...frozen }])
    expect(shown(wrapper)).toEqual(['2026-12-23T10:00:00.123Z', '2026-12-30T10:00:00.123Z'])
  })

  it('reapplies the same preset against the estimated server clock and drops the cursor', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-30T10:00:00.123Z'))
    const { wrapper, router, listChanges } = await setup({ query: frozen })
    await wrapper.get('[data-testid="changes-window-24h"]').trigger('click')
    await flushPromises()
    const first = { ...router.currentRoute.value.query }
    expect(Date.parse(first.until as string) - Date.parse(first.since as string)).toBe(24 * 3_600_000)
    await router.push({ path: changesPath, query: { ...first, cursor: 'C2', direction: 'older' } })
    await flushPromises()
    // An hour later the same preset counts back from the new server time.
    vi.setSystemTime(new Date('2026-12-30T11:00:00.123Z'))
    const calls = listChanges.mock.calls.length
    await wrapper.get('[data-testid="changes-window-24h"]').trigger('click')
    await flushPromises()
    const again = router.currentRoute.value.query
    expect(again.cursor).toBeUndefined()
    expect(again.direction).toBeUndefined()
    expect(Date.parse(again.until as string) - Date.parse(first.until as string)).toBe(3_600_000)
    expect(Date.parse(again.until as string) - Date.parse(again.since as string)).toBe(24 * 3_600_000)
    expect(listChanges.mock.calls.length).toBe(calls + 1)
    expect(sent(listChanges).at(-1)).toEqual({ since: again.since, until: again.until })
    expect(shown(wrapper)).toEqual([new Date(again.since as string).toISOString(), new Date(again.until as string).toISOString()])
  })

  it.each([
    ['en-US', 'The end must be after the start'],
    ['zh-CN', '结束时间必须晚于开始时间'],
  ] as const)('refuses a nonpositive custom span with feedback in %s', async (locale, text) => {
    const { wrapper, router, listChanges } = await setup({ query: frozen, locale })
    wrapper.getComponent(RangePicker).vm.$emit('change', [dayjs('2026-12-01T00:00:00Z'), dayjs('2026-12-01T00:00:00Z')])
    await flushPromises()
    expect(wrapper.get('[data-testid="changes-range-error"]').text()).toBe(text)
    expect(listChanges).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.query).toEqual(frozen)
  })

  it('pushes the returned cursors for Older and Newer and a filter change drops both', async () => {
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { older_cursor: 'OLD', newer_cursor: 'NEW' })))
    const { wrapper, router } = await setup({ query: { ...frozen, cursor: 'MID', direction: 'older' }, listChanges })
    const push = vi.spyOn(router, 'push')
    const replace = vi.spyOn(router, 'replace')
    await wrapper.get('[data-testid="changes-newer"]').trigger('click')
    await flushPromises()
    expect(push).toHaveBeenLastCalledWith({ path: changesPath, query: { ...frozen, cursor: 'NEW', direction: 'newer' } })
    await wrapper.get('[data-testid="changes-older"]').trigger('click')
    await flushPromises()
    expect(push).toHaveBeenLastCalledWith({ path: changesPath, query: { ...frozen, cursor: 'OLD', direction: 'older' } })
    expect(replace).not.toHaveBeenCalled()
    push.mockClear()
    select(wrapper, 'changes-provider').vm.$emit('change', 'gcp')
    await flushPromises()
    // Filters replace the entry; only paging pushes.
    expect(replace).toHaveBeenLastCalledWith({ path: changesPath, query: { ...frozen, provider: 'gcp' } })
    expect(push).not.toHaveBeenCalled()
    expect(router.currentRoute.value.query).toEqual({ ...frozen, provider: 'gcp' })
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen, provider: 'gcp' })
    // Size is a filter for paging purposes.
    await router.push({ path: changesPath, query: { ...frozen, provider: 'gcp', cursor: 'X', direction: 'newer' } })
    await flushPromises()
    push.mockClear()
    replace.mockClear()
    select(wrapper, 'changes-size').vm.$emit('change', 100)
    await flushPromises()
    expect(replace).toHaveBeenLastCalledWith({ path: changesPath, query: { ...frozen, provider: 'gcp', size: '100' } })
    expect(push).not.toHaveBeenCalled()
    expect(router.currentRoute.value.query).toEqual({ ...frozen, provider: 'gcp', size: '100' })
  })

  // A cursor page answers only for itself: retention may have pruned what it
  // continued from while earlier pages still hold rows.
  function staleSeek(reverse: string | null) {
    return vi.fn((params: ChangeListParams) => Promise.resolve(params.cursor
      ? response(params, { items: [], older_cursor: null, newer_cursor: reverse })
      : response(params, { items: [item(1)], older_cursor: 'C2' })))
  }
  it.each([
    ['without a reverse cursor', null],
    ['with a reverse cursor', 'BACK'],
  ])('recovers from a stale bookmarked cursor page %s through the first page', async (_name, reverse) => {
    const listChanges = staleSeek(reverse)
    const { wrapper, router } = await setup({ query: { ...frozen, provider: 'aws', cursor: 'STALE', direction: 'older' }, listChanges })
    expect(wrapper.get('[data-testid="changes-empty"]').text()).toBe(enUS.assets.changes.empty.page)
    expect(wrapper.get('[data-testid="changes-older"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="changes-newer"]').attributes('disabled') === undefined).toBe(reverse !== null)
    const first = wrapper.get('[data-testid="changes-first"]')
    expect(first.text().replace(/\s/g, '')).toBe('Firstpage')
    await first.trigger('click')
    await flushPromises()
    // Filters and the frozen bounds stay; only the cursor fields go.
    expect(router.currentRoute.value.query).toEqual({ ...frozen, provider: 'aws' })
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen, provider: 'aws' })
    expect(rows(wrapper)).toEqual(['1'])
    expect(wrapper.find('[data-testid="changes-first"]').exists()).toBe(false)
  })

  it('disables paging without cursors', async () => {
    const { wrapper } = await setup({ query: frozen })
    expect(wrapper.get('[data-testid="changes-older"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="changes-newer"]').attributes('disabled')).toBeDefined()
  })

  it('ignores a late response after a filter change', async () => {
    const old = pending<ChangeListResponse>()
    const listChanges = vi.fn().mockReturnValueOnce(old.promise)
      .mockImplementation((params: ChangeListParams) => Promise.resolve(response(params, { items: [item(2)] })))
    const { wrapper, router } = await setup({ query: frozen, listChanges })
    await router.push({ path: changesPath, query: { ...frozen, family: 'instance' } })
    await flushPromises()
    old.resolve(response(frozen, { items: [item(1)] }))
    await flushPromises()
    expect(rows(wrapper)).toEqual(['2'])
  })

  it('offers families from the scope summary and never account_deleted', async () => {
    const { wrapper, router } = await setup({ query: frozen, families: ['network'] })
    const values = (testid: string) => (select(wrapper, testid).props('options') as Array<{ value: string }>).map(option => option.value)
    expect(values('changes-family')).toEqual(['vpc', 'subnet'])
    expect(values('changes-kind')).toEqual(['first_seen', 'updated', 'missing_sweep', 'reappeared', 'scope_removed'])
    expect(values('changes-source')).toEqual(['sync', 'scope_change'])
    expect(select(wrapper, 'changes-field').props('disabled')).toBe(true)
    await router.push({ path: changesPath, query: { ...frozen, family: 'instance' } })
    await flushPromises()
    expect(select(wrapper, 'changes-field').props('disabled')).toBe(false)
    expect(values('changes-field')).toEqual(['addresses', 'status'])
    select(wrapper, 'changes-field').vm.$emit('change', 'status')
    await flushPromises()
    expect(router.currentRoute.value.query.field).toBe('status')
    select(wrapper, 'changes-family').vm.$emit('change', 'database')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ ...frozen, family: 'database' })
    select(wrapper, 'changes-kind').vm.$emit('change', ['updated', 'first_seen'])
    await flushPromises()
    expect(router.currentRoute.value.query.kind).toBe('first_seen,updated')
    select(wrapper, 'changes-kind').vm.$emit('change', [])
    await flushPromises()
    expect(router.currentRoute.value.query.kind).toBeUndefined()
  })

  // The typed ID is raw text, validated before it is committed on Enter or
  // blur; nothing coerces it into another account.
  const accountInput = (wrapper: VueWrapper) => wrapper.get<HTMLInputElement>('[data-testid="changes-account-id"] input, input[data-testid="changes-account-id"]')
  async function typeAccount(wrapper: VueWrapper, text: string, commit: 'blur' | 'enter' = 'blur') {
    const input = accountInput(wrapper)
    await input.setValue(text)
    if (commit === 'blur') await input.trigger('blur')
    else await input.trigger('keydown', { key: 'Enter', keyCode: 13 })
    await flushPromises()
  }

  it('gives a resource-only reader the account ID input and no accounts request', async () => {
    const { wrapper, router, accountApi, listChanges } = await setup({ query: frozen, permissions: ['assets:resource:read'] })
    expect(wrapper.find('[data-testid="changes-account"]').exists()).toBe(false)
    expect(accountApi.list).not.toHaveBeenCalled()
    expect(accountInput(wrapper).attributes('inputmode')).toBe('numeric')
    await typeAccount(wrapper, '7', 'enter')
    expect(router.currentRoute.value.query.account_id).toBe('7')
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen, account_id: '7' })
    expect(accountApi.list).not.toHaveBeenCalled()
  })

  it.each(['1000000000000000', '9223372036854775807'])('keeps the typed account ID %s from input to URL, request and reload', async (id) => {
    const { wrapper, router, listChanges } = await setup({ query: frozen, permissions: ['assets:resource:read'] })
    await typeAccount(wrapper, id)
    expect(router.currentRoute.value.query.account_id).toBe(id)
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen, account_id: id })
    expect(accountInput(wrapper).element.value).toBe(id)
    const reloaded = await setup({ query: router.currentRoute.value.query as Record<string, string>, permissions: ['assets:resource:read'] })
    expect(sent(reloaded.listChanges)).toEqual([{ ...frozen, account_id: id }])
    expect(accountInput(reloaded.wrapper).element.value).toBe(id)
  })

  describe.each([
    ['en-US', 'Enter an account ID from 1 to 9223372036854775807'],
    ['zh-CN', '请输入 1 到 9223372036854775807 之间的云账号 ID'],
  ] as const)('account ID refusal in %s', (locale, text) => {
    it.each(['0', '-2', '7.6', '9223372036854775808', 'abc'])('refuses %s visibly and leaves the filter unchanged', async (raw) => {
      const { wrapper, router, listChanges } = await setup({ query: { ...frozen, account_id: '7' }, permissions: ['assets:resource:read'], locale })
      await typeAccount(wrapper, raw)
      expect(wrapper.get('[data-testid="changes-account-error"]').text()).toBe(text)
      expect(router.currentRoute.value.query.account_id).toBe('7')
      expect(listChanges).toHaveBeenCalledTimes(1)
      // The draft stays as typed; nothing was coerced.
      expect(accountInput(wrapper).element.value).toBe(raw)
      // Clearing the input removes the filter and the error.
      await typeAccount(wrapper, '')
      expect(wrapper.find('[data-testid="changes-account-error"]').exists()).toBe(false)
      expect(router.currentRoute.value.query.account_id).toBeUndefined()
    })
  })

  it('offers the account selector to account readers with exact string IDs', async () => {
    const { wrapper, router, accountApi, listChanges } = await setup({ query: frozen })
    expect(wrapper.find('[data-testid="changes-account-id"]').exists()).toBe(false)
    expect(accountApi.list).toHaveBeenCalled()
    expect((select(wrapper, 'changes-account').props('options') as Array<{ value: unknown }>).map(option => option.value)).toEqual(['7'])
    select(wrapper, 'changes-account').vm.$emit('change', '7')
    await flushPromises()
    expect(router.currentRoute.value.query.account_id).toBe('7')
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen, account_id: '7' })
  })

  it('never accepts an already-rounded numeric account from the selector', async () => {
    const { wrapper, router, listChanges } = await setup({ query: frozen })
    select(wrapper, 'changes-account').vm.$emit('change', 9223372036854775807)
    await flushPromises()
    expect(wrapper.find('[data-testid="changes-account-error"]').exists()).toBe(true)
    expect(router.currentRoute.value.query.account_id).toBeUndefined()
    expect(listChanges).toHaveBeenCalledTimes(1)
  })

  it('shows and requests a bookmarked MaxInt64 account verbatim for an account reader', async () => {
    const id = '9223372036854775807'
    const { wrapper, listChanges } = await setup({ query: { ...frozen, account_id: id } })
    expect(sent(listChanges)).toEqual([{ ...frozen, account_id: id }])
    expect(select(wrapper, 'changes-account').props('value')).toBe(id)
    expect(wrapper.get('[data-testid="changes-account"]').text()).toContain(id)
    expect(wrapper.get('[data-testid="changes-account"]').text()).not.toContain('9223372036854776000')
  })

  it('applies the region on Enter and omits it when cleared', async () => {
    const { wrapper, router, listChanges } = await setup({ query: frozen })
    const input = wrapper.get<HTMLInputElement>('[data-testid="changes-region"] input, input[data-testid="changes-region"]')
    await input.setValue('eu-west-1')
    await input.trigger('keydown', { key: 'Enter', keyCode: 13 })
    await flushPromises()
    expect(router.currentRoute.value.query.region).toBe('eu-west-1')
    await input.setValue('')
    await input.trigger('keydown', { key: 'Enter', keyCode: 13 })
    await flushPromises()
    expect(router.currentRoute.value.query.region).toBeUndefined()
    expect(sent(listChanges).at(-1)).toEqual({ ...frozen })
  })
})

describe.each(['en-US', 'zh-CN'] as const)('changes list rendering (%s)', (locale) => {
  const copy = {
    'en-US': {
      columns: ['Observed at', 'Kind', 'Asset', 'Family', 'Provider', 'Account', 'Region', 'Change', 'Evidence / Source', 'Run'],
      disabled: 'Recording is disabled', deleted: 'Deleted', empty: 'No recorded changes match these filters in this window',
      page: 'No recorded changes on this page; its entries may have been pruned since the previous page. Return to the first page to continue.',
      kind: 'Updated', family: 'Instance', evidence: 'Sweep / Sync', change: 'Status: running → stopped', older: 'Older', newer: 'Newer',
    },
    'zh-CN': {
      columns: ['观测时间', '类型', '资产', '资源类别', '云厂商', '云账号', '区域', '变更内容', '依据 / 来源', '同步运行'],
      disabled: '变更记录已停用', deleted: '已删除', empty: '此时间范围内没有符合筛选条件的已记录变更',
      page: '此页没有已记录的变更；自上一页以来其记录可能已被清理。请返回第一页继续查看。',
      kind: zhCN.assets.changes.kind.updated, family: '实例', evidence: `${zhCN.assets.changes.evidence.sweep} / ${zhCN.assets.changes.source.sync}`,
      change: `${zhCN.assets.changes.field.status}：running → stopped`, older: '较早', newer: '较新',
    },
  }[locale]

  it('renders the column labels, the row cells and the paging labels', async () => {
    const { wrapper } = await setup({ query: frozen, locale })
    expect((wrapper.getComponent(ListTable).props('columns') as unknown as Array<{ title: string }>).map(column => column.title)).toEqual(copy.columns)
    const cell = (key: string) => wrapper.get(`[data-row="1"] [data-column="${key}"]`).text()
    expect(cell('kind')).toBe(copy.kind)
    expect(cell('family')).toBe(copy.family)
    expect(cell('provider')).toBe('AWS')
    expect(cell('account')).toBe('account-seven')
    expect(cell('evidence_source')).toBe(copy.evidence)
    expect(cell('change')).toBe(copy.change)
    // Ant buttons space out two-character CJK labels.
    expect(wrapper.get('[data-testid="changes-older"]').text().replace(/\s/g, '')).toBe(copy.older)
    expect(wrapper.get('[data-testid="changes-newer"]').text().replace(/\s/g, '')).toBe(copy.newer)
  })

  it('shows the recording-disabled fact once, in the facts panel', async () => {
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { history: { schema_installed_on: null, recording_enabled: false, retention_days: 0, retention_horizon: null } })))
    const { wrapper } = await setup({ query: frozen, locale, listChanges })
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="history-facts"]').text()).toContain(copy.disabled)
    expect(wrapper.text().split(copy.disabled).length - 1).toBe(1)
  })

  it('marks deleted assets, still links them with the return path, and links runs only with sync', async () => {
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { items: [
      item(1, { asset_deleted: true, asset_deleted_at: '2026-12-29T00:00:00.000000Z' }),
      item(2, { family: 'subnet', asset_key: 'gcp:subnet:2' as ChangeItem['asset_key'], provider: 'gcp', kind: 'scope_removed', evidence: 'local_scope', source: 'scope_change', sync: null, region: '' }),
    ] })))
    const { wrapper, router } = await setup({ query: { ...frozen, kind: 'updated,scope_removed' }, locale, listChanges })
    const fullPath = router.currentRoute.value.fullPath
    const asset1 = wrapper.get('[data-row="1"] [data-column="asset"]')
    expect(asset1.text()).toContain(copy.deleted)
    expect(JSON.parse(asset1.get('a').attributes('data-to')!)).toEqual({ name: 'assets.instances.detail', params: { id: 'aws:instance:1' }, state: { assetsSearchFrom: fullPath } })
    const asset2 = wrapper.get('[data-row="2"] [data-column="asset"]')
    expect(asset2.text()).not.toContain(copy.deleted)
    expect(JSON.parse(asset2.get('a').attributes('data-to')!).name).toBe('assets.subnets.detail')
    expect(JSON.parse(wrapper.get('[data-row="1"] [data-column="run"] a').attributes('data-to')!)).toBe('/assets/sync/runs?round_id=990&focus_run=991')
    expect(wrapper.find('[data-row="2"] [data-column="run"] a').exists()).toBe(false)
  })

  it('shows the empty-list text', async () => {
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { items: [] })))
    const { wrapper } = await setup({ query: frozen, locale, listChanges })
    expect(wrapper.get('[data-testid="changes-empty"]').text()).toBe(copy.empty)
    expect(wrapper.find('[data-testid="changes-first"]').exists()).toBe(false)
  })

  it('names only the page on an empty seek', async () => {
    const listChanges = vi.fn((params: ChangeListParams) => Promise.resolve(response(params, { items: [] })))
    const { wrapper } = await setup({ query: { ...frozen, cursor: 'STALE', direction: 'newer' }, locale, listChanges })
    expect(wrapper.get('[data-testid="changes-empty"]').text()).toBe(copy.page)
    expect(wrapper.text()).not.toContain(copy.empty)
  })
})
