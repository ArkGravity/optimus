import type { Component } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import { createI18n } from 'vue-i18n'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { useAuthStore } from '@/stores/auth'
import type { HealthItem, PlanningItem, SyncRoundDetail, SyncRunSummary } from '@/types/assets'
import { BizError, bizErrorText } from '@/utils/http-error'
import { listStubs } from '../../components/__tests__/resource-list-contract'
import Health from '../../sync-runs/Health.vue'
import Runs from '../../sync-runs/Runs.vue'
import RoundDrawer from '../RoundDrawer.vue'

// A stored 43101 is a superseded attempt; only the live manual-trigger
// refusal reads as "sync already in progress". Real locale texts, both locales.
type Locale = 'en-US' | 'zh-CN'
const texts: Record<Locale, { history: string; busy: string }> = {
  'en-US': { history: 'Sync attempt rejected because it was stale or its order was unclear', busy: 'Sync already in progress for this account' },
  'zh-CN': { history: '同步顺序无法确定或本次尝试已过时', busy: '该账号已有同步任务进行中' },
}
const locales: Locale[] = ['en-US', 'zh-CN']

function makeI18n(locale: Locale) {
  return createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
}

const tooltip = { props: ['title'], template: '<span class="tooltip" :data-title="title"><slot/></span>' }
const mounted: VueWrapper[] = []
beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

async function mountWith(component: Component, locale: Locale, path: string, query: Record<string, string>, provide: Record<string, unknown>, extra: { props?: Record<string, unknown>; stubs?: Record<string, unknown> } = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(['assets:sync:read', 'assets:resource:read'])
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path, component: { template: '<div />' } }, { path: '/assets/sync/runs', component: { template: '<div />' } }] })
  await router.push({ path, query })
  await router.isReady()
  const wrapper = mount(component, { attachTo: document.body, props: extra.props, global: {
    plugins: [pinia, router, makeI18n(locale)],
    provide: { assetsAccountApi: { list: vi.fn().mockResolvedValue({ items: [], total: 0 }) }, ...provide },
    components: { AInput: Input, AInputNumber: InputNumber, ASelect: Select, APagination: Pagination, AButton: Button },
    stubs: { ...listStubs, 'a-tooltip': tooltip, 'a-date-picker': true, ...extra.stubs },
  } })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

const run: SyncRunSummary = {
  id: 42, provider: 'gcp', cloud_account_id: 9, location_type: 'zone', location: 'europe-west4-a', scope_revision: 3, region: 'europe-west4',
  resource_type: 'instance', started_at: '2026-12-24T10:00:00Z', finished_at: '2026-12-24T10:00:01Z', status: 'failed', state: 'failed',
  parent_run_id: 41, items_seen: 0, items_softdeleted: 0, error: 'a newer sync of this unit already committed', error_code: 43101, trigger: 'cron',
}
const healthUnit: HealthItem = {
  cloud_account_id: 7, cloud_account_name: 'account-seven', provider: 'gcp', scope_revision: 3,
  resource_type: 'instance', location_type: 'zone', location: 'europe-west4-a', region: 'europe-west4', state: 'failed',
  last_attempt: { run_id: 11, started_at: '2026-12-24T10:00:00Z', finished_at: '2026-12-24T10:00:02Z', status: 'failed', error_code: 43101 },
  last_success: null,
}
const failedPlanning: PlanningItem = {
  cloud_account_id: 7, cloud_account_name: 'account-seven', provider: 'gcp', scope_revision: 3, run_id: 10,
  started_at: '2026-12-24T09:59:00Z', finished_at: '2026-12-24T09:59:01Z', status: 'failed', state: 'failed', error_code: 43101,
}
const roundDetail: SyncRoundDetail = {
  round_id: 7, cloud_account_id: 9, cloud_account_name: 'account-nine', provider: 'gcp', scope_revision: 3, current_revision: 3,
  trigger: 'cron', started_at: '2026-12-24T10:00:00Z', finished_at: '2026-12-24T10:05:00Z',
  planning: { status: 'failed', finished_at: '2026-12-24T10:00:01Z', error_code: 43101 },
  state: 'planning_failed', close_reason: 'planning_failed', planned: 1, succeeded: 0, empty: 0, failed: 1, running: 0, interrupted: 0, pending: 0, omitted: 0,
  coverage: 0, as_of: '2026-12-24T11:00:00Z', unplanned_runs: [],
  units: [{ identity: 'instance/zone/europe-west4-a', region: 'europe-west4', zone: 'europe-west4-a', state: 'failed', run_id: 71, started_at: '2026-12-24T10:00:02Z', finished_at: '2026-12-24T10:00:04Z', items_seen: null, error_code: 43101 }],
}
const drawerStubs = {
  'a-drawer': { props: ['open'], template: '<div v-if="open"><slot name="extra" /><slot /></div>' },
  'a-spin': { template: '<div><slot /></div>' },
  'a-descriptions': { template: '<dl><slot /></dl>' },
  'a-descriptions-item': { template: '<div><slot /></div>' },
}

describe.each(locales)('stored 43101 reads as superseded history (%s)', locale => {
  const { history, busy } = texts[locale]

  it('runs list tooltip', async () => {
    const wrapper = await mountWith(Runs, locale, '/assets/sync/runs', {}, { assetsSyncApi: { listRuns: vi.fn().mockResolvedValue({ items: [run], total: 1 }) } })
    expect(wrapper.get('.tooltip').attributes('data-title')).toBe(history)
    expect(wrapper.html()).not.toContain(busy)
  })

  it('health last-attempt tooltip and planning banner', async () => {
    const getSyncHealth = vi.fn().mockResolvedValue({ items: [healthUnit], total: 1, planning: [failedPlanning] })
    const wrapper = await mountWith(Health, locale, '/assets/sync/runs', { view: 'health' }, { assetsSyncApi: { getSyncHealth, listRuns: vi.fn() } }, {
      stubs: { 'a-alert': { props: ['message'], template: '<p>{{ message }}</p>' } },
    })
    expect(wrapper.get('.tooltip').attributes('data-title')).toBe(history)
    expect(wrapper.get('[data-testid="planning-banner"]').text()).toContain(history)
    expect(wrapper.html()).not.toContain(busy)
  })

  it('round drawer planning and unit tooltips', async () => {
    const getRound = vi.fn().mockResolvedValue(roundDetail)
    const wrapper = await mountWith(RoundDrawer, locale, '/assets/sync/rounds', {}, { assetsSyncApi: { getRound } }, { props: { roundId: 7 }, stubs: drawerStubs })
    const titles = wrapper.findAll('.tooltip').map(node => node.attributes('data-title'))
    expect(titles).toEqual([history, history])
    expect(wrapper.html()).not.toContain(busy)
  })

  it('keeps the busy meaning for a manual trigger refusal', () => {
    const i18n = makeI18n(locale)
    const { t, te } = i18n.global
    const refusal = new BizError(43101, 'asset sync already running', 'assets.sync.busy')
    expect(bizErrorText(refusal, key => t(key), key => te(key))).toBe(busy)
  })
})

// An omitted unit's note sits next to its "Not run" state: it names the cause
// without repeating the state or the round's "Stopped" wording.
describe('omitted unit notes', () => {
  const reasons = ['completed', 'stopped_identity', 'stopped_deadline', 'stopped_canceled', 'stopped_error', 'planning_failed', 'skipped', 'expired', 'unknown']
  it.each([
    { locale: 'en-US' as const, deadline: 'Time limit reached', banned: /^(Not run|Stopped)/ },
    { locale: 'zh-CN' as const, deadline: '已达到同步时间上限', banned: /^(未运行|已停止)/ },
  ])('names the cause once in $locale', ({ locale, deadline, banned }) => {
    const { t, te } = makeI18n(locale).global
    expect(t('assets.sync_rounds.unit_note.omitted.stopped_deadline')).toBe(deadline)
    for (const reason of reasons) {
      const key = `assets.sync_rounds.unit_note.omitted.${reason}`
      expect(te(key, locale), key).toBe(true)
      expect(t(key)).not.toMatch(banned)
    }
  })
})
