import { describe, expect, it } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { staticRoutes } from '@/router/static-routes'
import type { AssetsOverview, OverviewCount, Provider, SyncRoundSummary } from '@/types/assets'
import {
  allChangesLink, familyGrid, familyListLink, installedProviders, kpis, policyFamilyOf, regionBreakdown,
  type OverviewFamily,
} from '../model'

const families: OverviewFamily[] = ['instance', 'vpc', 'subnet', 'firewall', 'database']
const allProviders: Provider[] = ['aws', 'aliyun', 'gcp']
const count = (family: OverviewCount['family'], provider: Provider, region: string, live: number): OverviewCount => ({ family, provider, region, live })

const summary = (patch: Partial<SyncRoundSummary> = {}): SyncRoundSummary => ({
  as_of: '2026-12-31T10:00:00.123456789+08:00', accounts: 5, missing: 0, legacy: 0, prior_revision: 0, failed: 0, partial: 0,
  running: 0, complete: 5, progress: { succeeded: 0, planned: 0 }, newest_complete_at: null, oldest_complete_at: null, ...patch,
})
function overview(patch: Partial<AssetsOverview> = {}): AssetsOverview {
  return {
    as_of: '2026-12-31T02:00:00.123456Z',
    counts_mode: 'inline',
    accounts: { in_read_scope: 7 },
    counts: [count('instance', 'aws', 'eu-west-1', 3), count('vpc', 'gcp', '', 2)],
    tag_gaps: [
      { family: 'instance', provider: 'aws', capability: 'supported', live: 3, unknown: 2, untagged: 1 },
      { family: 'vpc', provider: 'gcp', capability: 'not_applicable', live: 2 },
    ],
    sync: { whole_account_accounts: 5, summary: summary({ complete: 4 }) },
    recent_changes: {
      window_hours: 24,
      window: { since: '2026-12-30T02:00:00.123456Z', until: '2026-12-31T02:00:00.123456Z' },
      by_kind: { first_seen: 1, updated: 2, missing_sweep: 3, reappeared: 4, scope_removed: 5 },
      items: [],
    },
    history: { schema_installed_on: '2026-12-01', recording_enabled: true, retention_days: 0, retention_horizon: null },
    ...patch,
  }
}

describe('policyFamilyOf and installedProviders', () => {
  it('maps vpc and subnet to network and installs every provider in PR 2', () => {
    expect(policyFamilyOf).toEqual({ instance: 'instance', vpc: 'network', subnet: 'network', firewall: 'firewall', database: 'database' })
    for (const family of families) expect(installedProviders[family]).toEqual(allProviders)
  })
})

describe('familyGrid', () => {
  const counts = [count('instance', 'aws', 'eu-west-1', 3), count('instance', 'aws', 'us-east-1', 4), count('instance', 'gcp', '', 1)]

  it('gives counts for families in scope and outside_scope elsewhere', () => {
    const grid = familyGrid(counts, ['instance'], allProviders)
    expect(grid.instance.aws).toEqual({ state: 'count', live: 7, to: familyListLink('instance', 'aws') })
    expect(grid.instance.gcp).toEqual({ state: 'count', live: 1, to: familyListLink('instance', 'gcp') })
    // In scope with no rows is a zero, never "outside".
    expect(grid.instance.aliyun).toEqual({ state: 'count', live: 0, to: familyListLink('instance', 'aliyun') })
    for (const family of ['vpc', 'subnet', 'firewall', 'database'] as const) {
      for (const provider of allProviders) expect(grid[family][provider]).toEqual({ state: 'outside_scope' })
    }
  })

  it('treats network as the scope family of vpc and subnet', () => {
    const grid = familyGrid([count('subnet', 'aws', 'r', 2)], ['network'], allProviders)
    expect(grid.subnet.aws).toMatchObject({ state: 'count', live: 2 })
    expect(grid.vpc.aws).toMatchObject({ state: 'count', live: 0 })
    expect(grid.firewall.aws).toEqual({ state: 'outside_scope' })
  })

  it('labels nothing while the scope is unknown', () => {
    const grid = familyGrid(counts, null, allProviders)
    for (const family of families) {
      for (const provider of allProviders) expect(grid[family][provider]).toEqual({ state: 'unknown' })
    }
  })

  it('marks a provider not collected for a family', () => {
    const installed = { ...installedProviders, vpc: ['aws', 'gcp'] as Provider[] }
    const grid = familyGrid([], ['network', 'instance'], allProviders, installed)
    expect(grid.vpc.aliyun).toEqual({ state: 'not_collected' })
    expect(grid.vpc.aws).toMatchObject({ state: 'count', live: 0 })
    expect(grid.subnet.aliyun).toMatchObject({ state: 'count', live: 0 })
    // Not collected wins over an unknown scope: it is static knowledge.
    expect(familyGrid([], null, allProviders, installed).vpc.aliyun).toEqual({ state: 'not_collected' })
  })

  it('restricts the columns to the chosen providers', () => {
    const grid = familyGrid(counts, ['instance'], ['gcp'])
    for (const family of families) expect(Object.keys(grid[family])).toEqual(['gcp'])
    expect(grid.instance.gcp).toMatchObject({ state: 'count', live: 1 })
  })
})

describe('familyListLink', () => {
  const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
  const paths: Record<OverviewFamily, string> = {
    instance: '/assets/inventory/compute',
    vpc: '/assets/inventory/network/vpcs',
    subnet: '/assets/inventory/network/subnets',
    firewall: '/assets/inventory/network/firewalls',
    database: '/assets/inventory/databases',
  }
  it.each(families)('links %s to its list with the one-shot provider field', family => {
    for (const provider of allProviders) {
      const link = familyListLink(family, provider)
      expect(link).toEqual({ path: paths[family], query: { overview_provider: provider } })
      const resolved = router.resolve(link)
      expect(resolved.href).toBe(`${paths[family]}?overview_provider=${provider}`)
      expect(resolved.name).not.toBe('not-found')
      expect(resolved.matched.length).toBeGreaterThan(0)
    }
  })
})

describe('regionBreakdown', () => {
  it('keeps the top ten, folds the rest into other and gives global its own row', () => {
    const counts: OverviewCount[] = []
    // r00..r11 with live 12..1; r09b ties r08 at the cut and sorts after it.
    for (let i = 0; i < 12; i++) counts.push(count('instance', 'aws', `r${String(i).padStart(2, '0')}`, 12 - i))
    counts.push(count('vpc', 'aws', 'r09b', 4))
    counts.push(count('vpc', 'gcp', '', 4))
    counts.push(count('instance', 'gcp', '', 5))
    // The same region in two families and providers is summed: r11 ties r01.
    counts.push(count('database', 'aliyun', 'r11', 10))
    expect(regionBreakdown(counts)).toEqual([
      { region: 'r00', live: 12 },
      { region: 'r01', live: 11 },
      { region: 'r11', live: 11 },
      { region: 'r02', live: 10 },
      { region: 'r03', live: 9 },
      { region: 'r04', live: 8 },
      { region: 'r05', live: 7 },
      { region: 'r06', live: 6 },
      { region: 'r07', live: 5 },
      { region: 'r08', live: 4 },
      { region: 'other', live: 4 + 3 + 2 },
      { region: 'global', live: 9 },
    ])
  })

  it('orders ties by region and omits empty other and global rows', () => {
    const rows = regionBreakdown([count('instance', 'aws', 'b', 2), count('instance', 'aws', 'a', 2), count('instance', 'aws', 'c', 3)])
    expect(rows).toEqual([{ region: 'c', live: 3 }, { region: 'a', live: 2 }, { region: 'b', live: 2 }])
    expect(regionBreakdown([count('instance', 'aws', 'b', 2), count('instance', 'aws', 'a', 2)], 1)).toEqual([{ region: 'a', live: 2 }, { region: 'other', live: 2 }])
    expect(regionBreakdown([])).toEqual([])
  })
})

describe('kpis', () => {
  it('sums the tiles and names the round denominator', () => {
    expect(kpis(overview(), true)).toEqual({ visible: 5, accounts: 7, roundsComplete: { complete: 4, of: 5 }, changes24h: 15, tagUnknown: 2 })
  })

  it('omits rounds complete without sync, without the codes or without a summary', () => {
    expect(kpis(overview({ sync: null }), true).roundsComplete).toBeUndefined()
    expect(kpis(overview(), false).roundsComplete).toBeUndefined()
    const none = kpis(overview({ sync: { whole_account_accounts: 0, summary: null } }), true)
    expect(none.roundsComplete).toBeUndefined()
    expect('roundsComplete' in none).toBe(false)
  })

  it('counts every kind of the window', () => {
    const o = overview()
    o.recent_changes.by_kind = { first_seen: 0, updated: 0, missing_sweep: 0, reappeared: 7, scope_removed: 0 }
    expect(kpis(o, false).changes24h).toBe(7)
  })

  it('reads null counts and gaps as zero', () => {
    expect(kpis(overview({ counts: null, tag_gaps: null }), false)).toMatchObject({ visible: 0, tagUnknown: 0 })
  })
})

describe('allChangesLink', () => {
  it('keeps the microsecond bounds verbatim and the provider', () => {
    const o = overview()
    expect(allChangesLink(o)).toEqual({ path: '/assets/inventory/changes', query: { since: '2026-12-30T02:00:00.123456Z', until: '2026-12-31T02:00:00.123456Z' } })
    expect(allChangesLink(o, 'aliyun')).toEqual({ path: '/assets/inventory/changes', query: { since: '2026-12-30T02:00:00.123456Z', until: '2026-12-31T02:00:00.123456Z', provider: 'aliyun' } })
  })
})
