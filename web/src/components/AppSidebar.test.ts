import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { Dropdown, Menu } from 'ant-design-vue'
import { describe, expect, it, vi } from 'vitest'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useMenuStore } from '@/stores/menu'
import AppSidebar from './AppSidebar.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
describe('container sidebar', () => {
  it('selects Kubernetes for resource URLs, exposes only two built-in children and prunes revoked entries', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const auth = useAuthStore()
    auth.setPermissions(['k8s:storage:read', 'docker:environment:read'])
    useMenuStore().setTree([{
      id: 1, code: 'containers', name: 'menu.containers_group', path: '/containers', component: '', icon: '', sort_order: 0, hidden: false,
      children: [
        { id: 2, code: 'containers.kubernetes', name: 'Kubernetes', path: '/containers/kubernetes', component: 'containers/Kubernetes', icon: '', sort_order: 0, hidden: false },
        { id: 3, code: 'containers.docker', name: 'Docker', path: '/containers/docker', component: 'containers/Docker', permission_code: 'docker:environment:read', icon: '', sort_order: 1, hidden: false },
      ],
    }])
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
    await router.push('/containers/kubernetes/storage')
    const wrapper = mount(AppSidebar, { props: { collapsed: false }, global: { plugins: [pinia, router], components: { AMenu: Menu }, mocks: { $t: (key: string) => key } } })
    await flushPromises()
    expect(wrapper.findAll('.ant-menu-item')).toHaveLength(2)
    expect(wrapper.get('.ant-menu-item-selected').text()).toBe('Kubernetes')
    expect(wrapper.text()).toContain('Docker')
    auth.setPermissions(['docker:environment:read'])
    await flushPromises()
    expect(wrapper.findAll('.ant-menu-item')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('Kubernetes')
    auth.setPermissions([])
    await flushPromises()
    expect(wrapper.find('.ant-menu-submenu').exists()).toBe(false)
    wrapper.unmount()
  })

  it('selects Inventory for asset detail URLs and hides it without an assets read permission', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const auth = useAuthStore()
    auth.setPermissions(['assets:resource:read'])
    useMenuStore().setTree([{
      id: 1, code: 'assets', name: 'menu.assets_group', path: '/assets', component: '', icon: '', sort_order: 0, hidden: false,
      children: [
        { id: 2, code: 'assets.inventory', name: 'menu.assets.inventory', path: '/assets/inventory', component: 'assets/Inventory', icon: '', sort_order: 1, hidden: false },
      ],
    }])
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
    await router.push('/assets/instances/aws:instance:7')
    const wrapper = mount(AppSidebar, { props: { collapsed: false }, global: { plugins: [pinia, router], components: { AMenu: Menu }, mocks: { $t: (key: string) => key } } })
    await flushPromises()
    expect(wrapper.get('.ant-menu-item-selected').text()).toBe('menu.assets.inventory')
    auth.setPermissions([])
    await flushPromises()
    expect(wrapper.find('.ant-menu-submenu').exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders seeded icons on top-level entries only and ignores unknown icon names', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAuthStore().setPermissions(['system:user:read'])
    useMenuStore().setTree([
      { id: 1, code: 'dashboard', name: 'menu.dashboard', path: '/dashboard', component: 'dashboard/Index', icon: 'dashboard', sort_order: 0, hidden: false },
      {
        id: 2, code: 'system', name: 'menu.system_group', path: '/system', component: '', icon: 'setting', sort_order: 1, hidden: false,
        children: [
          { id: 3, code: 'system.users', name: 'menu.system.users', path: '/system/users', component: 'system/users/List', permission_code: 'system:user:read', icon: 'setting', sort_order: 0, hidden: false },
        ],
      },
      { id: 4, code: 'custom', name: 'Custom', path: '/custom', component: 'custom/Index', icon: 'no-such-icon', sort_order: 2, hidden: false },
    ])
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
    await router.push('/system/users')
    const wrapper = mount(AppSidebar, { props: { collapsed: false }, global: { plugins: [pinia, router], components: { AMenu: Menu }, mocks: { $t: (key: string) => key } } })
    await flushPromises()
    expect(wrapper.findAll('.sidebar-menu .anticon-dashboard')).toHaveLength(1)
    expect(wrapper.findAll('.sidebar-menu .anticon-setting')).toHaveLength(1)
    expect(wrapper.get('.ant-menu-item-selected').text()).toBe('menu.system.users')
    wrapper.unmount()
  })

  it('switches theme and language from the account menu flyouts', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useMenuStore().setTree([])
    const app = useAppStore()
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
    await router.push('/dashboard')
    const wrapper = mount(AppSidebar, {
      props: { collapsed: false },
      attachTo: document.body,
      global: { plugins: [pinia, router], components: { AMenu: Menu, ADropdown: Dropdown, ASubMenu: Menu.SubMenu, AMenuItem: Menu.Item, AMenuDivider: Menu.Divider }, mocks: { $t: (key: string) => key } },
    })
    await wrapper.get('.user-card').trigger('click')
    await flushPromises()
    const accountMenu = wrapper.findAllComponents(Menu).find(menu => menu.classes().includes('account-menu'))
    expect(accountMenu).toBeTruthy()
    expect(document.body.textContent).toContain('common.theme')
    expect(document.body.textContent).toContain('common.language')
    accountMenu!.vm.$emit('click', { key: 'theme:dark' })
    accountMenu!.vm.$emit('click', { key: 'locale:zh-CN' })
    expect(app.theme).toBe('dark')
    expect(app.locale).toBe('zh-CN')
    accountMenu!.vm.$emit('click', { key: 'theme:system' })
    expect(app.theme).toBe('system')
    wrapper.unmount()
  })
})
