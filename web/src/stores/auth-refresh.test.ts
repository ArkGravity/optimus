import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { AUTH_REFRESH_LOCK, AUTH_STORAGE_KEY, RefreshError, useAuthStore } from './auth'
import { installMemoryStorage } from '@/test/memory-storage'

// A JWT-shaped token whose payload carries exp; the signature is irrelevant.
function jwt(expInSeconds: number, tag = 'x'): string {
  const b64 = (o: object) => btoa(JSON.stringify(o)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
  return `${b64({ alg: 'HS256' })}.${b64({ exp: Math.floor(Date.now() / 1000) + expInSeconds, tag })}.sig`
}

function store(state: Record<string, unknown>) {
  window.localStorage.setItem(AUTH_STORAGE_KEY, JSON.stringify(state))
}

function stored(): Record<string, unknown> {
  return JSON.parse(window.localStorage.getItem(AUTH_STORAGE_KEY) ?? 'null')
}

function okPair(access: string, refresh: string) {
  return new Response(JSON.stringify({ code: 0, message: 'ok', data: { access_token: access, refresh_token: refresh, expires_at: '' } }), { status: 200 })
}

function sentRefreshTokens(fetchMock: ReturnType<typeof vi.fn>): string[] {
  return fetchMock.mock.calls.map(c => JSON.parse((c[1] as RequestInit).body as string).refresh_token)
}

// A Web Locks stand-in that runs callbacks for the same name one at a time.
function installSerialLocks() {
  let chain: Promise<unknown> = Promise.resolve()
  const request = vi.fn((_name: string, fn: () => Promise<unknown>) => {
    const run = chain.then(() => fn())
    chain = run.then(() => undefined, () => undefined)
    return run
  })
  Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true })
  return request
}

describe('auth refresh across tabs', () => {
  let fetchMock: ReturnType<typeof vi.fn>

  beforeEach(() => {
    installMemoryStorage()
    setActivePinia(createPinia())
    fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    Reflect.deleteProperty(navigator, 'locks')
  })

  it('refreshes with its own token and persists the new pair before returning', async () => {
    const auth = useAuthStore()
    auth.setActiveTokens(jwt(-60), 'R1')
    store({ accessToken: auth.accessToken, refreshToken: 'R1', user: { id: 1 }, permissions: ['p'] })
    const fresh = jwt(900)
    fetchMock.mockResolvedValueOnce(okPair(fresh, 'R2'))

    const pair = await auth.refreshAccessTokenShared()

    expect(sentRefreshTokens(fetchMock)).toEqual(['R1'])
    expect(pair.refresh_token).toBe('R2')
    expect(auth.refreshToken).toBe('R2')
    // Written synchronously so a tab waiting on the lock reads the new pair.
    expect(stored()).toMatchObject({ accessToken: fresh, refreshToken: 'R2', user: { id: 1 }, permissions: ['p'] })
  })

  it('adopts a pair another tab already rotated instead of replaying its revoked token', async () => {
    const auth = useAuthStore()
    auth.setActiveTokens(jwt(-60), 'R1')
    const fresh = jwt(900)
    store({ accessToken: fresh, refreshToken: 'R2' })

    const pair = await auth.refreshAccessTokenShared()

    expect(fetchMock).not.toHaveBeenCalled()
    expect(pair).toMatchObject({ access_token: fresh, refresh_token: 'R2' })
    expect(auth.accessToken).toBe(fresh)
    expect(auth.refreshToken).toBe('R2')
  })

  it('refreshes with the rotated token when the adopted access token is also expired', async () => {
    const auth = useAuthStore()
    auth.setActiveTokens(jwt(-60), 'R1')
    store({ accessToken: jwt(-30), refreshToken: 'R2' })
    fetchMock.mockResolvedValueOnce(okPair(jwt(900), 'R3'))

    await auth.refreshAccessTokenShared()

    expect(sentRefreshTokens(fetchMock)).toEqual(['R2'])
    expect(auth.refreshToken).toBe('R3')
    expect(stored()).toMatchObject({ refreshToken: 'R3' })
  })

  it('fails as signed out when another tab cleared the session', async () => {
    const auth = useAuthStore()
    auth.setActiveTokens(jwt(-60), 'R1')
    store({ accessToken: null, refreshToken: null })

    const err = await auth.refreshAccessTokenShared().catch(e => e)

    expect(err).toBeInstanceOf(RefreshError)
    expect((err as RefreshError).status).toBe(401)
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('runs the refresh inside the shared Web Lock', async () => {
    const request = installSerialLocks()
    const auth = useAuthStore()
    auth.setActiveTokens(jwt(-60), 'R1')
    fetchMock.mockResolvedValueOnce(okPair(jwt(900), 'R2'))

    await auth.refreshAccessTokenShared()

    expect(request).toHaveBeenCalledTimes(1)
    expect(request).toHaveBeenCalledWith(AUTH_REFRESH_LOCK, expect.any(Function))
  })

  it('lets two tabs holding the same refresh token rotate it only once', async () => {
    installSerialLocks()
    const tabA = useAuthStore(createPinia())
    const tabB = useAuthStore(createPinia())
    const expired = jwt(-60)
    tabA.setActiveTokens(expired, 'R1')
    tabB.setActiveTokens(expired, 'R1')
    store({ accessToken: expired, refreshToken: 'R1' })
    const fresh = jwt(900)
    // The backend accepts R1 once; presenting it again is a replay.
    fetchMock.mockImplementation(async (_url: string, init: RequestInit) => {
      const rt = JSON.parse(init.body as string).refresh_token
      return rt === 'R1' && fetchMock.mock.calls.length === 1
        ? okPair(fresh, 'R2')
        : new Response('{}', { status: 401 })
    })

    const [a, b] = await Promise.all([tabA.refreshAccessTokenShared(), tabB.refreshAccessTokenShared()])

    expect(sentRefreshTokens(fetchMock)).toEqual(['R1'])
    expect(a.refresh_token).toBe('R2')
    expect(b.refresh_token).toBe('R2')
    expect(tabB.accessToken).toBe(fresh)
  })
})
