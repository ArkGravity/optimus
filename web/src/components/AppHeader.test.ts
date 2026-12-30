import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { useMenuStore } from '@/stores/menu'
import { useAuthStore } from '@/stores/auth'
import { resetAppVersion } from '@/hooks/useAppVersion'
import { permissionDirective } from '@/directives/permission'
import { staticRoutes } from '@/router/static-routes'
import AppHeader from './AppHeader.vue'

vi.mock('@/views/assets/components/AssetDetail.vue', () => ({ default: { template: '<div />' } }))
// The locale is a real ref, as from vue-i18n, so components can watch it.
vi.mock('@/hooks/useI18n', async () => {
  const { ref } = await import('vue')
  const locale = ref('en-US')
  return { useI18n: () => ({ t: (key: string) => key, locale }) }
})

afterEach(() => {
  resetAppVersion()
  vi.unstubAllGlobals()
})

it('shows the page name, server version and issue links', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '0.1.4' }) })))
  const pinia = createPinia()
  setActivePinia(pinia)
  useMenuStore().setTree([{
    id: 1, code: 'system', name: 'menu.system_group', path: '/system', component: '', icon: 'setting', sort_order: 0, hidden: false,
    children: [{ id: 2, code: 'system.users', name: 'menu.system.users', path: '/system/users', component: 'system/users/List', icon: '', sort_order: 0, hidden: false }],
  }])
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/system/users')
  const wrapper = mount(AppHeader, { global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } } })
  await flushPromises()
  expect(wrapper.get('.page-title').text()).toBe('menu.system.users')
  expect(wrapper.find('.section-tabs').exists()).toBe(false)
  expect(wrapper.get('.version').text()).toBe('v0.1.4')
  const links = wrapper.findAll('a.header-link').map(link => link.attributes('href'))
  expect(links).toEqual([
    'https://github.com/ArkGravity/optimus/blob/main/docs/README.md',
    'https://github.com/ArkGravity/optimus/issues',
  ])
  expect(wrapper.findAll('a.header-link')[1]!.text()).toBe('common.submit_issue')
  expect(wrapper.findAll('a.header-link').every(link => link.attributes('rel') === 'noopener noreferrer')).toBe(true)
  wrapper.unmount()
})

async function mountAt(path: string, permissions: string[]) {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(permissions)
  useMenuStore().setTree([{
    id: 1, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: '', sort_order: 0, hidden: false,
    children: [{ id: 2, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', icon: '', sort_order: 0, hidden: false }],
  }])
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/assets/inventory/:section', component: { template: '<div />' }, meta: {} },
    { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
  ] })
  router.beforeEach(to => { to.meta.assetsSection = to.params.section })
  await router.push(path)
  const wrapper = mount(AppHeader, { global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } } })
  await flushPromises()
  return { wrapper, router }
}

it('replaces the page name with readable section tabs and navigates between them', async () => {
  const { wrapper, router } = await mountAt('/assets/inventory', ['assets:account:read', 'assets:resource:read', 'assets:sync:read'])
  expect(wrapper.find('.page-title').exists()).toBe(false)
  const tabs = wrapper.findAll('.section-tab')
  expect(tabs.map(tab => tab.text())).toEqual([
    'menu.assets.vpcs', 'menu.assets.firewalls',
    'menu.assets.instances', 'menu.assets.databases', 'menu.assets.search', 'menu.assets.changes',
  ])
  expect(wrapper.findAll('[aria-current="page"]').map(tab => tab.text())).toEqual(['menu.assets.vpcs'])
  await tabs[1]!.trigger('click')
  await flushPromises()
  expect(router.currentRoute.value.path).toBe('/assets/inventory/firewalls')
  expect(wrapper.get('.is-active').text()).toBe('menu.assets.firewalls')
  wrapper.unmount()
})

it('keeps the family tab active on asset detail pages and hides unreadable sections', async () => {
  const { wrapper } = await mountAt('/assets/instances/i-123', ['assets:resource:read'])
  expect(wrapper.findAll('.section-tab')).toHaveLength(6)
  expect(wrapper.get('[aria-current="page"]').text()).toBe('menu.assets.instances')
  wrapper.unmount()
})

// The real route table: a subnet detail has no section meta and no subnet
// section, so its Inventory tab is the VPC list it returns to.
it('highlights the Inventory VPC tab on a subnet detail in the real route table', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(['assets:resource:read'])
  useMenuStore().setTree([{
    id: 1, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: '', sort_order: 0, hidden: false,
    children: [{ id: 2, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', icon: '', sort_order: 0, hidden: false }],
  }])
  const router = createRouter({ history: createMemoryHistory(), routes: staticRoutes })
  await router.push('/assets/subnets/aws:subnet:5')
  expect(router.currentRoute.value.name).toBe('assets.subnets.detail')
  const wrapper = mount(AppHeader, { global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } } })
  await flushPromises()
  expect(wrapper.findAll('.section-tab')).toHaveLength(6)
  expect(wrapper.findAll('[aria-current="page"]').map(tab => tab.text())).toEqual(['menu.assets.vpcs'])
  wrapper.unmount()
})

it('falls back to the page name when no section is readable', async () => {
  const { wrapper } = await mountAt('/assets/inventory', [])
  expect(wrapper.find('.section-tabs').exists()).toBe(false)
  expect(wrapper.get('.page-title').text()).toBe('menu.assets.inventory')
  wrapper.unmount()
})

async function mountContainers(path: string, permissions: string[]) {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '' }) })))
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().setPermissions(permissions)
  useMenuStore().setTree([{
    id: 1, code: 'containers', name: 'menu.containers_group', path: '/containers', component: '', icon: '', sort_order: 0, hidden: false,
    children: [
      { id: 2, code: 'containers.kubernetes', name: 'menu.containers.kubernetes', path: '/containers/kubernetes', component: 'containers/Kubernetes', icon: '', sort_order: 0, hidden: false },
      { id: 3, code: 'containers.docker', name: 'menu.containers.docker', path: '/containers/docker', component: 'containers/Docker', icon: '', sort_order: 1, hidden: false },
    ],
  }])
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push(path)
  const wrapper = mount(AppHeader, { global: { plugins: [pinia, router], directives: { permission: permissionDirective }, mocks: { $t: (key: string) => key } } })
  await flushPromises()
  return wrapper
}

// Only the asset workspaces hide a single readable section; Kubernetes and
// Docker keep their one-tab switcher.
it.each([
  ['/containers/kubernetes', ['k8s:cluster:read'], ['menu.k8s.clusters']],
  ['/containers/docker/compose', ['docker:compose:read'], ['docker.sections.compose']],
])('keeps the single-section switcher on %s', async (path, permissions, tabs) => {
  const wrapper = await mountContainers(path, permissions)
  expect(wrapper.findAll('.section-tab').map(tab => tab.text())).toEqual(tabs)
  wrapper.unmount()
})

it('hides the switcher of an asset workspace with a single readable section', async () => {
  const { wrapper } = await mountAt('/assets/sync', ['assets:account:read'])
  expect(wrapper.find('.section-tabs').exists()).toBe(false)
  wrapper.unmount()
})
