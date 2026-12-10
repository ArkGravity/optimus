import { readonly, ref } from 'vue'

const version = ref('')
let pending: Promise<void> | null = null

// Display form of the server build version: bare semantic versions gain a
// "v" prefix; tags such as "v0.1.4", "main-1bbb8fe" or "dev" are unchanged.
export function formatVersion(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  const value = raw.trim()
  return /^\d+\.\d+/.test(value) ? `v${value}` : value
}

// The unauthenticated health probe is the only endpoint that exposes the
// build version; it is a raw JSON body, not the business envelope.
async function load(): Promise<void> {
  try {
    const response = await fetch(`${import.meta.env.VITE_API_BASE_URL ?? '/api/v1'}/health`, {
      headers: { Accept: 'application/json' },
    })
    const body: unknown = await response.json()
    version.value = formatVersion((body as { version?: unknown } | null)?.version)
  } catch {
    version.value = ''
  }
}

export function useAppVersion() {
  if (!pending) pending = load()
  return readonly(version)
}

// Test seam: forget the cached probe.
export function resetAppVersion() {
  version.value = ''
  pending = null
}
