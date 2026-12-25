import type { SectionAccess } from '@/utils/section-access'

// Sync runs need both codes, as GET /assets/sync-runs does; every surface
// (section list, default entry, routes, legacy URL, dashboard) uses this one
// section through canOpenSection.
export const syncRunsSection = {
  key: 'sync-runs', label: 'menu.assets.sync_runs', permissions: ['assets:sync:read', 'assets:resource:read'], requireAll: true,
} as const satisfies SectionAccess & { key: string; label: string }

export const inventorySections = [
  { key: 'accounts', label: 'menu.assets.cloud_accounts', permissions: ['assets:account:read'] },
  { key: 'vpcs', label: 'menu.assets.vpcs', permissions: ['assets:resource:read'] },
  { key: 'firewalls', label: 'menu.assets.firewalls', permissions: ['assets:resource:read'] },
  { key: 'instances', label: 'menu.assets.instances', permissions: ['assets:resource:read'] },
  { key: 'databases', label: 'menu.assets.databases', permissions: ['assets:resource:read'] },
  // Appended after the family sections so /assets/inventory keeps its default landing.
  { key: 'search', label: 'menu.assets.search', permissions: ['assets:resource:read'] },
  syncRunsSection,
] as const

// Menu-level gate (any code opens the workspace). Sections that require
// every code are left out: each of them also needs a code that already
// opens another section, so listing them would only add a dead entry.
export const inventoryPermissions = [...new Set(inventorySections
  .filter(section => !(section as SectionAccess).requireAll)
  .flatMap(section => [...section.permissions]))]

// The resource family each resource section lists (the scope summary's
// families). Accounts and sync runs are not family sections.
export const sectionFamilies: Partial<Record<string, string>> = {
  vpcs: 'network', firewalls: 'firewall', instances: 'instance', databases: 'database',
}

const detailFamilies = ['vpcs', 'instances', 'databases', 'firewalls'] as const

export function highlightsInventory(path: string): boolean {
  if (path === '/assets/inventory' || path.startsWith('/assets/inventory/')) return true
  return detailFamilies.some(family => path.startsWith(`/assets/${family}/`))
}
