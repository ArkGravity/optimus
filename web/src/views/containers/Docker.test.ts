import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { dockerPermissions, dockerSections } from './sections'
import Docker from './Docker.vue'

async function setup(permissions: string[] = dockerPermissions) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setPermissions(permissions)
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/containers/docker', component: Docker },
    ...dockerSections.map(section => ({ path: `/containers/docker/${section.key}`, component: Docker, meta: { dockerSection: section.key } })),
  ] })
  await router.push('/containers/docker')
  await router.isReady()
  const wrapper = mount(Docker, { global: {
    plugins: [pinia, router], mocks: { $t: (key: string) => key },
    stubs: { Hosts: true, Images: true, Containers: true, Compose: true, 'a-empty': true },
  } })
  return { wrapper, router, auth }
}

describe('Docker page navigation', () => {
  it('gates the menu by environment read and the Compose section by compose read', () => {
    expect(dockerSections.map(section => section.key)).toEqual(['hosts', 'images', 'containers', 'compose'])
    expect(dockerPermissions).toEqual(['docker:environment:read'])
    expect(dockerSections.find(section => section.key === 'compose')?.permissions).toEqual(['docker:compose:read'])
  })

  it('lands on Hosts without changing the URL and follows the routed section', async () => {
    const { wrapper, router } = await setup()
    expect(wrapper.find('nav').exists()).toBe(false)
    expect(router.currentRoute.value.path).toBe('/containers/docker')
    expect(wrapper.findComponent({ name: 'Hosts' }).exists()).toBe(true)
    await router.push('/containers/docker/images')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Images' }).exists()).toBe(true)
    await router.push('/containers/docker/containers')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Containers' }).exists()).toBe(true)
    wrapper.unmount()
  })

  it('removes every section immediately when the read permission is revoked', async () => {
    const { wrapper, auth } = await setup(['docker:environment:read', 'docker:environment:write'])
    expect(wrapper.findComponent({ name: 'Hosts' }).exists()).toBe(true)
    auth.setPermissions(['docker:environment:write'])
    await flushPromises()
    expect(wrapper.findComponent({ name: 'Hosts' }).exists()).toBe(false)
    wrapper.unmount()
  })
})
