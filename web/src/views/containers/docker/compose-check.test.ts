import { describe, expect, it } from 'vitest'
import { composeCheckText } from './compose-check'

const t = (key: string, params?: Record<string, unknown>) => `${key}${params ? JSON.stringify(params) : ''}`

describe('composeCheckText', () => {
  it('localizes known check failures with the checked directory', () => {
    expect(composeCheckText({ ok: false, root: '/srv/c', message_key: 'docker.host.compose.root_not_writable', message: 'x' }, t))
      .toBe('docker.host.compose_check.root_not_writable{"root":"/srv/c","reason":"x"}')
    expect(composeCheckText({ ok: false, message_key: 'docker.host.compose.exec_failed', message: 'SSH authentication failed' }, t))
      .toContain('"reason":"SSH authentication failed"')
  })

  it('falls back to the server message, then a generic text', () => {
    expect(composeCheckText({ ok: false, message_key: 'docker.host.compose.new_kind', message: 'safe text' }, t)).toBe('safe text')
    expect(composeCheckText({ ok: false }, t)).toBe('docker.host.compose_check.failed')
  })
})
