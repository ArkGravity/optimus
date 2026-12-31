import { computed } from 'vue'
import { useRoute, type RouteLocationNormalizedLoaded } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { highlightsInventory, inventorySections, syncSections } from '@/views/assets/sections'
import { dockerSections, kubernetesSections } from '@/views/containers/sections'
import { canOpenSection, type SectionAccess } from '@/utils/section-access'

export interface PageSection extends SectionAccess {
  key: string
  label: string
}

export interface SectionGroup {
  key: 'inventory' | 'sync' | 'kubernetes' | 'docker'
  base: string
  // Accessible name of the section navigation.
  label: string
  sections: readonly PageSection[]
  owns: (path: string) => boolean
  requested: (route: RouteLocationNormalizedLoaded) => string | undefined
  // The section the base URL opens (guards.ts) when readable; otherwise the
  // first readable section.
  defaultSection?: string
}

const under = (base: string) => (path: string) => path === base || path.startsWith(`${base}/`)

const assetDetail = /^\/assets\/(vpcs|subnets|instances|databases|firewalls)\//
// A detail page highlights the section that lists its family.
const detailSection: Partial<Record<string, string>> = { instances: 'compute', vpcs: 'network', subnets: 'network', firewalls: 'network' }
function detailSectionOf(path: string): string | undefined {
  const family = path.match(assetDetail)?.[1]
  return family ? detailSection[family] ?? family : undefined
}

export const sectionGroups: Record<SectionGroup['key'], SectionGroup> = {
  inventory: {
    key: 'inventory',
    base: '/assets/inventory',
    label: 'menu.assets.inventory',
    sections: inventorySections,
    defaultSection: 'compute',
    owns: highlightsInventory,
    // Asset detail pages keep their family's section highlighted.
    requested: route => (route.meta.assetsSection as string | undefined) ?? detailSectionOf(route.path),
  },
  sync: {
    key: 'sync',
    base: '/assets/sync',
    label: 'menu.assets.sync_center',
    sections: syncSections,
    owns: under('/assets/sync'),
    requested: route => route.meta.syncSection as string | undefined,
  },
  kubernetes: {
    key: 'kubernetes',
    base: '/containers/kubernetes',
    label: 'containers.resources',
    sections: kubernetesSections,
    owns: under('/containers/kubernetes'),
    requested: route => route.meta.kubernetesSection as string | undefined,
  },
  docker: {
    key: 'docker',
    base: '/containers/docker',
    label: 'docker.resources',
    sections: dockerSections,
    owns: under('/containers/docker'),
    requested: route => route.meta.dockerSection as string | undefined,
  },
}

// Menu entries whose workspace opens by its sections rather than one code:
// the sidebar, the dynamic route meta and the router guard read this map.
export const menuSectionGroups: Partial<Record<string, SectionGroup['key']>> = {
  'assets.inventory': 'inventory',
  'assets.sync': 'sync',
}

// Sections of the group that the user may read, and the one to show: the
// requested section when readable, otherwise the group's default section
// when readable, otherwise the first readable one.
function resolveSections(group: () => SectionGroup | undefined) {
  const auth = useAuthStore()
  const route = useRoute()
  const available = computed(() =>
    group()?.sections.filter(section => canOpenSection(section, auth.permissions)) ?? [],
  )
  const active = computed(() => {
    const current = group()
    if (!current) return undefined
    const requested = current.requested(route)
    if (requested) return available.value.find(section => section.key === requested)?.key
    return available.value.find(section => section.key === current.defaultSection)?.key ?? available.value[0]?.key
  })
  return { available, active }
}

export function useSections(group: SectionGroup) {
  return resolveSections(() => group)
}

// The section group that owns the current route, if any.
export function useSectionNav() {
  const route = useRoute()
  const group = computed(() => Object.values(sectionGroups).find(candidate => candidate.owns(route.path)))
  return { group, ...resolveSections(() => group.value) }
}
