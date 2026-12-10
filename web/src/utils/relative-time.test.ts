import { describe, expect, it } from 'vitest'
import { relativeTime } from './relative-time'

const now = Date.parse('2026-12-10T12:00:00Z')

describe('relativeTime', () => {
  it('picks the largest fitting unit', () => {
    expect(relativeTime('2026-12-10T11:59:30Z', 'en-US', now)).toBe('30 seconds ago')
    expect(relativeTime('2026-12-10T11:48:00Z', 'en-US', now)).toBe('12 minutes ago')
    expect(relativeTime('2026-12-10T09:00:00Z', 'en-US', now)).toBe('3 hours ago')
    expect(relativeTime('2026-12-09T12:00:00Z', 'en-US', now)).toBe('yesterday')
  })

  it('localizes and tolerates bad input', () => {
    expect(relativeTime('2026-12-10T11:48:00Z', 'zh-CN', now)).toBe('12分钟前')
    expect(relativeTime('not a date', 'en-US', now)).toBe('')
  })
})
