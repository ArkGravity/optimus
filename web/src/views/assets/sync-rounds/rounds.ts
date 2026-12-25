import type { LocationQuery } from 'vue-router'
import type { Provider, RoundState, RoundUnitState, SyncRound } from '@/types/assets'
import { providerOptions } from '@/utils/cloud-provider'

// URL-owned state of the rounds page; round is the open drawer.
export interface RoundsUrlState {
  account_id?: number
  provider?: Provider
  state?: RoundState
  latest: boolean
  page: number
  size: number
  round?: number
}

export const DEFAULT_ROUNDS_SIZE = 20
export const roundStates: RoundState[] = ['complete', 'partial', 'running', 'planning', 'planning_failed', 'planning_interrupted', 'skipped', 'legacy']
export const roundStateColor: Record<RoundState, string> = {
  complete: 'green', partial: 'orange', running: 'blue', planning: 'blue',
  planning_failed: 'red', planning_interrupted: 'red', skipped: 'gold', legacy: 'default',
}
export const roundUnitStateColor: Record<RoundUnitState, string> = {
  ok: 'green', empty: 'default', failed: 'red', running: 'blue', interrupted: 'orange', pending: 'default', omitted: 'gold',
}

const providers = providerOptions.map(option => option.value as string)

function text(value: LocationQuery[string] | undefined): string | undefined {
  const raw = Array.isArray(value) ? value[0] : value
  return raw?.trim() || undefined
}
export function positiveId(value: LocationQuery[string] | undefined): number | undefined {
  const raw = text(value)
  return raw && /^[1-9]\d{0,15}$/.test(raw) && Number.isSafeInteger(Number(raw)) ? Number(raw) : undefined
}

export function readRoundsQuery(query: LocationQuery): RoundsUrlState {
  const out: RoundsUrlState = { latest: text(query.latest) === 'true', page: positiveId(query.page) ?? 1, size: DEFAULT_ROUNDS_SIZE }
  const size = positiveId(query.size)
  if (size && size <= 200) out.size = size
  const account = positiveId(query.account_id)
  if (account) out.account_id = account
  const provider = text(query.provider)
  if (provider && providers.includes(provider)) out.provider = provider as Provider
  const state = text(query.state)
  if (state && roundStates.includes(state as RoundState)) out.state = state as RoundState
  const round = positiveId(query.round)
  if (round) out.round = round
  return out
}

// Defaults (first page, default size, latest off) stay out of the URL.
export function writeRoundsQuery(next: RoundsUrlState): Record<string, string> {
  const query: Record<string, string> = {}
  for (const key of ['provider', 'account_id', 'state'] as const) {
    if (next[key] !== undefined) query[key] = String(next[key])
  }
  if (next.latest) query.latest = 'true'
  if (next.page !== 1) query.page = String(next.page)
  if (next.size !== DEFAULT_ROUNDS_SIZE) query.size = String(next.size)
  if (next.round !== undefined) query.round = String(next.round)
  return query
}

// "succeeded/planned (n%)" when the round has a coverage, otherwise a dash.
export function coverageText(round: Pick<SyncRound, 'coverage' | 'succeeded' | 'planned'>): string {
  if (round.coverage == null) return '—'
  return `${round.succeeded}/${round.planned} (${Math.floor(round.coverage * 100)}%)`
}

// Locale key for an error code stored on a run. A stored 43101 marks a stale
// attempt that a newer one superseded; it says nothing about a sync running
// now, so it reads differently from the live manual-trigger refusal
// (`error.43101`).
const historyErrorCodes = new Set([43101])
export function storedErrorKey(code: number): string {
  return historyErrorCodes.has(code) ? `assets.sync.history_errors.${code}` : `error.${code}`
}
