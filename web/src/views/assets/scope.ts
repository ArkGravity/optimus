import type { InjectionKey, Ref } from 'vue'
import type { AssetsScopeSummary } from '@/types/assets'

// The inventory page owns the caller's scope summary; null means unknown
// (loading, failed or not yet fetched for the current identity).
export const assetsScopeKey: InjectionKey<Readonly<Ref<AssetsScopeSummary | null>>> = Symbol('assetsScope')

// The scope owner's request state. Consumers that need the summary to act
// (search) gate on it and offer the retry after a failed lookup.
export interface AssetsScopeStatus {
  loading: Readonly<Ref<boolean>>
  failed: Readonly<Ref<boolean>>
  retry: () => void
}
export const assetsScopeStatusKey: InjectionKey<AssetsScopeStatus> = Symbol('assetsScopeStatus')
