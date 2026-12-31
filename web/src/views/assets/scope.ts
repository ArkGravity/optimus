import { computed, inject, onBeforeUnmount, provide, ref, shallowRef, watch, type InjectionKey, type Ref } from 'vue'
import type { AssetsScopeApi } from '@/api/assets/scope'
import { useAuthStore } from '@/stores/auth'
import type { AssetsScopeSummary } from '@/types/assets'

// The workspace page (Inventory or Sync Center) owns the caller's scope
// summary; null means unknown (loading, failed or not yet fetched for the
// current identity).
export const assetsScopeKey: InjectionKey<Readonly<Ref<AssetsScopeSummary | null>>> = Symbol('assetsScope')

// The scope owner's request state. Consumers that need the summary to act
// (search, the network landing) gate on it and offer the retry after a
// failed lookup.
export interface AssetsScopeStatus {
  loading: Readonly<Ref<boolean>>
  failed: Readonly<Ref<boolean>>
  // Both reload the summary under a new generation.
  retry: () => void
  refresh: () => void
}
export const assetsScopeStatusKey: InjectionKey<AssetsScopeStatus> = Symbol('assetsScopeStatus')

interface Loaded { identity: string; summary: AssetsScopeSummary | null; failed: boolean }

// Loads the summary for the current identity and permission set and provides
// it, with its request state, to the workspace's sections. canOpen is the host
// page's access rule read from the auth store (resource read on Overview and
// Inventory, any Sync Center section there). Without a signed-in user or
// without that access the owner sends nothing, retry and refresh included,
// and its state is cleared at once.
export function provideAssetsScopeState(canOpen: () => boolean): { scope: Readonly<Ref<AssetsScopeSummary | null>>; status: AssetsScopeStatus } {
  const auth = useAuthStore()
  const scopeApi = inject<AssetsScopeApi>('assetsScopeApi')!
  // The summary belongs to one identity and permission set. A result is
  // exposed only while that identity is current, so it disappears at once
  // when the user or the codes change, before the reload starts.
  const identity = computed(() => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`)
  const eligible = computed(() => !!auth.user && canOpen())
  const loaded = shallowRef<Loaded | null>(null)
  const scope = computed(() => eligible.value && loaded.value?.identity === identity.value ? loaded.value.summary : null)
  const failed = computed(() => eligible.value && loaded.value?.identity === identity.value && loaded.value.failed)
  const loading = ref(false)
  const reload = () => { void load() }
  const status: AssetsScopeStatus = { loading, failed, retry: reload, refresh: reload }
  provide(assetsScopeKey, scope)
  provide(assetsScopeStatusKey, status)
  let generation = 0
  let alive = true

  // Drops every pending result and the request state.
  function invalidate() {
    generation++
    loaded.value = null
    loading.value = false
  }

  async function load() {
    if (!alive || !eligible.value) {
      invalidate()
      return
    }
    const token = ++generation
    const owner = identity.value
    const current = () => alive && token === generation && identity.value === owner
    loaded.value = null
    loading.value = true
    try {
      const summary = await scopeApi.get()
      if (current()) loaded.value = { identity: owner, summary, failed: false }
    } catch {
      // An unknown scope hides the notice and the create action; the lists
      // still surface their own request errors, and search and the network
      // section show the failure with a retry.
      if (current()) loaded.value = { identity: owner, summary: null, failed: true }
    } finally {
      if (current()) loading.value = false
    }
  }
  // Synchronous: any identity, permission or eligibility change drops the
  // pending result and the state at once, with no request.
  watch([identity, eligible], invalidate, { flush: 'sync' })
  // Batched: one load after the store has settled (sign-out and sign-in write
  // the user and the codes separately), only while eligible.
  watch([identity, eligible], () => { if (eligible.value) reload() })
  reload()
  onBeforeUnmount(() => { alive = false; generation++ })
  return { scope, status }
}

export function provideAssetsScope(canOpen: () => boolean): Readonly<Ref<AssetsScopeSummary | null>> {
  return provideAssetsScopeState(canOpen).scope
}
