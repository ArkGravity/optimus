import type { DockerComposeCheck } from '@/types/docker'

type Translate = (key: string, params?: Record<string, unknown>) => string

const KNOWN = new Set(['root_not_writable', 'unavailable', 'home_unknown', 'exec_failed', 'save_failed'])

/** Localized text for a failed compose check; falls back to the server's safe message. */
export function composeCheckText(check: DockerComposeCheck, t: Translate): string {
  const key = (check.message_key ?? '').replace(/^docker\.host\.compose\./, '')
  if (KNOWN.has(key)) {
    return t(`docker.host.compose_check.${key}`, { root: check.root ?? '', reason: check.message ?? '' })
  }
  return check.message || t('docker.host.compose_check.failed')
}
