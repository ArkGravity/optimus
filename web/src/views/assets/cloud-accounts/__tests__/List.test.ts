/* eslint-disable vue/one-component-per-file, vue/require-prop-types */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import List from '../List.vue'
import { assetsScopeKey } from '../../scope'
import { permissionDirective } from '@/directives/permission'
import { useAssetsStore } from '@/stores/assets'
import { useAuthStore } from '@/stores/auth'
import { BizError } from '@/utils/http-error'

const knownKeys = new Set<string>()
vi.mock('@/hooks/useI18n', () => ({ useI18n: () => ({ t: (key: string, args?: { count?: number }) => args?.count === undefined ? key : `${key}:${args.count}`, te: (key: string) => knownKeys.has(key) }) }))
const { success, showError } = vi.hoisted(() => ({ success: vi.fn(), showError: vi.fn() }))
vi.mock('ant-design-vue', () => ({ message: { success, error: showError } }))

const row = {
  id: 3, name: 'prod', provider: 'aws' as const, cloudkey_id: 8, cloudkey_name: 'key-prod',
  regions_count: 2, enabled: true, last_sync_at: '2026-07-16T10:00:00Z', last_sync_status: 'success',
  created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
  limited: false as const, can_sync: true, can_manage: true,
}
function makeApi() {
  return {
    list: vi.fn().mockResolvedValue({ items: [row], total: 1 }),
    get: vi.fn().mockResolvedValue({ ...row, enabled_regions: ['eu-west-1'], description: '' }),
    create: vi.fn(), update: vi.fn(),
    remove: vi.fn().mockResolvedValue({ id: 3 }),
    triggerSync: vi.fn().mockResolvedValue({ queued: true, started_at: '2026-07-16T10:01:00Z' }),
  }
}
const ATable = defineComponent({
  props: ['columns', 'dataSource', 'loading'],
  setup(props, { slots }) {
    return () => h('div', { class: 'table-stub' }, (props.dataSource ?? []).map((record: unknown) =>
      h('div', { class: 'table-row' }, (props.columns ?? []).map((column: unknown) => slots.bodyCell?.({ column, record }))),
    ))
  },
})
const AInputSearch = defineComponent({
  name: 'AInputSearch', props: ['value'], emits: ['update:value', 'search', 'change'],
  setup() { return () => h('input', { class: 'search-stub' }) },
})
const ASelect = defineComponent({
  name: 'ASelect', props: ['value', 'options'], emits: ['update:value', 'change'],
  setup() { return () => h('div', { class: 'select-stub' }) },
})
const APagination = defineComponent({
  name: 'APagination', props: ['current', 'pageSize', 'total'], emits: ['change', 'showSizeChange'],
  setup() { return () => h('div', { class: 'pagination-stub' }) },
})
const stubs = {
  'a-card': { template: '<div><slot/></div>' },
  'a-input-search': AInputSearch, 'a-select': ASelect, 'a-tag': { template: '<span><slot/></span>' },
  'a-space': { template: '<div><slot/></div>' },
  'a-button': { props: ['disabled'], template: '<button :disabled="disabled"><slot/></button>' },
  'a-popconfirm': { emits: ['confirm'], template: '<span><slot/><button class="confirm-delete" @click="$emit(\'confirm\')">confirm</button></span>' },
  'a-table': ATable, 'a-pagination': APagination,
  PageHeader: { template: '<div><slot/></div>' },
  RouterLink: { props: ['to'], template: '<a class="router-link" :data-to="JSON.stringify(to)"><slot/></a>' },
  Form: true,
}

describe('CloudAccount List', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    success.mockClear()
    showError.mockClear()
    knownKeys.clear()
  })
  afterEach(() => { vi.useRealTimers() })

  function mountList(api: ReturnType<typeof makeApi>, permissions: string[]) {
    useAuthStore().setPermissions(permissions)
    return mount(List, {
      global: {
        provide: { assetsAccountApi: api, [assetsScopeKey as symbol]: ref({ has_read_grant: true, families: [], can_create_account: true }) }, stubs,
        directives: { permission: permissionDirective },
      },
    })
  }

  it('loads and renders rows, then queues sync and tracks it in the assets store', async () => {
    vi.useFakeTimers()
    const api = makeApi()
    let resolveSync!: (value: { queued: boolean; started_at: string }) => void
    api.triggerSync.mockImplementationOnce(() => new Promise(resolve => { resolveSync = resolve }))
    const wrapper = mountList(api, ['assets:account:write'])
    await vi.runAllTicks(); await nextTick(); await nextTick()
    expect(api.list).toHaveBeenCalledWith({ page: 1, size: 20 })
    expect(wrapper.text()).toContain('prod')

    await wrapper.find('[data-testid="sync-3"]').trigger('click')
    await nextTick()
    expect(api.triggerSync).toHaveBeenCalledWith(3)
    expect(useAssetsStore().syncInFlight[3]).toBe(true)
    expect(success).not.toHaveBeenCalled()
    vi.advanceTimersByTime(30_000)
    expect(useAssetsStore().syncInFlight[3]).toBeUndefined()
    resolveSync({ queued: true, started_at: '2026-07-16T10:01:00Z' })
    await vi.runAllTicks(); await nextTick()
    expect(success).toHaveBeenCalledWith({ content: 'assets.account.sync_queued', key: 'assets-sync-queued', duration: 1.5 })
  })

  it.each([
    { name: 'the shared error.<code> text when the message key has no locale', known: ['error.43010'], shown: 'error.43010' },
    { name: 'the message key when the locale has it', known: ['assets.sync.unavailable', 'error.43010'], shown: 'assets.sync.unavailable' },
    { name: 'the server message when neither is localised', known: [], shown: 'sync unavailable for this account right now' },
  ])('localises a refused manual sync (43010) using $name', async ({ known, shown }) => {
    known.forEach(key => knownKeys.add(key))
    const api = makeApi()
    api.triggerSync.mockRejectedValueOnce(new BizError(43010, 'sync unavailable for this account right now', 'assets.sync.unavailable'))
    const wrapper = mountList(api, ['assets:account:write'])
    await flushPromises()
    await wrapper.find('[data-testid="sync-3"]').trigger('click')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith(shown)
  })

  it('reports delete cascade count and reloads the table', async () => {
    const api = makeApi()
    const wrapper = mountList(api, ['assets:account:delete'])
    await vi.waitFor(() => expect(wrapper.find('.confirm-delete').exists()).toBe(true))
    await wrapper.find('.confirm-delete').trigger('click')
    await nextTick(); await nextTick()
    expect(api.remove).toHaveBeenCalledWith(3)
    expect(success).toHaveBeenCalledWith('assets.account.deleted')
    expect(api.list).toHaveBeenCalledTimes(2)
  })

  it('hides write and delete actions without their respective permissions', async () => {
    const api = makeApi()
    const wrapper = mountList(api, [])
    await nextTick(); await nextTick()
    expect(wrapper.find('[data-testid="create-account"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="sync-3"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="edit-3"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="delete-3"]').exists()).toBe(false)
  })

  it('applies filters and pagination and loads account detail before editing', async () => {
    const api = makeApi()
    const wrapper = mountList(api, ['assets:account:write'])
    await vi.waitFor(() => expect(api.list).toHaveBeenCalledTimes(1))
    wrapper.findComponent(AInputSearch).vm.$emit('search', 'prod')
    await vi.waitFor(() => expect(api.list).toHaveBeenLastCalledWith({ page: 1, size: 20, q: 'prod' }))
    wrapper.findComponent(APagination).vm.$emit('change', 2)
    await vi.waitFor(() => expect(api.list).toHaveBeenLastCalledWith({ page: 2, size: 20, q: 'prod' }))
    await vi.waitFor(() => expect(wrapper.find('[data-testid="edit-3"]').exists()).toBe(true))
    await wrapper.find('[data-testid="edit-3"]').trigger('click')
    await vi.waitFor(() => expect(api.get).toHaveBeenCalledWith(3))
  })

  it('catches initial load failures and reports a local toast', async () => {
    const api = makeApi()
    api.list.mockRejectedValueOnce(new Error('offline'))
    mountList(api, [])
    await vi.waitFor(() => expect(showError).toHaveBeenCalledWith('network.error'))
  })
  describe('last sync link to the health view', () => {
    const syncCodes = ['assets:sync:read', 'assets:resource:read']
    async function lastSyncLink(account: Record<string, unknown>, permissions: string[]) {
      const api = makeApi()
      api.list.mockResolvedValue({ items: [account], total: 1 })
      const wrapper = mountList(api, permissions)
      await vi.waitFor(() => expect(wrapper.find('.table-row').exists()).toBe(true))
      return wrapper.find('[data-testid="last-sync-3"]')
    }

    it('is hidden for a limited row even with both sync codes', async () => {
      const link = await lastSyncLink({ id: 3, name: 'prod', provider: 'aws', limited: true, can_sync: true, can_manage: true }, syncCodes)
      expect(link.exists()).toBe(false)
    })

    it('is hidden for a manage-only full row', async () => {
      const link = await lastSyncLink({ ...row, can_manage: true, can_view_sync_history: false }, syncCodes)
      expect(link.exists()).toBe(false)
    })

    it('is hidden for a whole-account read without both sync codes', async () => {
      for (const permissions of [[], ['assets:sync:read'], ['assets:resource:read']]) {
        const link = await lastSyncLink({ ...row, can_view_sync_history: true }, permissions)
        expect(link.exists()).toBe(false)
      }
    })

    it('links a whole-account read with both codes to the health view filtered by account', async () => {
      const link = await lastSyncLink({ ...row, can_manage: false, can_view_sync_history: true }, syncCodes)
      expect(link.exists()).toBe(true)
      expect(JSON.parse(link.attributes('data-to')!)).toEqual({ path: '/assets/sync/runs', query: { view: 'health', account_id: '3' } })
    })
  })
  describe('round cell', () => {
    const syncCodes = ['assets:sync:read', 'assets:resource:read']
    const lastRound = { round_id: 41, state: 'partial', coverage: 0.5, started_at: '2026-12-25T09:00:00Z' }
    async function mountRow(account: Record<string, unknown>, permissions: string[]) {
      const api = makeApi()
      api.list.mockResolvedValue({ items: [account], total: 1 })
      const wrapper = mountList(api, permissions)
      await vi.waitFor(() => expect(wrapper.find('.table-row').exists()).toBe(true))
      return wrapper
    }

    it('scrolls wide tables and keeps the actions column in view', async () => {
      const wrapper = await mountRow(row, ['assets:account:write'])
      const table = wrapper.findComponent(ATable)
      const columns = table.props('columns') as { key: string; fixed?: string }[]
      expect(columns.at(-1)).toMatchObject({ key: 'actions', fixed: 'right' })
      expect((table.vm.$attrs as { scroll?: unknown }).scroll).toEqual({ x: 'max-content' })
    })

    it('omits the actions column for a read-only caller', async () => {
      const wrapper = await mountRow(row, [])
      const columns = wrapper.findComponent(ATable).props('columns') as { key: string }[]
      expect(columns.some(c => c.key === 'actions')).toBe(false)
    })

    it('keeps the actions column when the caller can delete only', async () => {
      const wrapper = await mountRow(row, ['assets:account:delete'])
      const columns = wrapper.findComponent(ATable).props('columns') as { key: string }[]
      expect(columns.some(c => c.key === 'actions')).toBe(true)
    })

    it('relabels the latest-run columns', async () => {
      const wrapper = await mountRow(row, [])
      const columns = wrapper.findComponent(ATable).props('columns') as { key: string; title: string }[]
      expect(columns.find(column => column.key === 'last_sync_at')?.title).toBe('assets.cloud_accounts.latest_run')
      expect(columns.find(column => column.key === 'last_sync_status')?.title).toBe('assets.cloud_accounts.latest_status')
    })

    // The server omits last_round unless the caller holds both sync codes and
    // reads the account whole; the component trusts that absence.
    it('trusts the API: no round cell when the payload omits last_round', async () => {
      const wrapper = await mountRow({ ...row, can_view_sync_history: true }, syncCodes)
      expect(wrapper.find('[data-testid="last-round-3"]').exists()).toBe(false)
      expect(wrapper.find('.table-row').text()).not.toContain('assets.sync_rounds.state.')
    })

    // A stale or leaked payload may still carry last_round: the link also
    // requires the history flag and both sync codes, like the health link.
    it('renders no round link for a full row carrying last_round when any prerequisite is missing', async () => {
      const cases: [Record<string, unknown>, string[]][] = [
        [{ ...row, can_view_sync_history: false, last_round: lastRound }, syncCodes],
        [{ ...row, last_round: lastRound }, syncCodes],
        [{ ...row, can_view_sync_history: true, last_round: lastRound }, ['assets:resource:read']],
        [{ ...row, can_view_sync_history: true, last_round: lastRound }, ['assets:sync:read']],
        [{ ...row, can_view_sync_history: true, last_round: lastRound }, []],
      ]
      for (const [account, permissions] of cases) {
        const wrapper = await mountRow(account, permissions)
        expect(wrapper.find('[data-testid="last-round-3"]').exists()).toBe(false)
        expect(wrapper.find('.table-row').text()).not.toContain('assets.sync_rounds.state.')
        wrapper.unmount()
      }
    })

    it('renders a dash, not the round link, for a limited row carrying a leaked last_round', async () => {
      const wrapper = await mountRow({ id: 3, name: 'prod', provider: 'aws', limited: true, can_sync: false, can_manage: false, last_round: lastRound }, syncCodes)
      expect(wrapper.find('[data-testid="last-round-3"]').exists()).toBe(false)
      expect(wrapper.find('.table-row').text()).not.toContain('assets.sync_rounds.state.')
    })

    it('shows state and coverage linking to the round drawer next to the health link', async () => {
      const wrapper = await mountRow({ ...row, can_manage: false, can_view_sync_history: true, last_round: lastRound }, syncCodes)
      const round = wrapper.get('[data-testid="last-round-3"]')
      expect(JSON.parse(round.attributes('data-to')!)).toEqual({ path: '/assets/sync/rounds', query: { round: '41' } })
      expect(round.text()).toContain('assets.sync_rounds.state.partial')
      expect(round.text()).toContain('50%')
      const health = wrapper.get('[data-testid="last-sync-3"]')
      expect(JSON.parse(health.attributes('data-to')!)).toEqual({ path: '/assets/sync/runs', query: { view: 'health', account_id: '3' } })
    })

    it('shows a dash for coverage when the round has none', async () => {
      const wrapper = await mountRow({ ...row, can_view_sync_history: true, last_round: { ...lastRound, state: 'planning_failed', coverage: null } }, syncCodes)
      const round = wrapper.get('[data-testid="last-round-3"]')
      expect(round.text()).toContain('assets.sync_rounds.state.planning_failed')
      expect(round.text()).toContain('—')
    })
  })
})
