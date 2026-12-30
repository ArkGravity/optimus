// A detail opened from Search or Changes records that list's location in the
// history entry's state under this key, so the in-page Back can return to it.
export const searchFromState = 'assetsSearchFrom'

// The only lists a recorded return path may name.
const RETURN_PATHS = ['/assets/inventory/search', '/assets/inventory/changes']
const BASE = 'http://optimus.internal'

// detailReturnPath returns the recorded location (path and query) only when
// it is this application's search or changes section; anything else,
// including absolute or protocol-relative URLs, is ignored.
export function detailReturnPath(state: unknown): string | undefined {
  const raw = state && typeof state === 'object' ? (state as Record<string, unknown>)[searchFromState] : undefined
  if (typeof raw !== 'string' || !raw.startsWith('/')) return undefined
  try {
    const url = new URL(raw, BASE)
    if (url.origin !== BASE || !RETURN_PATHS.includes(url.pathname)) return undefined
    return `${url.pathname}${url.search}`
  } catch {
    return undefined
  }
}
