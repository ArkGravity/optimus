import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it } from 'vitest'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { ChangeItem } from '@/types/assets'
import ChangeDiff from '../ChangeDiff.vue'

type Locale = 'en-US' | 'zh-CN'

function item(extra: Partial<ChangeItem> = {}): ChangeItem {
  return {
    id: 1, asset_key: 'aws:instance:42', provider: 'aws', family: 'instance', native_id: 'i-0abc', name: 'web-1',
    cloud_account_id: 7, cloud_account_name: 'prod', region: 'eu-west-1', kind: 'updated', evidence: 'sweep', source: 'sync',
    changed_fields: [], before: null, after: null, projection_version: 1, observed_at: '2026-12-30T10:00:00.000000Z',
    previous_observed_at: null, asset_deleted_at: null, asset_deleted: false, sync: null, ...extra,
  }
}

function lines(locale: Locale, change: ChangeItem) {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const wrapper = mount(ChangeDiff, { props: { item: change }, global: { plugins: [i18n] } })
  return wrapper.findAll('[data-testid="change-line"]').map(line => line.text())
}

// Rendered copy per locale.
const copy = {
  'en-US': {
    status: 'Status: running → stopped',
    addresses: 'Addresses: 10.0.0.1, 203.0.113.5 → 10.0.0.1, 10.0.0.2',
    public: 'Public access: Unknown → Yes',
    engine: 'Engine version: 15.4 → 16.1',
    firstSeen: ['Status: running', 'Addresses: 10.0.0.1'],
    reappeared: ['Public access: No', 'Engine version: 16.1'],
    missing: ['Status: stopped', 'Addresses: —'],
    kinds: { first_seen: 'First seen', missing_sweep: 'Missing from sweep', reappeared: 'Reappeared', scope_removed: 'Removed from scope', account_deleted: 'Account deleted' },
  },
  'zh-CN': {
    status: '状态：running → stopped',
    addresses: '地址：10.0.0.1, 203.0.113.5 → 10.0.0.1, 10.0.0.2',
    public: '公网访问：未知 → 是',
    engine: '引擎版本：15.4 → 16.1',
    firstSeen: ['状态：running', '地址：10.0.0.1'],
    reappeared: ['公网访问：否', '引擎版本：16.1'],
    missing: ['状态：stopped', '地址：—'],
    kinds: { first_seen: '首次发现', missing_sweep: '扫描中缺失', reappeared: '重新出现', scope_removed: '移出范围', account_deleted: '账号已删除' },
  },
} as const

describe.each(['en-US', 'zh-CN'] as const)('ChangeDiff (%s)', locale => {
  const c = copy[locale]

  it('renders a status update with both values', () => {
    expect(lines(locale, item({ changed_fields: ['status'], before: { status: 'running' }, after: { status: 'stopped' } }))).toEqual([c.status])
  })

  it('lists addresses before and after', () => {
    const change = item({ changed_fields: ['addresses'], before: { status: 'running', addresses: ['10.0.0.1', '203.0.113.5'] }, after: { status: 'running', addresses: ['10.0.0.1', '10.0.0.2'] } })
    expect(lines(locale, change)).toEqual([c.addresses])
  })

  it('renders an unknown public access as Unknown → Yes', () => {
    const change = item({ family: 'database', asset_key: 'aws:database:3', changed_fields: ['publicly_accessible'], before: { publicly_accessible: null, engine_version: '16.1' }, after: { publicly_accessible: true, engine_version: '16.1' } })
    expect(lines(locale, change)).toEqual([c.public])
  })

  it('renders an engine version update', () => {
    const change = item({ family: 'database', asset_key: 'aws:database:3', changed_fields: ['engine_version'], before: { publicly_accessible: false, engine_version: '15.4' }, after: { publicly_accessible: false, engine_version: '16.1' } })
    expect(lines(locale, change)).toEqual([c.engine])
  })

  it('renders the after projection of first_seen and reappeared', () => {
    expect(lines(locale, item({ kind: 'first_seen', after: { status: 'running', addresses: ['10.0.0.1'] } }))).toEqual(c.firstSeen)
    const back = item({ kind: 'reappeared', family: 'database', asset_key: 'aws:database:3', after: { publicly_accessible: false, engine_version: '16.1' } })
    expect(lines(locale, back)).toEqual(c.reappeared)
  })

  it('renders the before-only projection of missing_sweep', () => {
    expect(lines(locale, item({ kind: 'missing_sweep', before: { status: 'stopped', addresses: [] }, asset_deleted_at: '2026-12-30T10:00:00.000000Z' }))).toEqual(c.missing)
  })

  it('renders the kind label only for lifecycle families and cascade exits', () => {
    const cases: ChangeItem[] = [
      item({ family: 'vpc', asset_key: 'aws:vpc:5', kind: 'first_seen' }),
      item({ family: 'subnet', asset_key: 'aws:subnet:6', kind: 'missing_sweep' }),
      item({ family: 'firewall', asset_key: 'aws:firewall:7', kind: 'reappeared' }),
      item({ kind: 'scope_removed', evidence: 'local_scope', source: 'scope_change' }),
      item({ kind: 'account_deleted', evidence: 'local_scope', source: 'account_delete' }),
    ]
    for (const change of cases) {
      const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
      const wrapper = mount(ChangeDiff, { props: { item: change }, global: { plugins: [i18n] } })
      expect(wrapper.findAll('[data-testid="change-line"]')).toHaveLength(0)
      expect(wrapper.text()).toBe(c.kinds[change.kind as keyof typeof c.kinds])
    }
  })
})
