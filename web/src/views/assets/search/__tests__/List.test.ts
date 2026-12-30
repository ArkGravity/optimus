import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Button, Checkbox, Input, InputNumber, Pagination, Select } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import { BizError } from '@/utils/http-error'
import type { AssetsScopeSummary, SearchFamily, SearchResponse, SearchRow } from '@/types/assets'
import type { SearchParams } from '@/api/assets/search'
import { assetsScopeKey } from '../../scope'
import { choose, listStubs, pending } from '../../components/__tests__/resource-list-contract'
import List from '../List.vue'

vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string) => key, te: (key: string) => key.startsWith('common.') }) }))

const allFamilies = ['database', 'firewall', 'instance', 'network']
const searchPath = '/assets/inventory/search'

function row(family: SearchFamily, id: number, extra: Partial<SearchRow> = {}): SearchRow {
  return {
    id, family, asset_key: `gcp:${family}:${id}` as SearchRow['asset_key'], provider: 'gcp', project_id: 'target-project',
    cloud_account_id: 7, cloud_account_name: 'account-seven', location_type: 'region', location: 'us-central1', region: 'us-central1', zone: '',
    native_id: `${family}-native-${id}`, native_status: 'READY', name: `${family}-name-${id}`, tags: { env: 'prod' },
    tags_observed_at: '2026-12-24T00:00:00Z', tag_status: 'observed', last_seen_at: '2026-12-24T00:00:00Z', deleted: false, ...extra,
  }
}
function response(family: SearchFamily, items: SearchRow[] = [row(family, 1)], match: SearchResponse['match'] = 'text', total = items.length): SearchResponse {
  return { items, total, match }
}

const mounted: VueWrapper[] = []
beforeEach(() => {
  vi.stubGlobal('matchMedia', vi.fn((media: string) => ({ matches: false, media, addListener: vi.fn(), removeListener: vi.fn() })))
})
afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

async function setup(options: {
  query?: Record<string, string>
  families?: string[] | null
  permissions?: string[]
  search?: ReturnType<typeof vi.fn>
  accountList?: ReturnType<typeof vi.fn>
} = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setPermissions(options.permissions ?? ['assets:resource:read', 'assets:account:read'])
  const scope = ref<AssetsScopeSummary | null>(options.families === null ? null : { has_read_grant: true, families: options.families ?? allFamilies, can_create_account: false })
  const search = options.search ?? vi.fn((params: SearchParams) => Promise.resolve(response(params.family)))
  const accountApi = { list: options.accountList ?? vi.fn().mockResolvedValue({ items: [{ id: 7, name: 'account-seven' }], total: 1 }) }
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: searchPath, component: { template: '<div />' } },
    ...['instances', 'databases', 'vpcs', 'subnets', 'firewalls'].map(path => ({ path: `/assets/${path}/:id`, name: `assets.${path}.detail`, component: { template: '<div />' } })),
  ] })
  await router.push({ path: searchPath, query: options.query ?? {} })
  await router.isReady()
  const remount = () => {
    const wrapper = mount(List, { attachTo: document.body, global: {
      plugins: [pinia, router],
      provide: { assetsSearchApi: { searchAssets: search }, assetsAccountApi: accountApi, [assetsScopeKey as symbol]: scope },
      components: { AInput: Input, ASelect: Select, AInputNumber: InputNumber, ACheckbox: Checkbox, APagination: Pagination, AButton: Button },
      stubs: { ...listStubs, 'a-alert': alertStub, 'a-tooltip': { template: '<span><slot/></span>' }, 'a-empty': { props: ['description'], template: '<p data-testid="empty">{{ description }}</p>' } },
    } })
    mounted.push(wrapper)
    return wrapper
  }
  const wrapper = remount()
  await flushPromises()
  return { wrapper, router, search, accountApi, scope, auth, remount }
}

// Renders the message, description and action slot like a-alert does.
const alertStub = { props: ['message', 'description'], template: '<div role="alert">{{ message }}<span v-if="description" class="alert-description">{{ description }}</span><slot name="action" /></div>' }

function families(search: ReturnType<typeof vi.fn>) {
  return search.mock.calls.map(call => (call[0] as SearchParams).family)
}

describe('asset search page', () => {
  it('requests and renders only the groups in the scope summary', async () => {
    const { wrapper, search } = await setup({ query: { q: 'web' }, families: ['network'] })
    expect(families(search).sort()).toEqual(['subnet', 'vpc'])
    expect(wrapper.find('[data-testid="group-vpc"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="group-subnet"]').exists()).toBe(true)
    for (const family of ['instance', 'database', 'firewall']) expect(wrapper.find(`[data-testid="group-${family}"]`).exists()).toBe(false)
    expect(search).toHaveBeenCalledWith({ family: 'vpc', q: 'web', page: 1, size: 10 })
  })

  it('waits for the scope summary and sends nothing without a criterion', async () => {
    const unknown = await setup({ query: { q: 'web' }, families: null })
    expect(unknown.search).not.toHaveBeenCalled()
    unknown.scope.value = { has_read_grant: true, families: ['instance'], can_create_account: false }
    await flushPromises()
    expect(families(unknown.search)).toEqual(['instance'])

    const empty = await setup()
    expect(empty.search).not.toHaveBeenCalled()
    expect(empty.wrapper.text()).toContain('assets.search.prompt')
  })

  it('renders groups in order and sends every structured filter and the chosen mode', async () => {
    const { wrapper, search } = await setup({ query: { q: '10.0.0.1', q_mode: 'text', provider: 'gcp', account_id: '7', region: 'us-central1', tag_key: 'env', tag_op: 'equals', tag_value: 'prod' } })
    expect(wrapper.findAll('[data-testid^="group-"]').map(node => node.attributes('data-testid'))).toEqual(['group-instance', 'group-database', 'group-vpc', 'group-subnet', 'group-firewall'])
    expect(search).toHaveBeenCalledWith({ family: 'instance', q: '10.0.0.1', q_mode: 'text', provider: 'gcp', account_id: 7, region: 'us-central1', tag_key: 'env', tag_op: 'equals', tag_value: 'prod', page: 1, size: 10 })
  })

  it('searches by tag key alone and never sends an equals operator without a value', async () => {
    const tagOnly = await setup({ query: { tag_key: 'env', tag_op: 'missing' }, families: ['instance'] })
    expect(tagOnly.search).toHaveBeenCalledWith({ family: 'instance', tag_key: 'env', tag_op: 'missing', page: 1, size: 10 })
    const incomplete = await setup({ query: { tag_key: 'env', tag_op: 'equals' }, families: ['instance'] })
    expect(incomplete.search).not.toHaveBeenCalled()
    expect(incomplete.wrapper.text()).toContain('assets.tags.op.value_required')
  })

  it('pages each group independently', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, params.page ?? 1)], 'text', 40)))
    const { wrapper } = await setup({ query: { q: 'web' }, search })
    search.mockClear()
    wrapper.get('[data-testid="group-vpc"]').getComponent(Pagination).vm.$emit('change', 2, 10)
    await flushPromises()
    expect(search).toHaveBeenCalledTimes(1)
    expect(search).toHaveBeenLastCalledWith({ family: 'vpc', q: 'web', page: 2, size: 10 })
    expect(wrapper.get('[data-testid="group-vpc"]').text()).toContain('vpc-native-2')
    expect(wrapper.get('[data-testid="group-instance"]').text()).toContain('instance-native-1')
    wrapper.get('[data-testid="group-instance"]').getComponent(Pagination).vm.$emit('change', 3, 50)
    await flushPromises()
    expect(search).toHaveBeenLastCalledWith({ family: 'instance', q: 'web', page: 1, size: 50 })
    expect(wrapper.get('[data-testid="group-vpc"]').text()).toContain('vpc-native-2')
  })

  it('drops a late response after a filter edit', async () => {
    const old = pending<SearchResponse>()
    const search = vi.fn().mockReturnValueOnce(old.promise).mockImplementation((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, 2, { native_id: `new-${params.q}` })])))
    const { wrapper, router } = await setup({ query: { q: 'old' }, families: ['instance'], search })
    await router.push({ path: searchPath, query: { q: 'new' } })
    await flushPromises()
    old.resolve(response('instance', [row('instance', 1, { native_id: 'stale-row' })], 'ip'))
    await flushPromises()
    expect(wrapper.text()).toContain('new-new')
    expect(wrapper.text()).not.toContain('stale-row')
    expect(wrapper.text()).not.toContain('assets.search.match.ip')
  })

  it('drops a late response after fast paging', async () => {
    const pages = new Map([[2, pending<SearchResponse>()], [3, pending<SearchResponse>()]])
    const search = vi.fn((params: SearchParams) => pages.get(params.page ?? 1)?.promise ?? Promise.resolve(response('instance', [row('instance', 1)], 'text', 40)))
    const { wrapper } = await setup({ query: { q: 'web' }, families: ['instance'], search })
    const pagination = wrapper.get('[data-testid="group-instance"]').getComponent(Pagination)
    pagination.vm.$emit('change', 2, 10)
    await flushPromises()
    pagination.vm.$emit('change', 3, 10)
    await flushPromises()
    pages.get(3)!.resolve(response('instance', [row('instance', 3, { native_id: 'page-three' })], 'text', 40)); await flushPromises()
    pages.get(2)!.resolve(response('instance', [row('instance', 2, { native_id: 'page-two' })], 'text', 40)); await flushPromises()
    expect(search).toHaveBeenLastCalledWith({ family: 'instance', q: 'web', page: 3, size: 10 })
    expect(wrapper.text()).toContain('page-three')
    expect(wrapper.text()).not.toContain('page-two')
  })

  it('drops late responses after browser Back', async () => {
    const first = pending<SearchResponse>()
    const second = pending<SearchResponse>()
    const search = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
      .mockImplementation(() => Promise.resolve(response('instance', [row('instance', 3, { native_id: 'after-back' })])))
    const { wrapper, router } = await setup({ query: { q: 'alpha' }, families: ['instance'], search })
    await router.push({ path: searchPath, query: { q: 'beta' } })
    await flushPromises()
    router.back()
    await flushPromises()
    await vi.waitFor(() => expect(search).toHaveBeenCalledTimes(3))
    await flushPromises()
    expect(search).toHaveBeenLastCalledWith({ family: 'instance', q: 'alpha', page: 1, size: 10 })
    first.resolve(response('instance', [row('instance', 1, { native_id: 'stale-alpha' })])); await flushPromises()
    second.resolve(response('instance', [row('instance', 2, { native_id: 'stale-beta' })])); await flushPromises()
    expect(wrapper.text()).toContain('after-back')
    expect(wrapper.text()).not.toContain('stale-alpha')
    expect(wrapper.text()).not.toContain('stale-beta')
  })

  it('reloads with a new generation when the identity or scope changes', async () => {
    const late = pending<SearchResponse>()
    const search = vi.fn().mockReturnValueOnce(late.promise).mockImplementation((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, 5, { native_id: 'fresh' })])))
    const { wrapper, auth, scope } = await setup({ query: { q: 'web' }, families: ['instance'], search })
    auth.setPermissions(['assets:resource:read'])
    await flushPromises()
    late.resolve(response('instance', [row('instance', 1, { native_id: 'old-identity' })])); await flushPromises()
    expect(wrapper.text()).not.toContain('old-identity')
    expect(wrapper.text()).toContain('fresh')
    scope.value = { has_read_grant: true, families: ['database'], can_create_account: false }
    await flushPromises()
    expect(wrapper.find('[data-testid="group-instance"]').exists()).toBe(false)
    expect(families(search).at(-1)).toBe('database')
  })

  it('shows the echoed match as a chip and never writes it to the URL', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, 1)], 'ip')))
    const { wrapper, router } = await setup({ families: ['instance'], search })
    const input = wrapper.get<HTMLInputElement>('[data-testid="search-q"] input, input[data-testid="search-q"]')
    await input.setValue('  10.0.0.1 ')
    await input.trigger('keydown', { key: 'Enter', keyCode: 13 })
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: '10.0.0.1' })
    expect(wrapper.get('[data-testid="search-match"]').text()).toContain('assets.search.match.ip')
    expect(router.currentRoute.value.fullPath).not.toContain('match')
    // Treat as text is the only way q_mode enters the URL.
    await wrapper.get('[data-testid="search-text-mode"] input, input[data-testid="search-text-mode"]').setValue(true)
    await wrapper.get('[data-testid="search-submit"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: '10.0.0.1', q_mode: 'text' })
    expect(search).toHaveBeenLastCalledWith({ family: 'instance', q: '10.0.0.1', q_mode: 'text', page: 1, size: 10 })
  })

  it('links rows, subnets included, through named detail routes; subnets also show network_ref', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, 9, params.family === 'subnet' ? { network_ref: 'projects/p/global/networks/shared' } : {})])))
    const { wrapper } = await setup({ query: { q: 'web' }, search })
    const routes: Record<string, string> = { instance: 'assets.instances.detail', database: 'assets.databases.detail', vpc: 'assets.vpcs.detail', subnet: 'assets.subnets.detail', firewall: 'assets.firewalls.detail' }
    for (const [family, name] of Object.entries(routes)) {
      const link = wrapper.get(`[data-testid="group-${family}"] [data-row="gcp:${family}:9"] a`)
      // The link records this search (query and paging) for the detail's Back.
      expect(JSON.parse(link.attributes('data-to')!)).toEqual({ name, params: { id: `gcp:${family}:9` }, state: { assetsSearchFrom: '/assets/inventory/search?q=web' } })
    }
    const subnet = wrapper.get('[data-testid="group-subnet"] [data-row="gcp:subnet:9"]')
    expect(subnet.findAll('a')).toHaveLength(1)
    expect(subnet.get('a').text()).toBe('subnet-native-9')
    expect(subnet.text()).toContain('projects/p/global/networks/shared')
  })

  it('uses a numeric account field without account read and never lists accounts', async () => {
    const { wrapper, accountApi, router } = await setup({ permissions: ['assets:resource:read'], families: ['instance'] })
    expect(wrapper.find('[data-testid="search-account"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="search-account-id"]').exists()).toBe(true)
    expect(accountApi.list).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="search-tag-key"] input, input[data-testid="search-tag-key"]').setValue('env')
    await wrapper.get('[data-testid="search-submit"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tag_key: 'env' })
  })

  it('lists accounts for account readers and applies the selected account', async () => {
    const { wrapper, accountApi, router } = await setup({ families: ['instance'] })
    expect(accountApi.list).toHaveBeenCalledWith({ page: 1, size: 100 })
    await wrapper.get('[data-testid="search-q"] input, input[data-testid="search-q"]').setValue('web')
    await choose(wrapper, 'search-account', 'account-seven')
    await wrapper.get('[data-testid="search-submit"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web', account_id: '7' })
  })

  it('keeps each group page and size in the URL and restores both after a detail round trip', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, params.page ?? 1)], 'text', 200)))
    const { wrapper, router, remount } = await setup({ query: { q: 'web' }, search })
    wrapper.get('[data-testid="group-instance"]').getComponent(Pagination).vm.$emit('change', 2, 10)
    await flushPromises()
    wrapper.get('[data-testid="group-vpc"]').getComponent(Pagination).vm.$emit('change', 1, 20)
    await flushPromises()
    wrapper.get('[data-testid="group-vpc"]').getComponent(Pagination).vm.$emit('change', 3, 20)
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web', instance_page: '2', vpc_page: '3', vpc_size: '20' })
    // Open a detail, which unmounts the workspace view, then go Back. A
    // second app keeps the router installed while the view is gone.
    mounted.push(mount({ template: '<div />' }, { global: { plugins: [router] } }))
    mounted.splice(mounted.indexOf(wrapper), 1)
    wrapper.unmount()
    await router.push({ name: 'assets.vpcs.detail', params: { id: 'gcp:vpc:3' } })
    router.back()
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe(searchPath))
    search.mockClear()
    const restored = remount()
    await flushPromises()
    expect(search).toHaveBeenCalledWith({ family: 'instance', q: 'web', page: 2, size: 10 })
    expect(search).toHaveBeenCalledWith({ family: 'vpc', q: 'web', page: 3, size: 20 })
    expect(search).toHaveBeenCalledWith({ family: 'database', q: 'web', page: 1, size: 10 })
    expect(restored.get('[data-testid="group-vpc"]').text()).toContain('vpc-native-3')
    expect(restored.get('[data-testid="group-instance"]').text()).toContain('instance-native-2')
    // A criterion edit drops every group page.
    await restored.get('[data-testid="search-q"] input, input[data-testid="search-q"]').setValue('api')
    await restored.get('[data-testid="search-submit"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'api' })
    expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ q: 'api', page: 1, size: 10 }))
  })

  it('shows a validation rejection once with its message key instead of a network error per group', async () => {
    const search = vi.fn((params: SearchParams) => params.q === '10.0.0.1/8'
      ? Promise.reject(new BizError(40002, 'cidr has host bits set', 'common.cidr_host_bits'))
      : params.family === 'vpc' ? Promise.reject(new Error('offline')) : Promise.resolve(response(params.family)))
    const { wrapper, router } = await setup({ query: { q: '10.0.0.1/8' }, search })
    expect(wrapper.findAll('[data-testid="search-query-error"]')).toHaveLength(1)
    // The translated server key is shown, not the generic fallback.
    expect(wrapper.get('[data-testid="search-query-error"]').text()).toContain('common.cidr_host_bits')
    expect(wrapper.get('[data-testid="search-query-error"]').text()).not.toContain('common.validation')
    expect(wrapper.get('[data-testid="search-query-error"]').text()).toContain('cidr has host bits set')
    expect(wrapper.text()).not.toContain('network.error')
    // Network failures stay on their own group.
    await router.push({ path: searchPath, query: { q: 'web' } })
    await flushPromises()
    expect(wrapper.find('[data-testid="search-query-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="search-group-error"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="group-vpc"]').text()).toContain('network.error')
  })

  it('retries failed groups when the unchanged query is submitted again', async () => {
    let failVpc = true
    const search = vi.fn((params: SearchParams) => params.family === 'vpc' && failVpc ? Promise.reject(new Error('offline')) : Promise.resolve(response(params.family)))
    const { wrapper, router } = await setup({ query: { q: 'web' }, search })
    expect(wrapper.get('[data-testid="group-vpc"]').text()).toContain('network.error')
    search.mockClear()
    failVpc = false
    await wrapper.get('[data-testid="search-submit"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web' })
    expect(families(search)).toEqual(['vpc'])
    expect(wrapper.get('[data-testid="group-vpc"]').text()).not.toContain('network.error')
    expect(wrapper.get('[data-testid="group-vpc"]').text()).toContain('vpc-native-1')
  })

  it('drops pending account options when the identity changes', async () => {
    const first = pending<{ items: Array<{ id: number; name: string }>; total: number }>()
    const accountList = vi.fn().mockReturnValueOnce(first.promise).mockResolvedValue({ items: [{ id: 8, name: 'account-eight' }], total: 1 })
    const { wrapper, auth } = await setup({ families: ['instance'], accountList })
    auth.setUser({ id: 2 } as Parameters<typeof auth.setUser>[0])
    await flushPromises()
    expect(accountList).toHaveBeenCalledTimes(2)
    first.resolve({ items: [{ id: 7, name: 'account-seven' }], total: 1 })
    await flushPromises()
    await wrapper.get('[data-testid="search-account"] .ant-select-selector').trigger('mousedown')
    await flushPromises()
    const labels = [...document.body.querySelectorAll('.ant-select-item-option')].map(node => node.textContent?.trim())
    expect(labels).toContain('account-eight')
    expect(labels).not.toContain('account-seven')
  })

  it.each([
    { name: 'a failed page-one group beside a paged group', query: { instance_page: '2' }, failed: { family: 'vpc', page: 1, size: 10 }, kept: { family: 'instance', page: 2, size: 10 } },
    { name: 'a size-only paged group', query: { instance_size: '20' }, failed: { family: 'vpc', page: 1, size: 10 }, kept: { family: 'instance', page: 1, size: 20 } },
    { name: 'a failed group on a later page', query: { vpc_page: '3', vpc_size: '20' }, failed: { family: 'vpc', page: 3, size: 20 }, kept: { family: 'instance', page: 1, size: 10 } },
  ] as Array<{ name: string; query: Record<string, string>; failed: { family: SearchFamily; page: number; size: number }; kept: { family: SearchFamily; page: number; size: number } }>)('retries only the failed group on unchanged submit, keeping paging, for $name', async ({ query, failed, kept }) => {
    let fail = true
    const search = vi.fn((params: SearchParams) => params.family === failed.family && fail ? Promise.reject(new Error('offline')) : Promise.resolve(response(params.family, [row(params.family, params.page ?? 1)], 'text', 200)))
    const { wrapper, router } = await setup({ query: { q: 'web', ...query }, families: ['instance', 'network'], search })
    expect(wrapper.get(`[data-testid="group-${failed.family}"]`).text()).toContain('network.error')
    search.mockClear()
    fail = false
    await wrapper.get('[data-testid="search-submit"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web', ...query })
    expect(search).toHaveBeenCalledTimes(1)
    expect(search).toHaveBeenCalledWith({ family: failed.family, q: 'web', page: failed.page, size: failed.size })
    expect(wrapper.get(`[data-testid="group-${failed.family}"]`).text()).not.toContain('network.error')
    expect(wrapper.get(`[data-testid="group-${failed.family}"]`).text()).toContain(`${failed.family}-native-${failed.page}`)
    expect(wrapper.get(`[data-testid="group-${kept.family}"]`).text()).toContain(`${kept.family}-native-${kept.page}`)
    const pagination = wrapper.get(`[data-testid="group-${kept.family}"]`).getComponent(Pagination)
    expect(pagination.props('current')).toBe(kept.page)
    expect(pagination.props('pageSize')).toBe(kept.size)
  })

  it('keeps unsent draft edits across paging without reloading account options', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, params.page ?? 1)], 'text', 200)))
    const { wrapper, router, accountApi } = await setup({ query: { q: 'web', provider: 'gcp' }, families: ['instance'], search })
    const input = wrapper.get<HTMLInputElement>('[data-testid="search-q"] input, input[data-testid="search-q"]')
    await input.setValue('new-draft')
    accountApi.list.mockClear()
    search.mockClear()
    wrapper.get('[data-testid="group-instance"]').getComponent(Pagination).vm.$emit('change', 2, 10)
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web', provider: 'gcp', instance_page: '2' })
    expect(search).toHaveBeenCalledTimes(1)
    expect(search).toHaveBeenCalledWith({ family: 'instance', q: 'web', provider: 'gcp', page: 2, size: 10 })
    expect(input.element.value).toBe('new-draft')
    expect(accountApi.list).not.toHaveBeenCalled()
    // A real criteria change replaces the draft and drops paging.
    await router.push({ path: searchPath, query: { q: 'other', provider: 'gcp' } })
    await flushPromises()
    expect(input.element.value).toBe('other')
    expect(accountApi.list).not.toHaveBeenCalled()
  })

  it('clamps a group page beyond its shrunken total and re-requests the last page', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, (params.page ?? 1) <= 1 ? [row(params.family, 1)] : [], 'text', 5)))
    const { wrapper, router } = await setup({ query: { q: 'web', instance_page: '2', vpc_page: '4', vpc_size: '20' }, families: ['instance', 'network'], search })
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web', vpc_size: '20' })
    expect(search).toHaveBeenCalledWith({ family: 'instance', q: 'web', page: 2, size: 10 })
    expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1 }))
    expect(search.mock.calls.filter(call => call[0].family === 'instance').at(-1)![0]).toEqual({ family: 'instance', q: 'web', page: 1, size: 10 })
    expect(search.mock.calls.filter(call => call[0].family === 'vpc').at(-1)![0]).toEqual({ family: 'vpc', q: 'web', page: 1, size: 20 })
    for (const family of ['instance', 'vpc']) {
      expect(wrapper.get(`[data-testid="group-${family}"]`).getComponent(Pagination).props('current')).toBe(1)
      expect(wrapper.get(`[data-testid="group-${family}"]`).text()).toContain(`${family}-native-1`)
    }
  })

  it('clamps to the last valid page rather than the first', async () => {
    const search = vi.fn((params: SearchParams) => Promise.resolve(response(params.family, [row(params.family, params.page ?? 1)], 'text', 25)))
    const { wrapper, router } = await setup({ query: { q: 'web', instance_page: '7' }, families: ['instance'], search })
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'web', instance_page: '3' })
    expect(search).toHaveBeenLastCalledWith({ family: 'instance', q: 'web', page: 3, size: 10 })
    expect(wrapper.get('[data-testid="group-instance"]').getComponent(Pagination).props('current')).toBe(3)
    expect(wrapper.get('[data-testid="group-instance"]').text()).toContain('instance-native-3')
  })
})
