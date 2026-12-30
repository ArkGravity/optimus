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

export const inventorySections = [
  { key: 'vpcs', label: 'menu.assets.vpcs', permissions: ['assets:resource:read'] },
  { key: 'firewalls', label: 'menu.assets.firewalls', permissions: ['assets:resource:read'] },
  { key: 'instances', label: 'menu.assets.instances', permissions: ['assets:resource:read'] },
  { key: 'databases', label: 'menu.assets.databases', permissions: ['assets:resource:read'] },
  // Appended after the family sections so /assets/inventory keeps its default landing.
  { key: 'search', label: 'menu.assets.search', permissions: ['assets:resource:read'] },
  { key: 'changes', label: 'menu.assets.changes', permissions: ['assets:resource:read'] },
] as const

// Sync Center: cloud accounts, their sync rounds and the individual runs.
export const syncSections = [
  { key: 'accounts', label: 'menu.assets.cloud_accounts', permissions: ['assets:account:read'] },
  syncRoundsSection,
  syncRunsSection,
] as const

// The resource family each resource section lists (the scope summary's
// families).
export const sectionFamilies: Partial<Record<string, string>> = {
  vpcs: 'network', firewalls: 'firewall', instances: 'instance', databases: 'database',
}

const detailFamilies = ['vpcs', 'subnets', 'instances', 'databases', 'firewalls'] as const

export function highlightsInventory(path: string): boolean {
  if (path === '/assets/inventory' || path.startsWith('/assets/inventory/')) return true
  return detailFamilies.some(family => path.startsWith(`/assets/${family}/`))
}
