import { nextTick, reactive } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { TimelineParams } from '@/api/assets/history'
import type { AssetKey, ChangeItem, TimelineFamily, TimelineResponse, UnitCoverage } from '@/types/assets'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/date-time'
import { BizError } from '@/utils/http-error'
import AssetHistory from '../AssetHistory.vue'
import { listStubs, pending } from './resource-list-contract'

type Locale = 'en-US' | 'zh-CN'
// Each code is granted independently, so a test can drop sync read while
// resource read stays.
const RESOURCE = 'assets:resource:read'
const SYNC = 'assets:sync:read'
const permission = reactive({ codes: [RESOURCE, SYNC] as string[] })
vi.mock('@/hooks/usePermission', () => ({ usePermission: () => ({ has: (code: string) => permission.codes.includes(code) }) }))

const BASELINE = '2026-12-20T00:00:00.000000Z'

function item(id: number, extra: Partial<ChangeItem> = {}): ChangeItem {
  return {
    id, asset_key: 'aws:instance:1', provider: 'aws', family: 'instance', native_id: 'i-1', name: 'web-1',
    cloud_account_id: 7, cloud_account_name: 'account-seven', region: 'eu-west-1', kind: 'updated', evidence: 'sweep', source: 'sync',
    changed_fields: ['status'], before: { status: 'running' }, after: { status: 'stopped' }, projection_version: 1,
    // Newer IDs are observed later; every default row is after the baseline.
    observed_at: `2026-12-29T00:${String(id % 60).padStart(2, '0')}:00.000000Z`, previous_observed_at: null,
    asset_deleted_at: null, asset_deleted: false, sync: null, ...extra,
  }
}
function coverage(extra: Partial<UnitCoverage> = {}): UnitCoverage {
  return {
    unit: { resource_type: 'instance', location_type: 'region', location: 'eu-west-1' }, unit_known: true,
    baseline_at: BASELINE, baseline_run_id: 3, gap_open_since: null, previous_gap_ended_at: null, ...extra,
  }
}
function page(ids: number[], older: string | null, newer: string | null, extra: Partial<TimelineResponse> = {}): TimelineResponse {
  return {
    as_of: '2026-12-30T10:00:00.000000Z', asset: { asset_key: 'aws:instance:1', name: 'web-1', deleted: false },
    items: ids.map(id => item(id)), older_cursor: older, newer_cursor: newer,
    history: { schema_installed_on: '2026-12-01', recording_enabled: true, retention_days: 180, retention_horizon: '2026-07-03T10:00:00.000000Z' },
    earliest_retained_at: '2026-12-02T00:00:00.000000Z', coverage: coverage(), ...extra,
  }
}
const range = (from: number, to: number) => Array.from({ length: from - to + 1 }, (_, index) => from - index)
const PAGE_1 = range(45, 26)
const PAGE_2 = range(25, 6)

// Three server pages: the first page, the older page after it, and the newer
// step back to the first page, which has no newer cursor.
function pagedTimeline() {
  return vi.fn((_family: TimelineFamily, _key: unknown, params: TimelineParams = {}) => {
    if (!params.cursor) return Promise.resolve(page(PAGE_1, 'older-1', null))
    if (params.cursor === 'older-1' && params.direction === 'older') return Promise.resolve(page(PAGE_2, 'older-2', 'newer-2'))
    if (params.cursor === 'newer-2' && params.direction === 'newer') return Promise.resolve(page(PAGE_1, 'older-1', null))
    return Promise.reject(new Error(`unexpected ${JSON.stringify(params)}`))
  })
}

const stubs = {
  ...listStubs,
  'a-spin': { template: '<div><slot/></div>' },
  'a-button': { props: ['disabled'], template: '<button v-bind="$attrs" :disabled="disabled"><slot/></button>' },
  'a-empty': { props: ['description'], template: '<p data-testid="history-empty">{{ description }}</p>' },
}
const mounted: VueWrapper[] = []
function setup(props: { family: TimelineFamily; assetKey: AssetKey | number }, getTimeline = pagedTimeline(), locale: Locale = 'en-US') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const wrapper = mount(AssetHistory, { props, global: { plugins: [i18n], provide: { assetsHistoryApi: { getTimeline } }, stubs } })
  mounted.push(wrapper)
  return { wrapper, getTimeline }
}
const ids = (wrapper: VueWrapper) => wrapper.findAll('[data-row]').map(row => Number(row.attributes('data-row')))

// Every test starts signed in, as in the app.
beforeEach(() => { permission.codes = [RESOURCE, SYNC]; setActivePinia(createPinia()); useAuthStore().setUser({ id: 1 } as never) })
afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()) })

describe('asset history paging', () => {
  it('replaces the visible page on Older and Newer and never appends rows', async () => {
    const { wrapper, getTimeline } = setup({ family: 'instances', assetKey: 'aws:instance:1' })
    await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', {})
    expect(ids(wrapper)).toEqual(PAGE_1)
    expect(wrapper.get('[data-testid="history-newer"]').attributes('disabled')).toBeDefined()
    for (let round = 0; round < 3; round += 1) {
      await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
      expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', { cursor: 'older-1', direction: 'older' })
      expect(ids(wrapper)).toEqual(PAGE_2)
      await wrapper.get('[data-testid="history-newer"]').trigger('click'); await flushPromises()
      expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', { cursor: 'newer-2', direction: 'newer' })
      expect(ids(wrapper)).toEqual(PAGE_1)
    }
    expect(new Set(ids(wrapper)).size).toBe(ids(wrapper).length)
  })

  it('can step back from an empty cursor page that still carries a cursor', async () => {
    const getTimeline = vi.fn((_f: TimelineFamily, _k: unknown, params: TimelineParams = {}) => Promise.resolve(params.cursor
      ? page([], null, 'seek-back')
      : page(PAGE_1, 'older-1', null)))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    expect(wrapper.find('[data-testid="history-first"]').exists()).toBe(false)
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(ids(wrapper)).toEqual([])
    // The earlier page still exists: an empty seek makes no claim about the
    // whole history.
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe(enUS.assets.changes.empty.page)
    expect(wrapper.get('[data-testid="history-older"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="history-newer"]').attributes('disabled')).toBeUndefined()
  })

  it('returns to the first page from an empty seek with no cursors left', async () => {
    // Size 1 with only the exact cursor row left: both strict seeks are empty.
    const getTimeline = vi.fn((_f: TimelineFamily, _k: unknown, params: TimelineParams = {}) => Promise.resolve(params.cursor
      ? page([], null, null)
      : page(PAGE_1, 'older-1', null)))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe(enUS.assets.changes.empty.page)
    expect(wrapper.get('[data-testid="history-older"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="history-newer"]').attributes('disabled')).toBeDefined()
    const first = wrapper.get('[data-testid="history-first"]')
    expect(first.text()).toBe('First page')
    await first.trigger('click'); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', {})
    expect(ids(wrapper)).toEqual(PAGE_1)
    expect(wrapper.find('[data-testid="history-first"]').exists()).toBe(false)
  })

  it('keeps the visible page and shows the error when Older fails, and a retry pages on', async () => {
    const getTimeline = vi.fn()
      .mockResolvedValueOnce(page(PAGE_1, 'older-1', null))
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(page(PAGE_2, 'older-2', 'newer-2'))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe(enUS.network.error)
    expect(ids(wrapper)).toEqual(PAGE_1)
    expect(wrapper.get('[data-testid="history-older"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', { cursor: 'older-1', direction: 'older' })
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(ids(wrapper)).toEqual(PAGE_2)
  })

  it('keeps page two when First page fails and returns to page one on retry', async () => {
    const getTimeline = vi.fn()
      .mockResolvedValueOnce(page(PAGE_1, 'older-1', null))
      .mockResolvedValueOnce(page(PAGE_2, 'older-2', 'newer-2'))
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(page(PAGE_1, 'older-1', null))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    await wrapper.get('[data-testid="history-first"]').trigger('click'); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', {})
    expect(wrapper.get('[role="alert"]').text()).toBe(enUS.network.error)
    expect(ids(wrapper)).toEqual(PAGE_2)
    expect(wrapper.get('[data-testid="history-first"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="history-first"]').trigger('click'); await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(ids(wrapper)).toEqual(PAGE_1)
    expect(wrapper.find('[data-testid="history-first"]').exists()).toBe(false)
  })

  it('ignores a late response after the asset key changes', async () => {
    const old = pending<TimelineResponse>()
    const getTimeline = vi.fn()
      .mockReturnValueOnce(old.promise)
      .mockResolvedValueOnce(page([3, 2], null, null))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await wrapper.setProps({ assetKey: 'aws:instance:2' }); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:2', {})
    old.resolve(page([99], 'stale', null)); await flushPromises()
    expect(ids(wrapper)).toEqual([3, 2])
    expect(wrapper.get('[data-testid="history-older"]').attributes('disabled')).toBeDefined()
  })

  it('resets the page and cursors when the key, the family or the permissions change', async () => {
    const getTimeline = pagedTimeline()
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    const older = async () => { await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises(); expect(ids(wrapper)).toEqual(PAGE_2) }

    await older()
    await wrapper.setProps({ assetKey: 'aws:instance:9' }); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:9', {})
    expect(ids(wrapper)).toEqual(PAGE_1)

    await older()
    await wrapper.setProps({ family: 'databases', assetKey: 'aws:database:9' }); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('databases', 'aws:database:9', {})
    expect(ids(wrapper)).toEqual(PAGE_1)

    await older()
    const calls = getTimeline.mock.calls.length
    permission.codes = []; await flushPromises()
    expect(ids(wrapper)).toEqual([])
    expect(getTimeline).toHaveBeenCalledTimes(calls)
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(false)
    permission.codes = [RESOURCE, SYNC]; await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('databases', 'aws:database:9', {})
    expect(ids(wrapper)).toEqual(PAGE_1)
  })

  it('drops a response that resolves after the permission is revoked', async () => {
    const late = pending<TimelineResponse>()
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, vi.fn().mockReturnValue(late.promise))
    permission.codes = []; await flushPromises()
    late.resolve(page(PAGE_1, null, null)); await flushPromises()
    expect(ids(wrapper)).toEqual([])
  })
})

// A sync-only page: coverage plus a run link on every row.
function syncPage(ids: number[], older: string | null, newer: string | null): TimelineResponse {
  const response = page(ids, older, newer)
  response.items = ids.map(id => item(id, { sync: { trigger: 'cron', run_id: 900 + id, round_id: 800 } }))
  return response
}
// What the server answers once sync read is gone: no coverage, no sync refs.
function resourcePage(ids: number[]): TimelineResponse {
  return page(ids, 'older-r', null, { coverage: null })
}
const runLinks = (wrapper: VueWrapper) => wrapper.findAll('[data-column="run"] a').length
const coverageStart = (wrapper: VueWrapper) => wrapper.get('[data-testid="history-facts"]').text().includes('Coverage start')

describe('asset history after losing sync read', () => {
  it('clears sync-only data from page two at once and reloads page one', async () => {
    const getTimeline = vi.fn((_f: TimelineFamily, _k: unknown, params: TimelineParams = {}) => {
      if (!permission.codes.includes(SYNC)) return Promise.resolve(resourcePage(PAGE_1))
      return Promise.resolve(params.cursor ? syncPage(PAGE_2, 'older-2', 'newer-2') : syncPage(PAGE_1, 'older-1', null))
    })
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(ids(wrapper)).toEqual(PAGE_2)
    expect(runLinks(wrapper)).toBe(PAGE_2.length)
    expect(coverageStart(wrapper)).toBe(true)

    permission.codes = [RESOURCE]
    await nextTick()
    // Before any response: the old page, its cursors and coverage are gone.
    expect(ids(wrapper)).toEqual([])
    expect(runLinks(wrapper)).toBe(0)
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(false)
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', {})

    await flushPromises()
    expect(ids(wrapper)).toEqual(PAGE_1)
    expect(runLinks(wrapper)).toBe(0)
    expect(coverageStart(wrapper)).toBe(false)
    expect(wrapper.get('[data-testid="history-newer"]').attributes('disabled')).toBeDefined()
  })

  it('drops a pending response that carries coverage and run links', async () => {
    const late = pending<TimelineResponse>()
    const getTimeline = vi.fn().mockReturnValueOnce(late.promise).mockResolvedValueOnce(resourcePage([3, 2]))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    permission.codes = [RESOURCE]
    await flushPromises()
    expect(getTimeline).toHaveBeenCalledTimes(2)
    late.resolve(syncPage(PAGE_1, 'older-1', null)); await flushPromises()
    expect(ids(wrapper)).toEqual([3, 2])
    expect(runLinks(wrapper)).toBe(0)
    expect(coverageStart(wrapper)).toBe(false)
  })

  it('clears at once and sends nothing on sign-out', async () => {
    const getTimeline = pagedTimeline()
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    const calls = getTimeline.mock.calls.length
    // reset() clears the user before the codes: no request may slip between.
    useAuthStore().reset()
    await nextTick()
    expect(ids(wrapper)).toEqual([])
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(false)
    await flushPromises()
    expect(getTimeline).toHaveBeenCalledTimes(calls)
    expect(ids(wrapper)).toEqual([])
  })

  it('starts over when the signed-in user changes', async () => {
    const getTimeline = pagedTimeline()
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(ids(wrapper)).toEqual(PAGE_2)
    useAuthStore().setUser({ id: 2 } as never)
    await nextTick()
    expect(ids(wrapper)).toEqual([])
    await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', {})
    expect(ids(wrapper)).toEqual(PAGE_1)
  })
})

const empty = {
  'en-US': {
    since: (time: string) => `No recorded changes since ${time}`, noBaseline: 'Coverage not yet established for this unit', hidden: 'No coverage details visible',
    page: 'No recorded changes on this page; its entries may have been pruned since the previous page. Return to the first page to continue.', first: 'First page',
  },
  'zh-CN': {
    since: (time: string) => `自 ${time} 起没有已记录的变更`, noBaseline: '该同步单元尚未建立覆盖起点', hidden: '无可见的覆盖详情',
    page: '此页没有已记录的变更；自上一页以来其记录可能已被清理。请返回第一页继续查看。', first: '第一页',
  },
}
const caveat = {
  'en-US': 'Entries are at most complete between the later of the coverage start and the previous gap end, and the open gap start; earlier resets and gaps are not visible.',
  'zh-CN': '记录最多在覆盖起点与上一个缺口结束时间中较晚者，到未关闭缺口开始时间之间是完整的；更早的重置与缺口不可见。',
}

// A definitive answer (hidden and absent are one 40401; a function-code
// denial is 40302) while the browser's permissions stay unchanged.
describe.each([
  ['hidden or absent', 40401],
  ['permission denied', 40302],
] as const)('asset history paging after a definitive %s answer', (_name, code) => {
  const denied = () => Promise.reject(new BizError(code, 'not visible'))
  function sequence(step: 'older' | 'newer') {
    return vi.fn((_f: TimelineFamily, _k: unknown, params: TimelineParams = {}) => {
      if (!params.cursor) return Promise.resolve(syncPage(PAGE_1, 'older-1', null))
      if (step === 'older' || params.direction === 'newer') return denied()
      return Promise.resolve(syncPage(PAGE_2, 'older-2', 'newer-2'))
    })
  }
  async function assertCleared(wrapper: VueWrapper) {
    expect(wrapper.get('[role="alert"]').text()).toBe('not visible')
    expect(ids(wrapper)).toEqual([])
    expect(runLinks(wrapper)).toBe(0)
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(false)
    for (const testid of ['history-older', 'history-newer', 'history-first']) expect(wrapper.find(`[data-testid="${testid}"]`).exists()).toBe(false)
  }

  it.each(['older', 'newer'] as const)('clears the page, facts, run links and cursors when %s is refused', async (step) => {
    const getTimeline = sequence(step)
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline)
    await flushPromises()
    if (step === 'newer') {
      await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
      expect(ids(wrapper)).toEqual(PAGE_2)
    }
    expect(runLinks(wrapper)).toBeGreaterThan(0)
    await wrapper.get(`[data-testid="history-${step}"]`).trigger('click'); await flushPromises()
    expect(getTimeline).toHaveBeenLastCalledWith('instances', 'aws:instance:1', step === 'older'
      ? { cursor: 'older-1', direction: 'older' }
      : { cursor: 'newer-2', direction: 'newer' })
    await assertCleared(wrapper)
  })
})

describe.each(['en-US', 'zh-CN'] as const)('asset history states (%s)', locale => {
  async function render(response: TimelineResponse) {
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, vi.fn().mockResolvedValue(response), locale)
    await flushPromises()
    return wrapper
  }

  it('names the coverage start on an empty timeline with a baseline', async () => {
    const wrapper = await render(page([], null, null))
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe(empty[locale].since(formatDateTime(BASELINE, '—')))
    expect(wrapper.find('[data-testid="history-facts"]').exists()).toBe(true)
    expect(wrapper.text().toLowerCase()).not.toContain('no changes happened')
  })

  it('names only the page on an empty seek, with a first-page action', async () => {
    const getTimeline = vi.fn((_f: TimelineFamily, _k: unknown, params: TimelineParams = {}) => Promise.resolve(params.cursor
      ? page([], null, null)
      : page(PAGE_1, 'older-1', null)))
    const { wrapper } = setup({ family: 'instances', assetKey: 'aws:instance:1' }, getTimeline, locale)
    await flushPromises()
    await wrapper.get('[data-testid="history-older"]').trigger('click'); await flushPromises()
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe(empty[locale].page)
    expect(wrapper.text()).not.toContain(empty[locale].since(formatDateTime(BASELINE, '—')))
    expect(wrapper.get('[data-testid="history-first"]').text()).toBe(empty[locale].first)
  })

  it('says coverage is not established when the baseline is null', async () => {
    const wrapper = await render(page([], null, null, { coverage: coverage({ baseline_at: null, baseline_run_id: null }) }))
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe(empty[locale].noBaseline)
    expect(wrapper.text().toLowerCase()).not.toContain('no changes happened')
  })

  it('says no coverage details are visible when coverage is hidden', async () => {
    const wrapper = await render(page([], null, null, { coverage: null }))
    expect(wrapper.get('[data-testid="history-empty"]').text()).toBe(empty[locale].hidden)
    expect(wrapper.text().toLowerCase()).not.toContain('no changes happened')
  })

  it('renders the caveat next to rows older than the coverage start', async () => {
    const before = { ...page([2, 1], null, null) }
    before.items = [item(2), item(1, { observed_at: '2026-12-10T00:00:00.000000Z' })]
    const wrapper = await render(before)
    expect(wrapper.get('[data-testid="history-caveat"]').text()).toBe(caveat[locale])
    expect(wrapper.find('[data-testid="history-empty"]').exists()).toBe(false)
    expect(wrapper.get('[data-row="1"]').attributes('data-before-baseline')).toBe('true')
    expect(wrapper.get('[data-row="2"]').attributes('data-before-baseline')).toBeUndefined()
    // One copy on screen: next to the rows, not repeated in the facts panel.
    expect(wrapper.text().split(caveat[locale]).length - 1).toBe(1)
    expect(wrapper.get('[data-testid="history-facts"]').text()).not.toContain(caveat[locale])
  })

  it('orders rows against the coverage start to the microsecond', async () => {
    const at = '2026-12-20T00:00:00.123456Z'
    const response = page([3, 2, 1], null, null, { coverage: coverage({ baseline_at: at }) })
    response.items = [
      item(3, { observed_at: '2026-12-20T00:00:00.123457Z' }),
      item(2, { observed_at: at }),
      item(1, { observed_at: '2026-12-20T00:00:00.123455Z' }),
    ]
    const wrapper = await render(response)
    expect(wrapper.get('[data-row="1"]').attributes('data-before-baseline')).toBe('true')
    expect(wrapper.get('[data-row="2"]').attributes('data-before-baseline')).toBeUndefined()
    expect(wrapper.get('[data-row="3"]').attributes('data-before-baseline')).toBeUndefined()
    expect(wrapper.get('[data-testid="history-caveat"]').text()).toBe(caveat[locale])
  })

  it('shows no row caveat when every row is inside coverage', async () => {
    const wrapper = await render(page([2, 1], null, null))
    expect(wrapper.find('[data-testid="history-caveat"]').exists()).toBe(false)
    // The facts panel keeps the single copy.
    expect(wrapper.get('[data-testid="history-facts"]').text()).toContain(caveat[locale])
    expect(wrapper.text().split(caveat[locale]).length - 1).toBe(1)
  })

  it('renders rows with localized kind, change and paging labels', async () => {
    const wrapper = await render(page([1], null, null))
    const row = wrapper.get('[data-row="1"]')
    expect(row.get('[data-column="kind"]').text()).toBe(locale === 'en-US' ? 'Updated' : '已更新')
    expect(row.get('[data-column="change"]').text()).toBe(locale === 'en-US' ? 'Status: running → stopped' : '状态：running → stopped')
    expect(wrapper.get('[data-testid="history-newer"]').text()).toBe(locale === 'en-US' ? 'Newer' : '较新')
    expect(wrapper.get('[data-testid="history-older"]').text()).toBe(locale === 'en-US' ? 'Older' : '较早')
  })
})
