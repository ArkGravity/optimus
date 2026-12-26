import { inject, onBeforeUnmount, provide, ref, watch, type InjectionKey, type Ref } from 'vue'
import type { AssetsScopeApi } from '@/api/assets/scope'
import { useAuthStore } from '@/stores/auth'
import type { AssetsScopeSummary } from '@/types/assets'

// The workspace page (Inventory or Sync Center) owns the caller's scope
// summary; null means unknown (loading, failed or not yet fetched for the
// current identity).
export const assetsScopeKey: InjectionKey<Readonly<Ref<AssetsScopeSummary | null>>> = Symbol('assetsScope')

// The scope owner's request state. Consumers that need the summary to act
// (search) gate on it and offer the retry after a failed lookup.
export interface AssetsScopeStatus {
  loading: Readonly<Ref<boolean>>
  failed: Readonly<Ref<boolean>>
  retry: () => void
}
export const assetsScopeStatusKey: InjectionKey<AssetsScopeStatus> = Symbol('assetsScopeStatus')

// Loads the summary for the current identity and permission set and provides
// it, with its request state, to the workspace's sections.
export function provideAssetsScope(): Readonly<Ref<AssetsScopeSummary | null>> {
  const auth = useAuthStore()
  const scopeApi = inject<AssetsScopeApi>('assetsScopeApi')!
  const scope = ref<AssetsScopeSummary | null>(null)
  const loading = ref(false)
  const failed = ref(false)
  provide(assetsScopeKey, scope)
  provide(assetsScopeStatusKey, { loading, failed, retry: () => { void load() } })
  let generation = 0
  let alive = true

  async function load() {
    const token = ++generation
    const current = () => alive && token === generation
    scope.value = null
    failed.value = false
    loading.value = true
    try {
      const summary = await scopeApi.get()
      if (current()) scope.value = summary
    } catch {
      // An unknown scope hides the notice and the create action; the lists
      // still surface their own request errors, and search shows the failure
      // with a retry.
      if (current()) failed.value = true
    } finally {
      if (current()) loading.value = false
    }
  }
  // The summary belongs to one identity and permission set.
  watch([() => auth.permissions, () => auth.user?.id], () => { void load() }, { immediate: true })
  onBeforeUnmount(() => { alive = false; generation++ })
  return scope
}
