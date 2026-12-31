import { describe, it, expect } from 'vitest'
import { buildViewResolver, flattenMenusToRoutes } from './dynamic-routes'
import type { MeMenuNode } from '@/types/api'
import menuContract from '@/test/fixtures/menu-contract.json'

const tree: MeMenuNode[] = [
  {
    id: 1, code: 'dashboard', name: 'menu.dashboard',
    path: '/dashboard', component: 'dashboard/Index',
    icon: 'dashboard', sort_order: 0, hidden: false
  },
  {
    id: 2, code: 'system', name: 'menu.system_group',
    path: '/system', component: '', icon: 'setting', sort_order: 1, hidden: false,
    children: [
      {
        id: 3, code: 'system.users', name: 'menu.system.users',
        path: '/system/users', component: 'system/users/List',
        icon: '', permission_code: 'system:user:read',
        sort_order: 0, hidden: false
      }
    ]
  }
]

describe('flattenMenusToRoutes', () => {
  it('resolves the asset workspaces and tags each with its section group', () => {
    const assets = menuContract.menus.filter(menu => menu.path.startsWith('/assets/'))
    expect(assets.map(menu => menu.path)).toEqual(['/assets/overview', '/assets/inventory', '/assets/sync'])
    const codes: Record<string, string> = { '/assets/overview': 'assets.overview', '/assets/inventory': 'assets.inventory', '/assets/sync': 'assets.sync' }
    const routes = flattenMenusToRoutes(assets.map((menu, i) => ({ id: i + 1, code: codes[menu.path]!, name: menu.path, ...menu, icon: '', sort_order: i, hidden: false, permission_code: menu.permission || undefined })), buildViewResolver())
    expect(routes.map(route => route.path)).toEqual(['/assets/overview', '/assets/inventory', '/assets/sync'])
    // The Overview is a plain page gated by resource read, with no sections.
    expect(routes[0]?.meta?.permission).toBe('assets:resource:read')
    expect(routes[0]?.meta?.sectionGroup).toBeUndefined()
    expect(routes[0]?.meta?.permissionsAny).toBeUndefined()
    expect(routes[1]?.meta?.permission).toBe('assets:resource:read')
    expect(routes[1]?.meta?.sectionGroup).toBe('inventory')
    expect(routes[1]?.meta?.permissionsAny).toBeUndefined()
    // The Sync Center carries no code; the guard opens it by its sections.
    expect(routes[2]?.meta?.permission).toBeUndefined()
    expect(routes[2]?.meta?.sectionGroup).toBe('sync')
    expect(routes[2]?.meta?.permissionsAny).toBeUndefined()
  })
  it('resolves the Docker workspace and gates it by the Docker read permission', () => {
    const docker = menuContract.menus.filter(menu => menu.path === '/containers/docker')
    const routes = flattenMenusToRoutes(docker.map((menu, i) => ({ id: i + 1, code: 'containers.docker', name: menu.path, ...menu, icon: '', sort_order: i, hidden: false, permission_code: menu.permission || undefined })), buildViewResolver())
    expect(routes.map(route => route.path)).toEqual(['/containers/docker'])
    expect(routes[0]?.meta?.permissionsAny).toEqual(['docker:environment:read'])
  })
  it('skips group nodes (empty component) and flattens leaves', () => {
    const components = new Map<string, () => Promise<unknown>>([
      ['dashboard/Index', async () => ({ default: {} })],
      ['system/users/List', async () => ({ default: {} })]
    ])
    const routes = flattenMenusToRoutes(tree, p => components.get(p))
    expect(routes.map(r => r.path).sort()).toEqual(['/dashboard', '/system/users'])
    const usersRoute = routes.find(r => r.path === '/system/users')!
    expect(usersRoute.name).toBe('system.users')
    expect(usersRoute.meta?.permission).toBe('system:user:read')
  })

  it('skips nodes whose component path has no loader (with warn)', () => {
    const components = new Map<string, () => Promise<unknown>>([
      ['dashboard/Index', async () => ({ default: {} })]
    ])
    const warns: string[] = []
    const routes = flattenMenusToRoutes(tree, p => components.get(p), msg => warns.push(msg))
    expect(routes.map(r => r.path)).toEqual(['/dashboard'])
    expect(warns.some(w => w.includes('system/users/List'))).toBe(true)
  })

  it('resolves the seeded Linux-cased observability component', () => {
    const component = 'observability/overview/Index'
    const path = '/observability/overview'
    const node = { id: 9, code: component, name: component, path, component, icon: '', sort_order: 0, hidden: false }
    const routes = flattenMenusToRoutes([node], buildViewResolver())
    expect(routes[0]?.path).toBe(path)
    expect(routes[0]?.meta?.permission).toBeUndefined()
  })
})
