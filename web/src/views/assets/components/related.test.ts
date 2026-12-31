import { describe, expect, it } from 'vitest'
import { createI18n } from 'vue-i18n'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import type { AssetFamily, RelatedGroup, RelatedItem, RelatedResponse } from '@/types/assets'
import { familySegment, relatedDetailLink, relatedDrillDownLink, relatedGroupName, relatedStatusText } from './related'

// A real response body as the server writes it: the target family is the
// singular wire value.
const wire = `{"as_of":"2026-12-31T10:00:00.123456Z","asset_key":"aws:vpc:9","groups":[{
  "relation":"R1","group":"R1.rev","name":"instances","direction":"reverse","class":"reverse",
  "target_family":"instance","capability":"supported","status":"ok","total":25,"unknown_candidates":0,
  "items":[{"visible":true,"asset_key":"aws:instance:42","ref":"i-1","name":"web","provider":"aws",
            "region":"eu-west-1","native_status":"running","last_seen_at":"2026-12-31T09:00:00.000000Z"},
           {"visible":false,"ref":"i-2"}],
  "drill_down":{"related_to":"aws:vpc:9","relation":"R1.rev"}}]}`
const response = JSON.parse(wire) as RelatedResponse
const base = response.groups[0]!

function group(extra: Partial<RelatedGroup>): RelatedGroup {
  return { ...base, items: [], drill_down: null, ...extra }
}

type Locale = 'en-US' | 'zh-CN'
function translator(locale: Locale) {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  return (key: string, params?: Record<string, unknown>) => (params ? i18n.global.t(key, params) : i18n.global.t(key))
}

describe('relatedStatusText', () => {
  const cases: Array<[string, Partial<RelatedGroup>, string | undefined, string | undefined]> = [
    ['out of scope wins over everything', { status: 'out_of_scope', capability: 'not_applicable', total: null }, 'Outside your data scope', '超出你的数据范围'],
    // Z2: GCP service-account targets arrive as supported + not_collected.
    ['service-account firewall targets', { group: 'R3.rev', relation: 'R3', name: 'instances', status: 'not_collected', capability: 'supported', total: null }, 'Targets service accounts (not evaluated)', '以服务账号为目标（未评估）'],
    ['capability not collected', { status: 'not_collected', capability: 'not_collected', total: null }, 'Not collected by Optimus', 'Optimus 未采集'],
    ['capability not applicable', { status: 'not_applicable', capability: 'not_applicable', total: null }, 'Not applicable to this provider', '该云厂商不适用'],
    ['not collected yet', { status: 'not_collected', total: null }, 'Not collected yet — available after the next sync', '尚未采集——下次同步后可用'],
    ['partial', { status: 'partial', total: 21 }, 'At least 21 (some rows not collected yet)', '至少 21 个（部分记录尚未采集）'],
    ['empty', { status: 'empty', total: 0 }, 'None', '无'],
    ['ok renders the items', { status: 'ok' }, undefined, undefined],
    // The service-account branch needs the static supported capability.
    ['R3.rev not collected by capability', { group: 'R3.rev', relation: 'R3', status: 'not_collected', capability: 'not_collected', total: null }, 'Not collected by Optimus', 'Optimus 未采集'],
    // Any non-ok status without its own copy gets the generic text.
    ['not applicable status on a supported capability', { status: 'not_applicable', capability: 'supported', total: null }, 'Status unavailable', '状态不可用'],
    ['an unknown status', { status: 'future_status' as RelatedGroup['status'], total: null }, 'Status unavailable', '状态不可用'],
  ]
  it.each(cases)('%s', (_name, extra, en, zh) => {
    expect(relatedStatusText(group(extra), translator('en-US'))).toBe(en)
    expect(relatedStatusText(group(extra), translator('zh-CN'))).toBe(zh)
  })
})

describe('relatedGroupName', () => {
  it.each([
    ['vpc', 'VPC', 'VPC'],
    ['subnet', 'Subnet', '子网'],
    ['firewall', 'Firewall', '防火墙'],
    ['firewall_declared_targets', 'Firewalls whose declared targets include this instance (reachability not evaluated)', '声明目标包含此实例的防火墙（未评估可达性）'],
    ['firewall_service_accounts', 'Firewalls on this network targeting service accounts (not evaluated)', '本网络中以服务账号为目标的防火墙（未评估）'],
    ['subnets', 'Subnets', '子网'],
    ['instances', 'Instances', '实例'],
    ['databases', 'Databases', '数据库'],
    ['firewalls', 'Firewalls', '防火墙'],
  ])('renders %s in both locales', (name, en, zh) => {
    expect(relatedGroupName(group({ name }), translator('en-US'))).toBe(en)
    expect(relatedGroupName(group({ name }), translator('zh-CN'))).toBe(zh)
  })
  it('falls back to the raw name for an unknown group', () => {
    expect(relatedGroupName(group({ name: 'future_group' }), translator('en-US'))).toBe('future_group')
  })
})

describe('relatedDrillDownLink', () => {
  it('opens the singular target family list with both drill-down fields', () => {
    expect(base.target_family).toBe('instance')
    expect(relatedDrillDownLink(base)).toEqual({ path: '/assets/inventory/compute', query: { related_to: 'aws:vpc:9', relation: 'R1.rev' } })
  })
  it('maps firewall and subnet targets to their lists', () => {
    expect(relatedDrillDownLink(group({ target_family: 'firewall', drill_down: { related_to: 'aws:vpc:9', relation: 'R8.rev' } })))
      .toEqual({ path: '/assets/inventory/network/firewalls', query: { related_to: 'aws:vpc:9', relation: 'R8.rev' } })
    expect(relatedDrillDownLink(group({ target_family: 'subnet', drill_down: { related_to: 'aws:vpc:9', relation: 'R9.rev' } })))
      .toEqual({ path: '/assets/inventory/network/subnets', query: { related_to: 'aws:vpc:9', relation: 'R9.rev' } })
  })
  it('gives no link without a drill-down', () => {
    expect(relatedDrillDownLink(group({ drill_down: null }))).toBeUndefined()
  })
})

describe('relatedDetailLink', () => {
  const families: Array<[AssetFamily, string]> = [['instance', 'instances'], ['vpc', 'vpcs'], ['subnet', 'subnets'], ['firewall', 'firewalls'], ['database', 'databases']]
  it.each(families)('links a visible %s to its plural detail path', (family, segment) => {
    expect(familySegment[family]).toBe(segment)
    const item: RelatedItem = { visible: true, ref: 'r', asset_key: `gcp:${family}:9007199254740993` }
    expect(relatedDetailLink(item, family)).toBe(`/assets/${segment}/gcp:${family}:9007199254740993`)
  })
  it('never links a placeholder', () => {
    expect(relatedDetailLink(base.items[1]!, 'instance')).toBeUndefined()
    expect(relatedDetailLink({ visible: true, ref: 'r' }, 'instance')).toBeUndefined()
  })
})
