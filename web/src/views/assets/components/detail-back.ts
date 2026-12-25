// A detail opened from Search records the search location in the history
// entry's state under this key, so the in-page Back can return to it.
export const searchFromState = 'assetsSearchFrom'

const SEARCH_PATH = '/assets/inventory/search'
const BASE = 'http://optimus.internal'

// searchReturnPath returns the recorded search location (path and query)
// only when it is this application's search section; anything else,
// including absolute or protocol-relative URLs, is ignored.
export function searchReturnPath(state: unknown): string | undefined {
  const raw = state && typeof state === 'object' ? (state as Record<string, unknown>)[searchFromState] : undefined
  if (typeof raw !== 'string' || !raw.startsWith('/')) return undefined
  try {
    const url = new URL(raw, BASE)
    if (url.origin !== BASE || url.pathname !== SEARCH_PATH) return undefined
    return `${url.pathname}${url.search}`
  } catch {
    return undefined
  }
}
