import { describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'

import type { MeApi } from '@/api/me'
import type { MeMenuNode, MeUser } from '@/types/api'
import { useAuthStore } from '@/stores/auth'
import { installGuards } from './guards'
import { staticRoutes } from './static-routes'

vi.mock('@/views/containers/Kubernetes.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/assets/Inventory.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/assets/SyncCenter.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/containers/Docker.vue', () => ({ default: { template: '<div />' } }))

const user = { id: 1, username: 'admin' } as MeUser
const dashboardMenu: MeMenuNode = {
  id: 1,
  code: 'dashboard',
  name: 'menu.dashboard',
  path: '/dashboard',
  component: 'dashboard/Index',
  icon: 'dashboard',
  sort_order: 0,
  hidden: false
}

function setup() {
  setActivePinia(createPinia())
  const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
  const meApi = {
    get: vi.fn().mockResolvedValue(user),
    menus: vi.fn().mockResolvedValue([dashboardMenu]),
    permissions: vi.fn().mockResolvedValue([])
  } as unknown as MeApi
  installGuards(router, meApi)
  return { router, meApi, auth: useAuthStore() }
}

describe('router guards', () => {
  it.each([
    ['/containers/kubernetes/nodes', 'k8s:cluster_resource:read'],
    ['/containers/kubernetes/namespaces', 'k8s:cluster_resource:read'],
    ['/containers/kubernetes/workloads', 'k8s:workload:read'],
    ['/containers/kubernetes/storage', 'k8s:storage:read'],
    ['/containers/kubernetes/configs', 'k8s:secret:read'],
    ['/containers/kubernetes/configs', 'k8s:config:read'],
    ['/assets/sync/accounts', 'assets:account:read'],
    ['/assets/inventory/compute', 'assets:resource:read'],
    ['/assets/inventory/network/vpcs', 'assets:resource:read'],
    ['/assets/inventory/network/subnets', 'assets:resource:read'],
    ['/assets/inventory/network/firewalls', 'assets:resource:read'],
    ['/assets/inventory/databases', 'assets:resource:read'],
  ])('checks direct resource URL %s with %s', async (path, permission) => {
    for (const allowed of [false, true]) {
      const { router, meApi, auth } = setup()
      auth.setActiveTokens('access', 'refresh')
      vi.mocked(meApi.permissions).mockResolvedValue(allowed ? [permission] : ['docker:environment:read'])
      await router.push(path)
      await router.isReady()
      expect(router.currentRoute.value.path).toBe(allowed ? path : '/403')
    }
  })
  it.each(['/containers/docker/hosts', '/containers/docker/images', '/containers/docker/containers'])('checks direct Docker URL %s with docker:environment:read', async path => {
    for (const allowed of [false, true]) {
      const { router, meApi, auth } = setup()
      auth.setActiveTokens('access', 'refresh')
      vi.mocked(meApi.permissions).mockResolvedValue(allowed ? ['docker:environment:read'] : ['docker:environment:write'])
      await router.push(path)
      await router.isReady()
      expect(router.currentRoute.value.path).toBe(allowed ? path : '/403')
    }
  })
  it('requires both docker:environment:read and docker:compose:read for the Compose section', async () => {
    const cases: Array<[string[], boolean]> = [
      [['docker:environment:read'], false],
      [['docker:compose:read'], false],
      [['docker:environment:read', 'docker:compose:read'], true],
    ]
    for (const [permissions, allowed] of cases) {
      const { router, meApi, auth } = setup()
      auth.setActiveTokens('access', 'refresh')
      vi.mocked(meApi.permissions).mockResolvedValue(permissions)
      await router.push('/containers/docker/compose')
      await router.isReady()
      expect(router.currentRoute.value.path).toBe(allowed ? '/containers/docker/compose' : '/403')
    }
  })
  it('guards the Compose application detail route like the Compose section', async () => {
    const cases: Array<[string[], boolean]> = [
      [['docker:compose:read'], false],
      [['docker:environment:read', 'docker:compose:read'], true],
    ]
    for (const [permissions, allowed] of cases) {
      const { router, meApi, auth } = setup()
      auth.setActiveTokens('access', 'refresh')
      vi.mocked(meApi.permissions).mockResolvedValue(permissions)
      await router.push('/containers/docker/compose/7?action=up')
      await router.isReady()
      expect(router.currentRoute.value.path).toBe(allowed ? '/containers/docker/compose/7' : '/403')
    }
  })
  it.each([false, true])('checks the old Kubernetes URL before compatibility navigation (allowed=%s)', async allowed => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    vi.mocked(meApi.permissions).mockResolvedValue(allowed ? ['k8s:workload:read'] : [])
    await router.push('/k8s/workloads?kind=pods#list')
    await router.isReady()
    expect(router.currentRoute.value.fullPath).toBe(allowed ? '/containers/kubernetes/workloads?kind=pods#list' : '/403')
  })
  it.each([
    { allowed: false, hasMenu: false },
    { allowed: false, hasMenu: true },
    { allowed: true, hasMenu: true },
  ])('guards legacy firewall URL before redirect (allowed=$allowed, hasMenu=$hasMenu)', async ({ allowed, hasMenu }) => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    vi.mocked(meApi.permissions).mockResolvedValue(allowed ? ['assets:resource:read'] : [])
    vi.mocked(meApi.menus).mockResolvedValue(hasMenu ? [{ ...dashboardMenu, id: 7, code: 'assets.firewalls', name: 'menu.assets.firewalls', path: '/assets/firewalls', component: 'assets/firewalls/List', permission_code: 'assets:resource:read' }] : [])
    await router.push('/assets/security-groups?provider=aws&page=2#rules')
    await router.isReady()
    if (allowed) {
      expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/network/firewalls?provider=aws&page=2#rules')
      expect(router.currentRoute.value.meta.permissionsAny).toEqual(['assets:resource:read'])
    } else expect(router.currentRoute.value.name).toBe('forbidden')
  })
  // Sync runs need assets:sync:read AND assets:resource:read (the server
  // checks both), on the section route and on its legacy URL alike.
  const syncCombos = [
    { codes: [], allowed: false },
    { codes: ['assets:sync:read'], allowed: false },
    { codes: ['assets:resource:read'], allowed: false },
    { codes: ['assets:sync:read', 'assets:resource:read'], allowed: true },
  ]
  it.each(syncCombos)('gates the sync runs section on every code ($codes)', async ({ codes, allowed }) => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    vi.mocked(meApi.permissions).mockResolvedValue(codes)
    await router.push('/assets/sync/runs')
    await router.isReady()
    expect(router.currentRoute.value.path).toBe(allowed ? '/assets/sync/runs' : '/403')
  })
  it.each(syncCombos)('gates the legacy sync runs URL on every code ($codes)', async ({ codes, allowed }) => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    vi.mocked(meApi.permissions).mockResolvedValue(codes)
    await router.push('/assets/sync-runs?status=failed')
    await router.isReady()
    expect(router.currentRoute.value.fullPath).toBe(allowed ? '/assets/sync/runs?status=failed' : '/403')
  })
  it.each([false, true])('checks the old cloud account URL before compatibility navigation (allowed=%s)', async allowed => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    vi.mocked(meApi.permissions).mockResolvedValue(allowed ? ['assets:account:read'] : [])
    await router.push('/assets/cloud-accounts?provider=gcp#accounts')
    await router.isReady()
    expect(router.currentRoute.value.fullPath).toBe(allowed ? '/assets/sync/accounts?provider=gcp#accounts' : '/403')
  })
  // Workspace bases come from /me/menus. Sync Center has no menu code, so
  // the guard opens a base only when one of its sections is readable.
  const assetsMenu: MeMenuNode = {
    id: 20, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: 'cloud-server', sort_order: 1, hidden: false,
    children: [
      { id: 21, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', permission_code: 'assets:resource:read', icon: '', sort_order: 1, hidden: false },
      { id: 22, code: 'assets.sync', name: 'menu.assets.sync_center', path: '/assets/sync', component: 'assets/SyncCenter', icon: '', sort_order: 2, hidden: false },
    ],
  }
  it.each([
    { codes: [], sync: false, inventory: false },
    { codes: ['assets:sync:read'], sync: false, inventory: false },
    { codes: ['assets:resource:read'], sync: false, inventory: true },
    { codes: ['assets:account:read'], sync: true, inventory: false },
    { codes: ['assets:sync:read', 'assets:resource:read'], sync: true, inventory: true },
  ])('opens a workspace base only with a readable section ($codes)', async ({ codes, sync, inventory }) => {
    for (const [path, allowed] of [['/assets/sync', sync], ['/assets/inventory', inventory]] as const) {
      const { router, meApi, auth } = setup()
      auth.setActiveTokens('access', 'refresh')
      vi.mocked(meApi.permissions).mockResolvedValue(codes)
      vi.mocked(meApi.menus).mockResolvedValue([dashboardMenu, assetsMenu])
      await router.push(path)
      await router.isReady()
      // Inventory opens its default section; the Sync Center base stays.
      const landing = path === '/assets/inventory' ? '/assets/inventory/compute' : path
      expect(router.currentRoute.value.path, path).toBe(allowed ? landing : '/403')
    }
  })
  it('opens the inventory base on its default section by replace, keeping query and hash', async () => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    vi.mocked(meApi.permissions).mockResolvedValue(['assets:resource:read', 'assets:account:read'])
    vi.mocked(meApi.menus).mockResolvedValue([dashboardMenu, assetsMenu])
    await router.push('/assets/inventory/search')
    await router.isReady()
    const history = router.options.history
    const push = vi.spyOn(history, 'push')
    const replace = vi.spyOn(history, 'replace')
    await router.push('/assets/inventory?x=1#h')
    expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/compute?x=1#h')
    expect(push).not.toHaveBeenCalled()
    expect(replace).toHaveBeenCalledWith('/assets/inventory/compute?x=1#h', expect.anything())
    for (const base of ['/assets/inventory/', '/assets/inventory']) {
      await router.push(`${base}?y=2`)
      expect(router.currentRoute.value.fullPath).toBe('/assets/inventory/compute?y=2')
    }
    // The Sync Center base has no default section and stays where it is.
    await router.push('/assets/sync?z=3#s')
    expect(router.currentRoute.value.fullPath).toBe('/assets/sync?z=3#s')
  })
  it('sends an unauthenticated root visit to login', async () => {
    const { router, meApi } = setup()

    await router.push('/')
    await router.isReady()

    expect(router.currentRoute.value.name).toBe('login')
    expect(router.currentRoute.value.query.redirect).toBe('/dashboard')
    expect(meApi.get).not.toHaveBeenCalled()
  })

  it('bootstraps menus before resolving the post-login dashboard', async () => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')

    await router.push('/dashboard')
    await router.isReady()

    expect(router.currentRoute.value.name).toBe('dashboard')
    expect(meApi.get).toHaveBeenCalledOnce()
    expect(meApi.menus).toHaveBeenCalledOnce()
    expect(meApi.permissions).toHaveBeenCalledOnce()
  })

  it('restores dynamic routes after a reload with persisted user state', async () => {
    const { router, meApi, auth } = setup()
    auth.setActiveTokens('access', 'refresh')
    auth.setUser(user)

    await router.push('/dashboard')
    await router.isReady()

    expect(router.currentRoute.value.name).toBe('dashboard')
    expect(meApi.menus).toHaveBeenCalledOnce()
  })
})
