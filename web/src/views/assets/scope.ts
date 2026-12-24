import type { InjectionKey, Ref } from 'vue'
import type { AssetsScopeSummary } from '@/types/assets'

// The inventory page owns the caller's scope summary; null means unknown
// (loading, failed or not yet fetched for the current identity).
export const assetsScopeKey: InjectionKey<Readonly<Ref<AssetsScopeSummary | null>>> = Symbol('assetsScope')
