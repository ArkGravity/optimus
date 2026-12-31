import type { SectionAccess } from '@/utils/section-access'

// Sync runs need both codes, as GET /assets/sync-runs does; every surface
// (section list, default entry, routes, legacy URLs, dashboard) uses this one
// section through canOpenSection.
export const syncRunsSection = {
  key: 'runs', label: 'menu.assets.sync_runs', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true,
} as const satisfies SectionAccess & { key: string; label: string }

// Sync rounds read the same history as sync runs and need the same two codes
// (GET /assets/sync-rounds).
export const syncRoundsSection = {
  key: 'rounds', label: 'menu.assets.sync_rounds', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true,
} as const satisfies SectionAccess & { key: string; label: string }

// /assets/inventory opens compute (useSectionNav defaultSection), not the
// first tab.
export const inventorySections = [
  { key: 'search', label: 'menu.assets.search', permissions: ['assets:resource:read'] },
  { key: 'compute', label: 'menu.assets.compute', permissions: ['assets:resource:read'] },
  { key: 'network', label: 'menu.assets.network', permissions: ['assets:resource:read'] },
  { key: 'databases', label: 'menu.assets.databases', permissions: ['assets:resource:read'] },
  { key: 'changes', label: 'menu.assets.changes', permissions: ['assets:resource:read'] },
] as const

// The network section's types, each at /assets/inventory/network/<key>, with
// the scope summary family it lists.
export const networkTypes = [
  { key: 'vpcs', label: 'menu.assets.vpcs', family: 'network' },
  { key: 'subnets', label: 'menu.assets.subnets', family: 'network' },
  { key: 'firewalls', label: 'menu.assets.firewalls', family: 'firewall' },
] as const
export type NetworkType = typeof networkTypes[number]['key']

// The type /assets/inventory/network lands on: the first type whose family
// the scope summary includes, else vpcs (also for an unknown scope).
export function networkLanding(families: readonly string[] | null): NetworkType {
  return networkTypes.find(type => families?.includes(type.family))?.key ?? 'vpcs'
}

// Sync Center: cloud accounts, their sync rounds and the individual runs.
export const syncSections = [
  { key: 'accounts', label: 'menu.assets.cloud_accounts', permissions: ['assets:account:read'] },
  syncRoundsSection,
  syncRunsSection,
] as const

// The resource family each single-family section lists (the scope summary's
// families); the network section checks its types itself.
export const sectionFamilies: Partial<Record<string, string>> = { compute: 'instance', databases: 'database' }

const detailFamilies = ['vpcs', 'subnets', 'instances', 'databases', 'firewalls'] as const

export function highlightsInventory(path: string): boolean {
  if (path === '/assets/inventory' || path.startsWith('/assets/inventory/')) return true
  return detailFamilies.some(family => path.startsWith(`/assets/${family}/`))
}
