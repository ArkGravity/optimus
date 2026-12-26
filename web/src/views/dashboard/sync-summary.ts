import type { SyncRoundSummary } from '@/types/assets'

export type SummaryTone = 'failed' | 'partial' | 'unknown' | 'running' | 'success' | 'idle'

export interface SummaryToneResult {
  tone: SummaryTone
  key: string
  params?: Record<string, unknown>
  // Plural selector for messages with pipe plural forms.
  count?: number
}

// Dashboard freshness from GET /assets/sync-rounds/summary. Precedence:
// failed > partial > unknown (legacy > prior_revision > missing) > running >
// complete. "Synced" only when every readable account is complete at its
// current revision; zero readable accounts say nothing about freshness.
export function summaryTone(s: SyncRoundSummary, formatTime: (iso: string) => string): SummaryToneResult {
  if (s.accounts <= 0) return { tone: 'idle', key: 'dashboard.summary.no_visible_runs' }
  if (s.failed > 0) return { tone: 'failed', key: 'dashboard.summary.failed', params: { n: s.failed }, count: s.failed }
  if (s.partial > 0) return { tone: 'partial', key: 'dashboard.summary.partial', params: { n: s.partial }, count: s.partial }
  if (s.legacy > 0) return { tone: 'unknown', key: 'dashboard.summary.legacy' }
  if (s.prior_revision > 0) return { tone: 'unknown', key: 'dashboard.summary.prior_revision' }
  if (s.missing > 0) return { tone: 'unknown', key: 'dashboard.summary.missing' }
  if (s.running > 0) return { tone: 'running', key: runningKey(s), params: runningParams(s) }
  if (s.complete === s.accounts && s.newest_complete_at) {
    return { tone: 'success', key: 'dashboard.summary.synced', params: { time: formatTime(s.newest_complete_at) } }
  }
  // Buckets that do not add up to the denominator never read as synced.
  return { tone: 'unknown', key: 'dashboard.summary.missing' }
}

export function runningParams(s: SyncRoundSummary): { x: number; y: number } {
  return { x: s.progress.succeeded, y: s.progress.planned }
}

// Accounts that are still planning have no units yet; "0 / 0 units" would
// read as a stalled run, so say Planning until the first unit is planned.
export function runningKey(s: SyncRoundSummary): string {
  return s.progress.planned === 0 ? 'dashboard.summary.planning' : 'dashboard.summary.running'
}
