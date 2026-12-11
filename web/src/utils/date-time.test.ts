import { describe, expect, it } from 'vitest'
import { formatDateTime } from './date-time'

describe('formatDateTime', () => {
  const afternoon = new Date(2026, 11, 11, 13, 0, 1)
  const midnight = new Date(2026, 11, 11, 0, 5, 0)

  it('uses a 24-hour clock in English', () => {
    const text = formatDateTime(afternoon, '', {}, 'en-US')
    expect(text).toContain('13:00:01')
    expect(text).not.toMatch(/AM|PM/)
  })

  it('uses a 24-hour clock in Chinese', () => {
    const text = formatDateTime(afternoon, '', {}, 'zh-CN')
    expect(text).toContain('13:00:01')
    expect(text).not.toMatch(/上午|下午/)
  })

  it('renders midnight as 00, not 24', () => {
    expect(formatDateTime(midnight, '', {}, 'en-US')).toContain('00:05:00')
  })

  it('keeps caller component options', () => {
    const text = formatDateTime(afternoon, '', { hour: '2-digit', minute: '2-digit' }, 'en-US')
    expect(text).toBe('13:00')
  })

  it('accepts ISO strings and returns the fallback for invalid input', () => {
    expect(formatDateTime(afternoon.toISOString(), '', {}, 'en-US')).toContain('13:00:01')
    expect(formatDateTime('not-a-date')).toBe('not-a-date')
    expect(formatDateTime('not-a-date', '—')).toBe('—')
  })
})
