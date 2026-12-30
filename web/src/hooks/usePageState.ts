import { getCurrentInstance, inject, watch, type InjectionKey, type Ref } from 'vue'
import type { PageState } from '@/stores/workspace'

export const pageStateKey: InjectionKey<PageState | undefined> = Symbol('page-state')

// Call only with explicitly approved navigation/filter fields, never form data.
export function usePageState(fields: Record<string, Ref>, prefix = 'controls') {
  const state = getCurrentInstance() ? inject(pageStateKey, undefined) : undefined
  if (!state) return
  for (const [name, field] of Object.entries(fields)) {
    const key = `${prefix}.${name}`
    if (Object.prototype.hasOwnProperty.call(state.values, key)) field.value = state.values[key]
    watch(field, value => { state.values[key] = value }, { deep: true, immediate: true, flush: 'sync' })
  }
}

// A page session restores the saved scroll offset while asynchronous content
// grows. A view that scrolls to an explicit target (a linked run) claims the
// scroll first, which ends that restoration for the current visit, so a late
// restore never moves the target out of view.
export interface PageScroll { claim(): void }
export const pageScrollKey: InjectionKey<PageScroll | undefined> = Symbol('page-scroll')

// useScrollClaim returns the claim of the enclosing page session; it does
// nothing outside one.
export function useScrollClaim(): () => void {
  const scroll = getCurrentInstance() ? inject(pageScrollKey, undefined) : undefined
  return () => scroll?.claim()
}
