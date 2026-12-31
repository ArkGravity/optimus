import type { RouteLocationRaw } from 'vue-router'
import type { AssetsOverview, OverviewCount, Provider } from '@/types/assets'
import { overviewProviderParam } from '../components/use-asset-list'

// Pure helpers of the asset overview: the family × provider grid, the region
// breakdown, the KPI row and the links the page hands to other lists.

export type OverviewFamily = 'instance' | 'vpc' | 'subnet' | 'firewall' | 'database'
export const overviewFamilies: OverviewFamily[] = ['instance', 'vpc', 'subnet', 'firewall', 'database']
export const overviewProviders: Provider[] = ['aws', 'aliyun', 'gcp']

// The scope summary names policy families; network covers VPCs and subnets.
export const policyFamilyOf: Record<OverviewFamily, string> = {
  instance: 'instance', vpc: 'network', subnet: 'network', firewall: 'firewall', database: 'database',
}

// Providers whose sources this version collects per family. PR 2 collects
// every family from all three; later families start with fewer.
export const installedProviders: Record<OverviewFamily, Provider[]> = {
  instance: [...overviewProviders],
  vpc: [...overviewProviders],
  subnet: [...overviewProviders],
  firewall: [...overviewProviders],
  database: [...overviewProviders],
}

export type GridCell =
  | { state: 'count'; live: number; to: RouteLocationRaw }
  | { state: 'outside_scope' }
  | { state: 'not_collected' }
  | { state: 'unknown' }

// familyGrid gives one cell per family and requested provider. counts omits
// both out-of-scope and zero families, so the scope summary tells them
// apart; while it is unknown (null: pending or failed) no cell is labelled
// either way. A provider the version does not collect is known statically.
export function familyGrid(
  counts: OverviewCount[],
  scopeFamilies: readonly string[] | null,
  providers: Provider[],
  installed: Record<OverviewFamily, Provider[]> = installedProviders,
): Record<OverviewFamily, Partial<Record<Provider, GridCell>>> {
  const grid = {} as Record<OverviewFamily, Partial<Record<Provider, GridCell>>>
  for (const family of overviewFamilies) {
    const row: Partial<Record<Provider, GridCell>> = {}
    for (const provider of providers) {
      if (!installed[family].includes(provider)) row[provider] = { state: 'not_collected' }
      else if (scopeFamilies === null) row[provider] = { state: 'unknown' }
      else if (!scopeFamilies.includes(policyFamilyOf[family])) row[provider] = { state: 'outside_scope' }
      else {
        const live = counts.reduce((sum, c) => (c.family === family && c.provider === provider ? sum + c.live : sum), 0)
        row[provider] = { state: 'count', live, to: familyListLink(family, provider) }
      }
    }
    grid[family] = row
  }
  return grid
}

// The canonical list path of each family.
export const listPaths: Record<OverviewFamily, string> = {
  instance: '/assets/inventory/compute',
  vpc: '/assets/inventory/network/vpcs',
  subnet: '/assets/inventory/network/subnets',
  firewall: '/assets/inventory/network/firewalls',
  database: '/assets/inventory/databases',
}

// familyListLink opens the family list on its canonical path with the
// one-shot overview_provider field, which the list consumes once and
// removes; the href works in a new tab too.
export function familyListLink(family: OverviewFamily, provider: Provider): RouteLocationRaw {
  return { path: listPaths[family], query: { [overviewProviderParam]: provider } }
}

export const REGION_TOP = 10
export const REGION_GLOBAL = 'global'
export const REGION_OTHER = 'other'

// regionBreakdown sums live rows per region over families and providers.
// The top regions come first (live descending, then region ascending), the
// rest fold into "other", and global rows (region "") keep their own row.
export function regionBreakdown(counts: OverviewCount[], top = REGION_TOP): Array<{ region: string; live: number }> {
  const totals = new Map<string, number>()
  let global = 0
  for (const c of counts) {
    if (c.region === '') global += c.live
    else totals.set(c.region, (totals.get(c.region) ?? 0) + c.live)
  }
  const ranked = [...totals].map(([region, live]) => ({ region, live }))
    .sort((a, b) => b.live - a.live || (a.region < b.region ? -1 : a.region > b.region ? 1 : 0))
  const rows = ranked.slice(0, top)
  const rest = ranked.slice(top).reduce((sum, row) => sum + row.live, 0)
  if (ranked.length > top) rows.push({ region: REGION_OTHER, live: rest })
  if (global > 0) rows.push({ region: REGION_GLOBAL, live: global })
  return rows
}

export interface OverviewKpis {
  visible: number
  accounts: number
  // Absent without sync codes or without a whole-read account: never 0/0.
  roundsComplete?: { complete: number; of: number }
  changes24h: number
  tagUnknown: number
}

export function kpis(o: AssetsOverview, showSync: boolean): OverviewKpis {
  const out: OverviewKpis = {
    visible: (o.counts ?? []).reduce((sum, c) => sum + c.live, 0),
    accounts: o.accounts.in_read_scope,
    changes24h: Object.values(o.recent_changes.by_kind).reduce((sum, n) => sum + n, 0),
    tagUnknown: (o.tag_gaps ?? []).reduce((sum, gap) => sum + (gap.unknown ?? 0), 0),
  }
  const summary = o.sync?.summary
  if (showSync && o.sync && summary) out.roundsComplete = { complete: summary.complete, of: o.sync.whole_account_accounts }
  return out
}

// allChangesLink opens Changes on the exact window of the recent tile; the
// microsecond bounds are passed verbatim because the browser cannot rebuild
// them from as_of.
export function allChangesLink(o: AssetsOverview, provider?: Provider): RouteLocationRaw {
  const { since, until } = o.recent_changes.window
  return { path: '/assets/inventory/changes', query: provider ? { since, until, provider } : { since, until } }
}
