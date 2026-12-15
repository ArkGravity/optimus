import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { Envelope, MeUser, TokenPair } from '@/types/api'
import { useWorkspaceStore } from './workspace'

/**
 * Error thrown by `_doRefresh` when the refresh call itself fails.
 * Callers (e.g. the axios interceptor in `api/client.ts`) inspect `status`
 * to decide whether to fire `onLogout`. The `__logoutFired` flag is set by
 * the first caller to act on a 401 so that concurrent awaiters sharing the
 * same rejected promise don't double-fire side effects.
 */
export class RefreshError extends Error {
  status: number
  __logoutFired?: boolean
  constructor(status: number, message: string) {
    super(message)
    this.name = 'RefreshError'
    this.status = status
  }
}

/** localStorage key of the persisted auth store (shared by every tab). */
export const AUTH_STORAGE_KEY = 'auth'
/** Web Lock name that serializes token refresh across tabs. */
export const AUTH_REFRESH_LOCK = 'optimus-auth-refresh'
/** A refresh that hangs must not hold the cross-tab lock forever. */
const REFRESH_TIMEOUT_MS = 20_000
/** Access tokens closer than this to expiry are not worth adopting. */
const ACCESS_EXPIRY_SKEW_MS = 10_000

/** Shape of the persisted auth state that matters for cross-tab sync. */
export interface PersistedAuth {
  accessToken?: string | null
  refreshToken?: string | null
  user?: { id?: number } | null
}

function authStorage(): Storage | null {
  try {
    return typeof window !== 'undefined' ? window.localStorage : null
  } catch {
    return null
  }
}

/** Parses a persisted auth value; null when absent or unreadable. */
export function parsePersistedAuth(raw: string | null): PersistedAuth | null {
  if (!raw) return null
  try {
    const v = JSON.parse(raw) as unknown
    return v && typeof v === 'object' ? (v as PersistedAuth) : null
  } catch {
    return null
  }
}

function readPersistedAuth(): PersistedAuth | null {
  return parsePersistedAuth(authStorage()?.getItem(AUTH_STORAGE_KEY) ?? null)
}

/**
 * Writes the token pair synchronously. The persistence plugin also writes on
 * state change, but only after the current tick; a tab waiting on the refresh
 * lock must see the rotated pair as soon as the lock is released.
 */
function persistTokens(access: string, refresh: string) {
  const storage = authStorage()
  if (!storage) return
  const current = readPersistedAuth() ?? {}
  storage.setItem(AUTH_STORAGE_KEY, JSON.stringify({ ...current, accessToken: access, refreshToken: refresh }))
}

/** Reads a JWT's exp claim (ms since epoch) without verifying it. */
function accessExpiry(token: string): number | null {
  const payload = token.split('.')[1]
  if (!payload) return null
  try {
    const b64 = payload.replace(/-/g, '+').replace(/_/g, '/')
    const claims = JSON.parse(atob(b64.padEnd(b64.length + ((4 - (b64.length % 4)) % 4), '='))) as { exp?: unknown }
    return typeof claims.exp === 'number' ? claims.exp * 1000 : null
  } catch {
    return null
  }
}

/**
 * Runs fn while holding the cross-tab refresh lock. Without the Web Locks API
 * (old browsers, tests) fn runs directly; the storage re-read in
 * refreshAcrossTabs still prevents most stale-token replays.
 */
function withRefreshLock<T>(fn: () => Promise<T>): Promise<T> {
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  if (locks?.request) return locks.request(AUTH_REFRESH_LOCK, fn) as Promise<T>
  return fn()
}

export const useAuthStore = defineStore('auth', () => {
  const accessToken = ref<string | null>(null)
  const refreshToken = ref<string | null>(null)
  const user = ref<MeUser | null>(null)
  const permissions = ref<string[]>([])

  const userLoaded = computed(() => user.value !== null)

  // Single-flight refresh promise shared across concurrent callers (axios
  // 401 interceptor + the upcoming SSE useLogStream). Lives in the store
  // rather than the client closure so the fetch-based SSE path can join the
  // same in-flight refresh as axios.
  let refreshing: Promise<TokenPair> | null = null

  function setActiveTokens(access: string | null, refresh: string | null) {
    accessToken.value = access
    refreshToken.value = refresh
  }
  function setUser(u: MeUser | null) {
    user.value = u
  }
  function setPermissions(codes: string[]) {
    permissions.value = codes
  }
  function reset() {
    useWorkspaceStore().reset()
    accessToken.value = null
    refreshToken.value = null
    user.value = null
    permissions.value = []
  }

  /**
   * Low-level refresh primitive. Uses raw `fetch` (no axios) so this never
   * recurses through `api/client.ts` interceptors. On non-OK responses
   * throws a `RefreshError` carrying the HTTP status; on success persists
   * the new pair via `setActiveTokens` and returns it.
   */
  async function _doRefresh(): Promise<TokenPair> {
    const rt = refreshToken.value
    if (!rt) throw new RefreshError(0, 'no refresh token')
    const baseURL = import.meta.env.VITE_API_BASE_URL ?? '/api/v1'
    const resp = await fetch(`${baseURL}/auth/refresh`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ refresh_token: rt }),
      signal: typeof AbortSignal.timeout === 'function' ? AbortSignal.timeout(REFRESH_TIMEOUT_MS) : undefined
    })
    if (!resp.ok) {
      throw new RefreshError(resp.status, `refresh failed: ${resp.status}`)
    }
    const body = (await resp.json()) as Envelope<TokenPair>
    if (body.code !== 0 || !body.data) {
      throw new RefreshError(resp.status, body.message || 'refresh envelope error')
    }
    const pair = body.data
    setActiveTokens(pair.access_token, pair.refresh_token)
    return pair
  }

  /**
   * Refresh under the cross-tab lock. Every tab keeps its own in-memory copy
   * of the pair, but the backend accepts each refresh token once and treats a
   * second use as replay, revoking every session of the user. So, holding
   * the lock, re-read the shared storage first: a session cleared elsewhere
   * means signed out; a pair rotated elsewhere is adopted (and used directly
   * when its access token is still valid) instead of replaying the revoked
   * one. The rotated pair is persisted before the lock is released.
   */
  async function refreshAcrossTabs(): Promise<TokenPair> {
    const stored = readPersistedAuth()
    if (stored) {
      const rt = stored.refreshToken ?? null
      if (!rt) throw new RefreshError(401, 'signed out in another tab')
      if (rt !== refreshToken.value) {
        const access = stored.accessToken ?? null
        setActiveTokens(access, rt)
        const exp = access ? accessExpiry(access) : null
        if (access && exp !== null && exp - Date.now() > ACCESS_EXPIRY_SKEW_MS) {
          return { access_token: access, refresh_token: rt, expires_at: new Date(exp).toISOString() }
        }
      }
    }
    const pair = await _doRefresh()
    persistTokens(pair.access_token, pair.refresh_token)
    return pair
  }

  /**
   * Single-flight wrapper. Concurrent callers receive the same in-flight
   * promise; the slot clears when the call settles so the next 401 burst
   * triggers a fresh refresh. Other tabs are serialized by the Web Lock.
   */
  async function refreshAccessTokenShared(): Promise<TokenPair> {
    if (!refreshing) {
      refreshing = withRefreshLock(refreshAcrossTabs).finally(() => { refreshing = null })
    }
    return refreshing
  }

  function _resetRefreshState() {
    refreshing = null
  }

  return {
    accessToken,
    refreshToken,
    user,
    permissions,
    userLoaded,
    setActiveTokens,
    setUser,
    setPermissions,
    reset,
    _doRefresh,
    refreshAccessTokenShared,
    _resetRefreshState
  }
}, {
  persist: {
    key: AUTH_STORAGE_KEY,
    storage: typeof window !== 'undefined' ? window.localStorage : undefined,
    pick: ['accessToken', 'refreshToken', 'user', 'permissions']
  }
})
