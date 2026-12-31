import { defineComponent, nextTick } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import enUS from '@/locales/en-US.json'
import zhCN from '@/locales/zh-CN.json'
import { useAuthStore } from '@/stores/auth'
import type { MeUser } from '@/types/api'
import type { AssetFamily, AssetKey, RelatedGroup, RelatedResponse } from '@/types/assets'
import { BizError } from '@/utils/http-error'
import AssetRelated from '../AssetRelated.vue'

const READ = 'assets:resource:read'
type Locale = 'en-US' | 'zh-CN'

function group(extra: Partial<RelatedGroup>): RelatedGroup {
  return { relation: 'R1', group: 'R1.rev', name: 'instances', direction: 'reverse', class: 'reverse', target_family: 'instance', capability: 'supported', status: 'ok', total: 0, unknown_candidates: 0, items: [], drill_down: null, ...extra }
}
function vpcRelated(key: AssetKey = 'aws:vpc:9', name = 'web'): RelatedResponse {
  return {
    as_of: '2026-12-31T10:00:00.123456Z', asset_key: key,
    groups: [
      group({ relation: 'R9', group: 'R9.rev', name: 'subnets', target_family: 'subnet', total: 1, items: [{ visible: true, ref: 'subnet-1', asset_key: 'aws:subnet:3', name: 'private-a', provider: 'aws', region: 'eu-west-1' }] }),
      group({ total: 25, items: [
        { visible: true, ref: 'i-1', asset_key: 'aws:instance:42', name, provider: 'aws', region: 'eu-west-1', native_status: 'running' },
        { visible: true, ref: 'i-2', asset_key: 'aws:instance:43', name: 'api', provider: 'aws', region: 'eu-west-1' },
      ], drill_down: { related_to: key, relation: 'R1.rev' } }),
      group({ relation: 'R5', group: 'R5.rev', name: 'databases', target_family: 'database', status: 'partial', total: 21, unknown_candidates: 2 }),
      group({ relation: 'R8', group: 'R8.rev', name: 'firewalls', target_family: 'firewall', status: 'empty', total: 0 }),
    ],
  }
}
function instanceRelated(): RelatedResponse {
  return {
    as_of: '2026-12-31T10:00:00.123456Z', asset_key: 'aws:instance:42',
    groups: [group({ relation: 'R1', group: 'R1', name: 'vpc', direction: 'forward', class: 'source_owned', target_family: 'vpc', total: 1, items: [{ visible: false, ref: 'vpc-hidden' }] })],
  }
}
function deferred<T>() { let resolve!: (value: T) => void; let reject!: (reason: Error) => void; const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }

const Blank = defineComponent({ template: '<div />' })
function makeRouter(): Router {
  return createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: Blank },
    { path: '/assets/inventory/:rest(.*)*', component: Blank },
    { path: '/assets/:segment/:id', component: Blank },
  ] })
}
const stubs = {
  'a-card': { props: ['title'], template: '<section data-testid="asset-related"><h3>{{ title }}</h3><slot/></section>' },
  'a-spin': { template: '<div><slot/></div>' },
  'a-alert': { props: ['message'], template: '<p role="alert">{{ message }}</p>' },
}
const mounted: VueWrapper[] = []
async function setup(props: { family: AssetFamily; assetKey: AssetKey }, getRelated = vi.fn().mockResolvedValue(vpcRelated()), locale: Locale = 'en-US') {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'en-US', messages: { 'en-US': enUS, 'zh-CN': zhCN } })
  const router = makeRouter()
  await router.push('/')
  await router.isReady()
  const wrapper = mount(AssetRelated, { props, global: { plugins: [i18n, router], provide: { assetsResourceApi: { getRelated } }, stubs } })
  mounted.push(wrapper)
  return { wrapper, getRelated, router, i18n }
}
const rows = (wrapper: VueWrapper) => wrapper.findAll('[data-group]')
function signIn(id: number, codes: string[] = [READ]) {
  const auth = useAuthStore()
  auth.setUser({ id, username: `user-${id}` } as MeUser)
  auth.setPermissions(codes)
}

beforeEach(() => { setActivePinia(createPinia()); signIn(1) })
afterEach(() => { mounted.splice(0).forEach(wrapper => wrapper.unmount()) })

describe('related card', () => {
  it('renders one row per group in response order with real group names in both locales', async () => {
    const { wrapper, getRelated, i18n } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' })
    await flushPromises()
    expect(getRelated).toHaveBeenCalledOnce()
    expect(getRelated).toHaveBeenCalledWith('vpc', 'aws:vpc:9')
    expect(rows(wrapper).map(row => row.attributes('data-group'))).toEqual(['R9.rev', 'R1.rev', 'R5.rev', 'R8.rev'])
    expect(wrapper.get('h3').text()).toBe('Related')
    expect(rows(wrapper).map(row => row.get('[data-group-name]').text())).toEqual(['Subnets', 'Instances', 'Databases', 'Firewalls'])
    expect(rows(wrapper)[2]!.text()).toContain('At least 21 (some rows not collected yet)')
    expect(rows(wrapper)[3]!.text()).toContain('None')
    expect(rows(wrapper)[1]!.text()).toContain('23 more')
    i18n.global.locale.value = 'zh-CN'
    await nextTick()
    expect(wrapper.get('h3').text()).toBe('关联资源')
    expect(rows(wrapper).map(row => row.get('[data-group-name]').text())).toEqual(['子网', '实例', '数据库', '防火墙'])
    expect(rows(wrapper)[2]!.text()).toContain('至少 21 个（部分记录尚未采集）')
    expect(rows(wrapper)[3]!.text()).toContain('无')
    expect(rows(wrapper)[1]!.text()).toContain('还有 23 个')
  })

  it('links visible items to their plural detail path and navigates there', async () => {
    const { wrapper, router } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' })
    await flushPromises()
    const links = rows(wrapper)[1]!.findAll('[data-item] a')
    expect(links.map(link => link.attributes('href'))).toEqual(['/assets/instances/aws:instance:42', '/assets/instances/aws:instance:43'])
    expect(rows(wrapper)[0]!.get('[data-item] a').attributes('href')).toBe('/assets/subnets/aws:subnet:3')
    await links[0]!.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/assets/instances/aws:instance:42')
  })

  it('renders placeholders with their ref and no link', async () => {
    const { wrapper } = await setup({ family: 'instance', assetKey: 'aws:instance:42' }, vi.fn().mockResolvedValue(instanceRelated()))
    await flushPromises()
    const item = rows(wrapper)[0]!.get('[data-item]')
    expect(item.text()).toContain('Not visible or not collected')
    expect(item.text()).toContain('vpc-hidden')
    expect(item.find('a').exists()).toBe(false)
    expect(rows(wrapper)[0]!.get('[data-group-name]').text()).toBe('VPC')
  })

  it('links "{n} more" to the exact drill-down list URL', async () => {
    const { wrapper, router } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' })
    await flushPromises()
    const more = rows(wrapper)[1]!.get('[data-testid="related-more"]')
    expect(more.text()).toBe('23 more')
    expect(more.attributes('href')).toBe('/assets/inventory/compute?related_to=aws:vpc:9&relation=R1.rev')
    await more.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/assets/inventory/compute')
    expect(router.currentRoute.value.query).toEqual({ related_to: 'aws:vpc:9', relation: 'R1.rev' })
    // Groups without a drill-down offer no such link.
    expect(wrapper.findAll('[data-testid="related-more"]')).toHaveLength(1)
  })

  it('shows load_failed in both locales without server text', async () => {
    const { wrapper } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' }, vi.fn().mockRejectedValue(new BizError(50001, 'raw server failure')))
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('Related resources could not be loaded')
    expect(wrapper.text()).not.toContain('raw server failure')
    const zh = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' }, vi.fn().mockRejectedValue(new Error('boom')), 'zh-CN')
    await flushPromises()
    expect(zh.wrapper.get('[role="alert"]').text()).toBe('关联资源加载失败')
  })
})

describe('guards generations and identity', () => {
  it('drops a slow response for an earlier key', async () => {
    const slow = deferred<RelatedResponse>()
    const getRelated = vi.fn().mockReturnValueOnce(slow.promise).mockResolvedValueOnce(vpcRelated('aws:vpc:2', 'second'))
    const { wrapper } = await setup({ family: 'vpc', assetKey: 'aws:vpc:1' }, getRelated)
    await wrapper.setProps({ assetKey: 'aws:vpc:2' })
    await flushPromises()
    slow.resolve(vpcRelated('aws:vpc:1', 'first')); await flushPromises()
    expect(getRelated).toHaveBeenCalledTimes(2)
    expect(getRelated).toHaveBeenLastCalledWith('vpc', 'aws:vpc:2')
    expect(wrapper.text()).toContain('second')
    expect(wrapper.text()).not.toContain('first')
  })

  it('drops a deferred success across a same-codes user swap, then loads once for the new user', async () => {
    const forA = deferred<RelatedResponse>()
    const getRelated = vi.fn().mockReturnValueOnce(forA.promise).mockResolvedValueOnce(vpcRelated('aws:vpc:9', 'for-b'))
    const { wrapper } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' }, getRelated)
    signIn(2)
    expect(rows(wrapper)).toHaveLength(0)
    await flushPromises()
    forA.resolve(vpcRelated('aws:vpc:9', 'for-a')); await flushPromises()
    expect(getRelated).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('for-b')
    expect(wrapper.text()).not.toContain('for-a')
  })

  it('drops a deferred error across a same-codes user swap', async () => {
    const forA = deferred<RelatedResponse>()
    const forB = deferred<RelatedResponse>()
    const getRelated = vi.fn().mockReturnValueOnce(forA.promise).mockReturnValueOnce(forB.promise)
    const { wrapper } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' }, getRelated)
    signIn(2)
    await flushPromises()
    forA.reject(new Error('late failure for A')); await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    forB.resolve(vpcRelated()); await flushPromises()
    expect(getRelated).toHaveBeenCalledTimes(2)
    expect(rows(wrapper)).toHaveLength(4)
  })

  it('clears synchronously with no request when resource read is removed', async () => {
    const { wrapper, getRelated } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' })
    await flushPromises()
    expect(rows(wrapper)).toHaveLength(4)
    useAuthStore().setPermissions([])
    await nextTick()
    expect(rows(wrapper)).toHaveLength(0)
    await flushPromises()
    expect(getRelated).toHaveBeenCalledOnce()
  })

  it('sends nothing on a signed-out mount even with codes present', async () => {
    useAuthStore().setUser(null)
    const { wrapper, getRelated } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' })
    await flushPromises()
    await wrapper.setProps({ assetKey: 'aws:vpc:2' }); await flushPromises()
    expect(getRelated).not.toHaveBeenCalled()
    expect(rows(wrapper)).toHaveLength(0)
  })

  it('stops calling after unmount', async () => {
    const pending = deferred<RelatedResponse>()
    const { wrapper, getRelated } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' }, vi.fn().mockReturnValue(pending.promise))
    wrapper.unmount(); mounted.splice(0)
    signIn(3)
    pending.resolve(vpcRelated()); await flushPromises()
    expect(getRelated).toHaveBeenCalledOnce()
  })

  it('sends nothing after logout', async () => {
    const { wrapper, getRelated } = await setup({ family: 'vpc', assetKey: 'aws:vpc:9' })
    await flushPromises()
    useAuthStore().reset()
    await nextTick()
    expect(rows(wrapper)).toHaveLength(0)
    await wrapper.setProps({ assetKey: 'aws:vpc:2' }); await flushPromises()
    expect(getRelated).toHaveBeenCalledOnce()
  })
})
