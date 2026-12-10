import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { formatVersion, resetAppVersion, useAppVersion } from './useAppVersion'

describe('app version', () => {
  afterEach(() => {
    resetAppVersion()
    vi.unstubAllGlobals()
  })

  it('formats build versions for display', () => {
    expect(formatVersion('0.1.4')).toBe('v0.1.4')
    expect(formatVersion('v0.1.4')).toBe('v0.1.4')
    expect(formatVersion('main-1bbb8fe')).toBe('main-1bbb8fe')
    expect(formatVersion('dev')).toBe('dev')
    expect(formatVersion(undefined)).toBe('')
  })

  it('reads the health probe once and hides the version when it fails', async () => {
    const fetchMock = vi.fn(async () => ({ json: async () => ({ db: 'ok', version: 'v0.1.4' }) }))
    vi.stubGlobal('fetch', fetchMock)
    const first = useAppVersion()
    const second = useAppVersion()
    await flushPromises()
    expect(first.value).toBe('v0.1.4')
    expect(second.value).toBe('v0.1.4')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    resetAppVersion()
    vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('offline') }))
    const failed = useAppVersion()
    await flushPromises()
    expect(failed.value).toBe('')
  })
})
