import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { useAuthStore } from '@/stores/auth'
import type { SyncRoundSummary, SyncRunSummary } from '@/types/assets'
import Index from '../Index.vue'
import { summaryTone } from '../sync-summary'

function makeI18n(locale: 'en-US' | 'zh-CN') {
  return createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
}

function summary(patch: Partial<SyncRoundSummary> = {}): SyncRoundSummary {
  return {
    as_of: '2026-12-25T10:00:00Z', accounts: 0, missing: 0, legacy: 0, prior_revision: 0,
    failed: 0, partial: 0, running: 0, complete: 0, progress: { succeeded: 0, planned: 0 },
    newest_complete_at: null, oldest_complete_at: null, ...patch,
  }
}

const COMPLETE_AT = '2026-12-25T09:00:00Z'
const fixedTime = (iso: string) => `at ${iso}`

const texts = {
  'en-US': {
    missing: 'Never synced in retention',
    prior_revision: 'Scope changed, not yet synced',
    legacy: 'Unknown (recorded before rounds)',
    partial1: 'Partially synced: 1 accounts incomplete',
    failed1: 'Sync failed: 1 accounts',
    synced: `Synced at ${COMPLETE_AT}`,
    idle: 'No visible sync runs',
    running: 'Running (3 / 8 units)',
  },
  'zh-CN': {
    missing: '保留期内从未同步',
    prior_revision: '范围已变更，尚未同步',
    legacy: '未知（轮次功能启用前的记录）',
    partial1: '部分同步：1 个账号未完成',
    failed1: '同步失败：1 个账号',
    synced: `同步于 at ${COMPLETE_AT}`,
    idle: '暂无可见同步记录',
    running: '同步中（3 / 8 个单元）',
  },
} as const

type Expected = keyof (typeof texts)['en-US']
const cases: { name: string; s: SyncRoundSummary; tone: string; text: Expected }[] = [
  { name: 'only skips (no retained non-skipped head)', s: summary({ accounts: 1, missing: 1 }), tone: 'unknown', text: 'missing' },
  { name: 'scope edited since the last round', s: summary({ accounts: 1, prior_revision: 1 }), tone: 'unknown', text: 'prior_revision' },
  { name: 'legacy, prior revision and missing mixed', s: summary({ accounts: 3, legacy: 1, prior_revision: 1, missing: 1 }), tone: 'unknown', text: 'legacy' },
  { name: 'partial with another account running', s: summary({ accounts: 2, partial: 1, running: 1, progress: { succeeded: 3, planned: 8 } }), tone: 'partial', text: 'partial1' },
  { name: 'failed outranks partial', s: summary({ accounts: 2, failed: 1, partial: 1 }), tone: 'failed', text: 'failed1' },
  { name: 'crash before the first unit (partial after expiry)', s: summary({ accounts: 1, partial: 1 }), tone: 'partial', text: 'partial1' },
  { name: 'last success of a partial round', s: summary({ accounts: 1, partial: 1, newest_complete_at: null }), tone: 'partial', text: 'partial1' },
  { name: 'legacy success, failure or interrupted head', s: summary({ accounts: 1, legacy: 1 }), tone: 'unknown', text: 'legacy' },
  { name: 'first current complete round', s: summary({ accounts: 1, complete: 1, newest_complete_at: COMPLETE_AT, oldest_complete_at: COMPLETE_AT }), tone: 'success', text: 'synced' },
  { name: 'zero readable accounts', s: summary(), tone: 'idle', text: 'idle' },
  { name: '201 accounts with one failed', s: summary({ accounts: 201, complete: 200, failed: 1, newest_complete_at: COMPLETE_AT }), tone: 'failed', text: 'failed1' },
  { name: 'process-stopped round before reaping', s: summary({ accounts: 1, partial: 1 }), tone: 'partial', text: 'partial1' },
  { name: 'process-stopped round after reaping', s: summary({ accounts: 1, partial: 1 }), tone: 'partial', text: 'partial1' },
  { name: 'restart: H1 reaped, H2 complete for the only account', s: summary({ accounts: 1, complete: 1, newest_complete_at: COMPLETE_AT, oldest_complete_at: COMPLETE_AT }), tone: 'success', text: 'synced' },
  { name: 'only running', s: summary({ accounts: 1, running: 1, progress: { succeeded: 3, planned: 8 } }), tone: 'running', text: 'running' },
]

describe.each(['en-US', 'zh-CN'] as const)('summaryTone in %s', locale => {
  const { t } = makeI18n(locale).global
  it.each(cases)('$name', ({ s, tone, text }) => {
    const result = summaryTone(s, fixedTime)
    expect(result.tone).toBe(tone)
    expect(t(result.key, result.params ?? {})).toBe(texts[locale][text])
  })
})

describe('summaryTone without a formatter', () => {
  it('never reads synced unless every account is complete', () => {
    expect(summaryTone(summary({ accounts: 2, complete: 1, newest_complete_at: COMPLETE_AT })).tone).not.toBe('success')
  })
})

describe('dashboard with real locales', () => {
  const page = () => vi.fn().mockResolvedValue({ items: [], total: 0 })
  function mountDashboard(runs: Partial<SyncRunSummary>[], s: SyncRoundSummary) {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAuthStore().setPermissions(['assets:sync:read', 'assets:resource:read'])
    return mount(Index, { global: {
      plugins: [pinia, makeI18n('en-US')],
      stubs: { 'router-link': { template: '<a><slot/></a>' } },
      provide: {
        cloudKeyApi: { list: page() }, kubeconfigApi: { list: page() }, sshKeyApi: { list: page() },
        assetsAccountApi: { list: page() }, assetsResourceApi: { listInstances: page(), listDatabases: page() },
        clusterApi: { list: page() }, dockerHostApi: { list: page() }, appsApplicationApi: { list: page() },
        assetsSyncApi: { listRuns: vi.fn().mockResolvedValue({ items: runs, total: runs.length }), getRoundSummary: vi.fn().mockResolvedValue(s) },
        auditApi: { list: page() }, assetsScopeApi: { get: vi.fn().mockResolvedValue({ has_read_grant: true, families: [], can_create_account: false }) },
      },
    } })
  }
  const run = (patch: Partial<SyncRunSummary>) => ({
    id: 1, cloud_account_id: 3, cloud_account_name: 'prod', provider: 'aws', resource_type: 'instance', location_type: 'region',
    location: 'eu-west-1', region: 'eu-west-1', scope_revision: 1, started_at: '2026-12-25T09:00:00Z', status: 'failed',
    state: 'failed', parent_run_id: 2, items_seen: 0, items_softdeleted: 0, trigger: 'cron', ...patch,
  }) as SyncRunSummary

  it('labels a reaped run in the feed by its derived state', async () => {
    const wrapper = mountDashboard([run({ status: 'running', state: 'interrupted' })], summary({ accounts: 1, partial: 1 }))
    await flushPromises()
    expect(wrapper.get('.feed-row .status-dot').attributes('title')).toBe('Interrupted')
    expect(wrapper.get('.overview-sub').text()).toBe('Partially synced: 1 accounts incomplete')
    wrapper.unmount()
  })

  it('shows running progress next to a terminal partial tone', async () => {
    const wrapper = mountDashboard([], summary({ accounts: 2, partial: 1, running: 1, progress: { succeeded: 3, planned: 8 } }))
    await flushPromises()
    expect(wrapper.get('.overview-sub').classes()).toContain('overview-sub--partial')
    expect(wrapper.get('.overview-sub').text()).toContain('Partially synced: 1 accounts incomplete')
    expect(wrapper.get('.overview-progress').text()).toBe('Running (3 / 8 units)')
    wrapper.unmount()
  })
})
