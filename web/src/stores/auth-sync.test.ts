import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { AUTH_STORAGE_KEY, useAuthStore } from './auth'
import { installAuthTabSync } from './auth-sync'

function emit(key: string | null, value: Record<string, unknown> | null) {
  window.dispatchEvent(new StorageEvent('storage', { key, newValue: value === null ? null : JSON.stringify(value) }))
}

describe('installAuthTabSync', () => {
  let onSignedOut: ReturnType<typeof vi.fn>
  let onAccountChanged: ReturnType<typeof vi.fn>
  let uninstall: () => void

  beforeEach(() => {
    setActivePinia(createPinia())
    onSignedOut = vi.fn()
    onAccountChanged = vi.fn()
    uninstall = installAuthTabSync({ onSignedOut, onAccountChanged })
  })
  afterEach(() => uninstall())

  function signedIn() {
    const auth = useAuthStore()
    auth.setActiveTokens('A1', 'R1')
    auth.setUser({ id: 1, username: 'a', email: '', display_name: '', avatar_url: '', status: 'enabled' })
    return auth
  }

  it('adopts tokens another tab rotated', () => {
    const auth = signedIn()
    emit(AUTH_STORAGE_KEY, { accessToken: 'A2', refreshToken: 'R2', user: { id: 1 } })
    expect(auth.accessToken).toBe('A2')
    expect(auth.refreshToken).toBe('R2')
    expect(onSignedOut).not.toHaveBeenCalled()
  })

  it('signs this tab out when another tab signed out', () => {
    signedIn()
    emit(AUTH_STORAGE_KEY, { accessToken: null, refreshToken: null })
    expect(onSignedOut).toHaveBeenCalledTimes(1)
  })

  it('signs this tab out when storage is cleared', () => {
    signedIn()
    emit(null, null)
    expect(onSignedOut).toHaveBeenCalledTimes(1)
  })

  it('reloads when another tab signed in as a different user', () => {
    const auth = signedIn()
    emit(AUTH_STORAGE_KEY, { accessToken: 'A9', refreshToken: 'R9', user: { id: 2 } })
    expect(onAccountChanged).toHaveBeenCalledTimes(1)
    expect(auth.refreshToken).toBe('R1')
  })

  it('ignores other keys and tabs that are signed out', () => {
    const auth = signedIn()
    emit('app', { accessToken: 'A2', refreshToken: 'R2' })
    expect(auth.refreshToken).toBe('R1')
    auth.reset()
    emit(AUTH_STORAGE_KEY, { accessToken: null, refreshToken: null })
    expect(onSignedOut).not.toHaveBeenCalled()
  })

  it('stops listening after uninstall', () => {
    const auth = signedIn()
    uninstall()
    emit(AUTH_STORAGE_KEY, { accessToken: 'A2', refreshToken: 'R2' })
    expect(auth.refreshToken).toBe('R1')
  })
})
