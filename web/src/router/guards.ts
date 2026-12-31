import type { Router } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useMenuStore } from '@/stores/menu'
import { usePermission } from '@/hooks/usePermission'
import { sectionGroups, type SectionGroup } from '@/hooks/useSectionNav'
import { anySectionOpen, canOpenSection } from '@/utils/section-access'
import { registerDynamicRoutes } from './dynamic-routes'
import type { MeApi } from '@/api/me'

export function installGuards(router: Router, meApi: MeApi) {
  let dynamicRoutesReady = false
  let removeDynamicRoutes: Array<() => void> = []

  router.beforeEach(async to => {
    if (to.meta?.public) return true

    const auth = useAuthStore()
    if (!auth.accessToken) {
      return { name: 'login', query: { redirect: to.fullPath } }
    }

    // Dynamic routes exist only in memory. Bootstrap them on the first
    // protected navigation after every page load, even when persisted auth
    // state already contains the user. Bootstrap again after logout resets
    // that user state so a different account receives its own menu routes.
    if (!dynamicRoutesReady || !auth.userLoaded) {
      try {
        const [user, menus, perms] = await Promise.all([meApi.get(), meApi.menus(), meApi.permissions()])
        auth.setUser(user)
        auth.setPermissions(perms)
        useMenuStore().setTree(menus)
        removeDynamicRoutes.forEach(remove => remove())
        removeDynamicRoutes = registerDynamicRoutes(router, menus)
        dynamicRoutesReady = true
        // Re-resolve by URL so a route initially matched by the catch-all can
        // land on the dynamic route that was just registered.
        return { path: to.path, query: to.query, hash: to.hash, replace: true }
      } catch {
        dynamicRoutesReady = false
        auth.reset()
        useMenuStore().reset()
        return { name: 'login', query: { redirect: to.fullPath } }
      }
    }

    const perm = to.meta?.permission as string | undefined
    if (perm && !usePermission().has(perm)) {
      return { name: 'forbidden' }
    }
    const permissionsAny = to.meta?.permissionsAny as string[] | undefined
    if (permissionsAny && !permissionsAny.some(permission => usePermission().has(permission))) {
      return { name: 'forbidden' }
    }
    const permissionsAll = to.meta?.permissionsAll as string[] | undefined
    if (permissionsAll && !permissionsAll.every(permission => usePermission().has(permission))) {
      return { name: 'forbidden' }
    }
    const sectionGroup = to.meta?.sectionGroup as SectionGroup['key'] | undefined
    if (sectionGroup && !anySectionOpen(sectionGroups[sectionGroup].sections, usePermission().has)) {
      return { name: 'forbidden' }
    }
    // A workspace base with a default section opens that section in place.
    const group = sectionGroup ? sectionGroups[sectionGroup] : undefined
    if (group?.defaultSection && to.path.replace(/\/+$/, '') === group.base) {
      const section = group.sections.find(item => item.key === group.defaultSection)
      if (section && canOpenSection(section, usePermission().has)) {
        return { path: `${group.base}/${section.key}`, query: to.query, hash: to.hash, replace: true }
      }
    }
    return true
  })
}
