import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it } from 'vitest'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { HistoryFacts as Facts, UnitCoverage } from '@/types/assets'
import { formatDateTime } from '@/utils/date-time'
import HistoryFacts from '../HistoryFacts.vue'

type Locale = 'en-US' | 'zh-CN'

const horizon = '2026-11-30T08:00:00.000000Z'
const oldest = '2026-12-01T09:15:00.000000Z'
const baseline = '2026-12-02T10:00:00.000000Z'
const gapOpen = '2026-12-29T23:00:00.000000Z'
const gapEnded = '2026-12-10T12:30:00.000000Z'

function facts(extra: Partial<Facts> = {}): Facts {
  return { schema_installed_on: '2026-12-30', recording_enabled: true, retention_days: 30, retention_horizon: horizon, ...extra }
}
function coverage(extra: Partial<UnitCoverage> = {}): UnitCoverage {
  return {
    unit: { resource_type: 'instance', location_type: 'region', location: 'eu-west-1' },
    unit_known: true, baseline_at: baseline, baseline_run_id: 12, gap_open_since: gapOpen, previous_gap_ended_at: gapEnded, ...extra,
  }
}

function render(locale: Locale, props: Record<string, unknown>) {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  return mount(HistoryFacts, { props: props as never, global: { plugins: [i18n] } }).text()
}

const time = (value: string) => formatDateTime(value, '—')

// Expected copy per locale; en-US is the spec's fixed wording.
type CopyKey = 'schema_installed' | 'schema_unknown' | 'recording_note' | 'recording_disabled' | 'baseline' | 'baseline_pending' | 'unit_unknown'
  | 'gap_open' | 'gap_ended' | 'retention' | 'retention_disabled' | 'oldest' | 'hidden' | 'caveat'
const copy: Record<Locale, Record<CopyKey, (value?: string) => string>> = {
  'en-US': {
    schema_installed: d => `Change-record schema installed on ${d} (database server time)`,
    schema_unknown: () => 'Change-record schema installation date unknown',
    recording_note: () => 'Recording begins with eligible writes — sync publishes and account cascades — of a release containing it; see the release record for this environment\'s deployment date',
    recording_disabled: () => 'Recording is disabled',
    baseline: v => `Coverage start: ${v}`,
    baseline_pending: () => 'Coverage not yet established',
    unit_unknown: () => 'No sync of this unit recorded yet',
    gap_open: v => `Open gap since ${v}`,
    gap_ended: v => `Previous gap ended ${v}; entries before this may be incomplete`,
    retention: v => `Retention horizon: ${v} (rows older than this are pruned daily)`,
    retention_disabled: () => 'Retention disabled: rows are kept indefinitely',
    oldest: v => `Oldest retained entry: ${v}`,
    hidden: () => 'Coverage details need sync history access',
    caveat: () => 'Entries are at most complete between the later of the coverage start and the previous gap end, and the open gap start; earlier resets and gaps are not visible.',
  },
  'zh-CN': {
    schema_installed: d => `变更记录表结构安装于 ${d}（数据库服务器时间）`,
    schema_unknown: () => '变更记录表结构安装日期未知',
    recording_note: () => '记录从包含该功能的版本的合格写入（同步发布与账号级联）开始；本环境的部署日期请查看发布记录',
    recording_disabled: () => '变更记录已停用',
    baseline: v => `覆盖起点：${v}`,
    baseline_pending: () => '尚未建立覆盖起点',
    unit_unknown: () => '尚无该同步单元的同步记录',
    gap_open: v => `自 ${v} 起存在未关闭的缺口`,
    gap_ended: v => `上一个缺口结束于 ${v}；此前的记录可能不完整`,
    retention: v => `保留期限：${v}（早于此时间的记录每日清理）`,
    retention_disabled: () => '保留已停用：记录永久保留',
    oldest: v => `最早保留的记录：${v}`,
    hidden: () => '查看覆盖详情需要同步历史访问权限',
    caveat: () => '记录最多在覆盖起点与上一个缺口结束时间中较晚者，到未关闭缺口开始时间之间是完整的；更早的重置与缺口不可见。',
  },
}

describe.each(['en-US', 'zh-CN'] as const)('HistoryFacts (%s)', locale => {
  const c = copy[locale]

  it('renders the full list fact set', () => {
    const text = render(locale, { history: facts(), earliestRetainedAt: oldest, mode: 'list' })
    expect(text).toContain(c.schema_installed('2026-12-30'))
    expect(text).toContain(c.recording_note())
    expect(text).toContain(c.retention(time(horizon)))
    expect(text).toContain(c.oldest(time(oldest)))
    expect(text).not.toContain(c.caveat())
    expect(text).not.toContain(c.hidden())
  })

  it('renders every coverage line together in timeline mode', () => {
    const text = render(locale, { history: facts(), coverage: coverage(), earliestRetainedAt: oldest, mode: 'timeline' })
    for (const line of [
      c.schema_installed('2026-12-30'), c.recording_note(), c.retention(time(horizon)), c.oldest(time(oldest)),
      c.baseline(time(baseline)), c.gap_open(time(gapOpen)), c.gap_ended(time(gapEnded)), c.caveat(),
    ]) expect(text).toContain(line)
  })

  it('renders disabled retention without a horizon', () => {
    // A stray horizon is ignored when retention is disabled.
    const text = render(locale, { history: facts({ retention_days: 0 }), mode: 'list' })
    expect(text).toContain(c.retention_disabled())
    expect(text).not.toContain(c.retention('\u0000').split('\u0000')[0])
    expect(text).not.toContain(time(horizon))
  })

  it('keeps the explanation and adds the disabled warning once in list mode', () => {
    const text = render(locale, { history: facts({ recording_enabled: false }), mode: 'list' })
    expect(text).toContain(c.schema_installed('2026-12-30'))
    expect(text).toContain(c.recording_note())
    expect(text.split(c.recording_disabled()).length - 1).toBe(1)
  })

  it('renders an unknown schema installation date', () => {
    const text = render(locale, { history: facts({ schema_installed_on: null }), mode: 'list' })
    expect(text).toContain(c.schema_unknown())
    expect(text).not.toContain(c.schema_installed('2026-12-30'))
  })

  it('renders disabled recording beside the eligible-writes explanation, without an open gap line', () => {
    const text = render(locale, {
      history: facts({ recording_enabled: false }), coverage: coverage({ gap_open_since: null, previous_gap_ended_at: null }), mode: 'timeline',
    })
    // Installation and the start of capture still differ for retained rows.
    expect(text).toContain(c.recording_note())
    expect(text.split(c.recording_disabled()).length - 1).toBe(1)
    expect(text).not.toContain(c.gap_open(time(gapOpen)))
    expect(text).not.toContain(c.gap_ended(time(gapEnded)))
  })

  it('renders hidden coverage', () => {
    const text = render(locale, { history: facts(), coverage: null, mode: 'timeline' })
    expect(text).toContain(c.hidden())
    expect(text).not.toContain(c.caveat())
  })

  it('renders an unknown unit', () => {
    const text = render(locale, {
      history: facts(), mode: 'timeline',
      coverage: coverage({ unit_known: false, baseline_at: null, baseline_run_id: null, gap_open_since: null, previous_gap_ended_at: null }),
    })
    expect(text).toContain(c.unit_unknown())
    expect(text).not.toContain(c.baseline_pending())
  })

  it('renders a pending baseline', () => {
    const text = render(locale, { history: facts(), mode: 'timeline', coverage: coverage({ baseline_at: null, baseline_run_id: null }) })
    expect(text).toContain(c.baseline_pending())
  })
})
