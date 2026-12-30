import { describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'

import type { MeApi } from '@/api/me'
import { useAuthStore } from '@/stores/auth'
import { installGuards } from './guards'
import { staticRoutes } from './static-routes'
import { registerDynamicRoutes } from './dynamic-routes'
import menuContract from '@/test/fixtures/menu-contract.json'

vi.mock('@/views/assets/Inventory.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/assets/SyncCenter.vue', () => ({ default: { template: '<div />' } }))

describe('static asset routes', () => {
  it('keeps legacy list compatibility as a guarded navigation instead of an early redirect', () => {
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    const resolved = router.resolve('/assets/security-groups')
    expect(resolved.name).toBe('assets.security-groups.compatibility')
    expect(resolved.meta.permissionsAny).toEqual(['assets:resource:read'])
    expect(resolved.matched.at(-1)?.redirect).toBeUndefined()
    expect(resolved.matched.at(-1)?.beforeEnter).toBeTypeOf('function')
    // The legacy sync runs URL needs both codes, like its section.
    expect(router.resolve('/assets/sync-runs').meta.permissionsAll).toEqual(['assets:sync:read', 'assets:resource:read'])
    expect(router.resolve('/assets/inventory/sync-runs').meta.permissionsAll).toEqual(['assets:sync:read', 'assets:resource:read'])
    expect(router.resolve('/assets/sync/runs').meta.permissionsAll).toEqual(['assets:sync:read', 'assets:resource:read'])
    expect(router.resolve('/assets/sync/runs').meta.syncSection).toBe('runs')
    expect(router.resolve('/assets/sync/accounts').meta.permissionsAny).toEqual(['assets:account:read'])
  })
  // Accounts and sync runs moved from Inventory to the Sync Center; every old
  // URL checks the target section's codes first, then keeps query and hash.
  it.each([
    ['/assets/inventory/accounts', '/assets/sync/accounts', ['assets:account:read']],
    ['/assets/cloud-accounts', '/assets/sync/accounts', ['assets:account:read']],
    ['/assets/inventory/sync-runs', '/assets/sync/runs', ['assets:sync:read', 'assets:resource:read']],
    ['/assets/sync-runs', '/assets/sync/runs', ['assets:sync:read', 'assets:resource:read']],
  ])('redirects %s to %s with query and hash, only when permitted', async (from, to, codes) => {
    for (const granted of [codes, codes.slice(1), ['assets:resource:read']]) {
      setActivePinia(createPinia())
      const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
      const meApi = {
        get: vi.fn().mockResolvedValue({ id: 1, username: 'u' }),
        menus: vi.fn().mockResolvedValue([]),
        permissions: vi.fn().mockResolvedValue(granted),
      } as unknown as MeApi
      installGuards(router, meApi)
      useAuthStore().setActiveTokens('access', 'refresh')
      await router.push(`${from}?account_id=3&view=health#x`)
      await router.isReady()
      const allowed = codes.every(code => granted.includes(code))
      expect(router.currentRoute.value.fullPath, `${from} with ${granted.join(',')}`).toBe(allowed ? `${to}?account_id=3&view=health#x` : '/403')
    }
  })
  it('gates the inventory search section with resource read', () => {
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    const route = router.resolve('/assets/inventory/search')
    expect(route.name).toBe('assets.inventory.search')
    expect(route.meta.permissionsAny).toEqual(['assets:resource:read'])
    expect(route.meta.assetsSection).toBe('search')
  })
  it('gates the inventory changes section with resource read and keeps the vpcs landing', () => {
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    const route = router.resolve('/assets/inventory/changes')
    expect(route.name).toBe('assets.inventory.changes')
    expect(route.meta.permissionsAny).toEqual(['assets:resource:read'])
    expect(route.meta.assetsSection).toBe('changes')
    expect(router.resolve('/assets/inventory/vpcs').meta.assetsSection).toBe('vpcs')
  })
  it('resolves encoded server keys and legacy numeric IDs under each resource menu', () => {
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    for (const [path, family] of [['instances', 'instance'], ['vpcs', 'vpc'], ['databases', 'database'], ['firewalls', 'firewall']]) {
      for (const key of [`gcp:${family}:42`, `aws:${family}:9223372036854775807`, '42']) {
        const route = router.resolve(`/assets/${path}/${encodeURIComponent(key)}`)
        expect(route.name).toBe(`assets.${path}.detail`)
        expect(route.params.id).toBe(key)
        expect(route.meta.permission).toBe('assets:resource:read')
        expect(route.meta.menuName).toBeUndefined()
        const props = route.matched.at(-1)?.props.default
        if (path !== 'vpcs') {
          expect(typeof props).toBe('function')
          if (typeof props === 'function') expect(props({ ...route, name: route.name ?? undefined })).toEqual({ family, assetKey: key })
        }
      }
    }
  })

  it('resolves the subnet detail to the shared asset detail with resource read', () => {
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    for (const key of ['aws:subnet:5', '5']) {
      const route = router.resolve(`/assets/subnets/${key}`)
      expect(route.name).toBe('assets.subnets.detail')
      expect(route.meta.permission).toBe('assets:resource:read')
      expect(route.meta.menuName).toBeUndefined()
      const props = route.matched.at(-1)?.props.default
      expect(typeof props).toBe('function')
      if (typeof props === 'function') expect(props({ ...route, name: route.name ?? undefined })).toEqual({ family: 'subnet', assetKey: key })
    }
  })

  it('keeps the catch-all behind auth bootstrap instead of redirecting early', () => {
    const catchall = staticRoutes.find((route) => route.name === 'catchall')
    expect(catchall?.redirect).toBeUndefined()
    expect(catchall?.component).toBeDefined()
    expect(catchall?.meta?.public).not.toBe(true)
  })

  it('resolves the observability placeholder and sends removed URLs to the catch-all', () => {
    const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
    registerDynamicRoutes(router, menuContract.menus.map((menu, index) => ({
      id: index + 1, code: menu.path, name: menu.path, path: menu.path,
      component: menu.component, icon: '', permission_code: menu.permission || undefined,
      sort_order: index, hidden: false
    })))
    const route = router.resolve('/observability/overview')
    expect(route.name).toBe('/observability/overview')
    expect(route.meta.permission).toBeUndefined()
    expect(route.meta.public).not.toBe(true)
    for (const path of [
      '/observability/kubernetes', '/observability/dashboards', '/observability/datasources',
      '/delivery', '/delivery/overview',
      '/delivery/projects', '/delivery/projects/1', '/delivery/approvals', '/delivery/runs/1',
      '/credentials/http-credentials'
    ]) {
      expect(router.resolve(path).name).toBe('catchall')
    }
  })
})
