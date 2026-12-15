import { AUTH_STORAGE_KEY, parsePersistedAuth, useAuthStore } from './auth'

export interface AuthTabSyncOptions {
  /** Called when another tab signed out (or storage was cleared). */
  onSignedOut: () => void
  /** Called when another tab signed in as a different user. */
  onAccountChanged?: () => void
  target?: Window
}

/**
 * Keeps this tab's in-memory tokens in step with other tabs. The `storage`
 * event fires only in the tabs that did not write, so a rotation elsewhere is
 * adopted here before this tab could present the revoked refresh token, and a
 * sign-out elsewhere signs this tab out too. Returns an uninstall function.
 */
export function installAuthTabSync(opts: AuthTabSyncOptions): () => void {
  const target = opts.target ?? window
  const onAccountChanged = opts.onAccountChanged ?? (() => target.location.reload())
  const handler = (e: StorageEvent) => {
    // A null key means the whole storage area was cleared.
    if (e.key !== null && e.key !== AUTH_STORAGE_KEY) return
    const auth = useAuthStore()
    if (!auth.refreshToken) return
    const next = e.key === null ? null : parsePersistedAuth(e.newValue)
    if (!next?.refreshToken) {
      opts.onSignedOut()
      return
    }
    const nextUser = next.user?.id
    if (nextUser !== undefined && auth.user && nextUser !== auth.user.id) {
      onAccountChanged()
      return
    }
    if (next.refreshToken !== auth.refreshToken || (next.accessToken ?? null) !== auth.accessToken) {
      auth.setActiveTokens(next.accessToken ?? null, next.refreshToken)
    }
  }
  target.addEventListener('storage', handler)
  return () => target.removeEventListener('storage', handler)
}
