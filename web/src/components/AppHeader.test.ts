import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, expect, it, vi } from 'vitest'
import { useMenuStore } from '@/stores/menu'
import { resetAppVersion } from '@/hooks/useAppVersion'
import AppHeader from './AppHeader.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: { value: 'en-US' } }) }))

afterEach(() => {
  resetAppVersion()
  vi.unstubAllGlobals()
})

it('shows the active menu trail, server version and issue links', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ db: 'ok', version: '0.1.4' }) })))
  const pinia = createPinia()
  setActivePinia(pinia)
  useMenuStore().setTree([{
    id: 1, code: 'system', name: 'menu.system_group', path: '/system', component: '', icon: 'setting', sort_order: 0, hidden: false,
    children: [{ id: 2, code: 'system.users', name: 'menu.system.users', path: '/system/users', component: 'system/users/List', icon: '', sort_order: 0, hidden: false }],
  }])
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/system/users')
  const wrapper = mount(AppHeader, { global: { plugins: [pinia, router], mocks: { $t: (key: string) => key } } })
  await flushPromises()
  expect(wrapper.get('.trail-parent').text()).toBe('menu.system_group')
  expect(wrapper.get('.trail-current').text()).toBe('menu.system.users')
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
