import type { RouteLocationRaw } from 'vue-router'
import { familySegment } from '@/api/assets/resource'
import type { AssetFamily, RelatedGroup, RelatedItem } from '@/types/assets'
import { listPaths } from '../overview/model'

// Pure helpers of the Related card: status copy, group names and links.

export { familySegment }

type Translate = (key: string, params?: Record<string, unknown>) => string

// Static keys so the i18n checker sees every group name.
const groupNameKeys: Record<string, string> = {
  vpc: 'assets.related.group.vpc',
  subnet: 'assets.related.group.subnet',
  firewall: 'assets.related.group.firewall',
  firewall_declared_targets: 'assets.related.group.firewall_declared_targets',
  firewall_service_accounts: 'assets.related.group.firewall_service_accounts',
  subnets: 'assets.related.group.subnets',
  instances: 'assets.related.group.instances',
  databases: 'assets.related.group.databases',
  firewalls: 'assets.related.group.firewalls',
}

export function relatedGroupName(g: RelatedGroup, t: Translate): string {
  const key = groupNameKeys[g.name]
  return key ? t(key) : g.name
}

// relatedStatusText gives the group's state line, first match wins, or
// undefined when the items speak for themselves (ok).
export function relatedStatusText(g: RelatedGroup, t: Translate): string | undefined {
  if (g.status === 'out_of_scope') return t('assets.related.out_of_scope')
  // GCP firewalls that target service accounts are never evaluated; the
  // capability stays static (supported), so the group and status decide.
  if (g.group === 'R3.rev' && g.status === 'not_collected' && g.capability === 'supported') return t('assets.related.targets_service_accounts')
  if (g.capability === 'not_collected') return t('assets.related.capability.not_collected')
  if (g.capability === 'not_applicable') return t('assets.related.capability.not_applicable')
  if (g.status === 'not_collected') return t('assets.related.not_collected_yet')
  if (g.status === 'partial') return t('assets.related.partial_at_least', { n: g.total ?? 0 })
  if (g.status === 'empty') return t('assets.related.empty')
  // Any other non-ok status (one this client has no copy for) never passes
  // for a complete list.
  if (g.status !== 'ok') return t('assets.related.status_unavailable')
  return undefined
}

// relatedDrillDownLink opens the target family's list filtered to exactly
// this group's members.
export function relatedDrillDownLink(g: RelatedGroup): RouteLocationRaw | undefined {
  if (!g.drill_down) return undefined
  return { path: listPaths[g.target_family], query: { related_to: g.drill_down.related_to, relation: g.drill_down.relation } }
}

// relatedDetailLink opens a visible item's detail page; placeholders have
// no link.
export function relatedDetailLink(item: RelatedItem, family: AssetFamily): string | undefined {
  if (!item.visible || !item.asset_key) return undefined
  return `/assets/${familySegment[family]}/${item.asset_key}`
}

// relatedMore counts the members the card does not list.
export function relatedMore(g: RelatedGroup): number {
  return g.drill_down && g.total !== null ? Math.max(0, g.total - g.items.length) : 0
}
