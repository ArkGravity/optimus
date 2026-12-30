import type { LocationQuery } from 'vue-router'
import type { ChangeListParams, PageDirection } from '@/api/assets/history'
import type { ChangeFamily, ChangeKind, ChangeSource, Provider } from '@/types/assets'

// The Changes section keeps every choice in the URL. These helpers read and
// write that query; the view owns navigation.

export const windowPresets = ['24h', '7d', '31d'] as const
export type WindowPreset = typeof windowPresets[number]

const HOUR = 3_600_000
const DAY = 24 * HOUR
const presetSpan: Record<WindowPreset, number> = { '24h': DAY, '7d': 7 * DAY, '31d': 31 * DAY }
// The server's own limit on until − since.
export const MAX_WINDOW_MS = 31 * DAY

export const changeFamilies: ChangeFamily[] = ['instance', 'vpc', 'subnet', 'firewall', 'database']
// The API also knows account_deleted and account_delete; they never match a
// readable row and the UI never offers them.
export const uiKinds: ChangeKind[] = ['first_seen', 'updated', 'missing_sweep', 'reappeared', 'scope_removed']
export const uiSources: ChangeSource[] = ['sync', 'scope_change']
const providers: Provider[] = ['aws', 'aliyun', 'gcp']
// Projection v1 fields per family (changes.Fields); lifecycle-only families
// have none.
const familyFields: Partial<Record<ChangeFamily, string[]>> = {
  instance: ['addresses', 'status'],
  database: ['engine_version', 'publicly_accessible'],
}

export function fieldsFor(family: ChangeFamily | undefined): string[] {
  return (family && familyFields[family]) || []
}

const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$/i
const CURSOR = /^[A-Za-z0-9_-]{1,256}$/

export function isInstant(value: string | undefined): value is string {
  return !!value && INSTANT.test(value) && !Number.isNaN(Date.parse(value))
}

function text(value: LocationQuery[string] | undefined): string | undefined {
  const raw = Array.isArray(value) ? value[0] : value
  const trimmed = raw?.trim()
  return trimmed || undefined
}

// readChangesQuery accepts only well-formed values, so the request never
// carries something the server rejects for shape alone.
export function readChangesQuery(query: LocationQuery): ChangeListParams {
  const out: ChangeListParams = {}
  const since = text(query.since)
  if (isInstant(since)) out.since = since
  const until = text(query.until)
  if (isInstant(until)) out.until = until
  const provider = text(query.provider)
  if (provider && providers.includes(provider as Provider)) out.provider = provider as Provider
  const account = text(query.account_id)
  if (account && /^[1-9]\d{0,14}$/.test(account)) out.account_id = Number(account)
  const family = text(query.family)
  if (family && changeFamilies.includes(family as ChangeFamily)) out.family = family as ChangeFamily
  const kinds = (text(query.kind) ?? '').split(',').map(kind => kind.trim())
  const kept = uiKinds.filter(kind => kinds.includes(kind))
  if (kept.length) out.kind = kept.join(',')
  const source = text(query.source)
  if (source && uiSources.includes(source as ChangeSource)) out.source = source as ChangeSource
  const region = text(query.region)
  if (region) out.region = region
  const field = text(query.field)
  if (field && fieldsFor(out.family).includes(field)) out.field = field
  const cursor = text(query.cursor)
  if (cursor && CURSOR.test(cursor)) {
    out.cursor = cursor
    const direction = text(query.direction)
    if (direction === 'older' || direction === 'newer') out.direction = direction as PageDirection
  }
  const size = text(query.size)
  if (size && /^[1-9]\d{0,2}$/.test(size) && Number(size) <= 100) out.size = Number(size)
  return out
}

function flat(query: LocationQuery): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [key, value] of Object.entries(query)) {
    const raw = Array.isArray(value) ? value[0] : value
    if (raw != null && raw !== '') out[key] = raw
  }
  return out
}

// writeFilters applies a filter, window or size patch. Any such change
// starts over at the first page, so both cursor fields go; a family change
// also drops the field filter, which belongs to the old family.
export function writeFilters(current: LocationQuery, patch: Partial<ChangeListParams>): LocationQuery {
  const out = flat(current)
  delete out.cursor
  delete out.direction
  if ('family' in patch && (patch.family ?? '') !== (out.family ?? '')) delete out.field
  for (const [key, value] of Object.entries(patch)) {
    if (value === undefined || value === null || value === '') delete out[key]
    else out[key] = String(value)
  }
  return out
}

function utcSeconds(ms: number): string {
  return new Date(ms).toISOString().slice(0, 19)
}

// presetWindow counts back from the fixed instant `at`. The fraction of `at`
// is kept digit for digit (the server has microseconds; Date has only
// milliseconds), and both bounds are written in UTC.
export function presetWindow(preset: WindowPreset, at: string): { since: string; until: string } {
  const match = /^(.*T\d{2}:\d{2}:\d{2})(\.\d+)?(Z|[+-]\d{2}:\d{2})$/i.exec(at)
  const fraction = match?.[2] ?? ''
  const base = match ? Date.parse(`${match[1]}${match[3]}`) : Math.floor(Date.parse(at) / 1000) * 1000
  return {
    since: `${utcSeconds(base - presetSpan[preset])}${fraction}Z`,
    until: `${utcSeconds(base)}${fraction}Z`,
  }
}

// presetOf names the preset a window matches, or custom. A URL without
// bounds is the server's default window, the last 7 days.
export function presetOf(window: { since?: string; until?: string }): WindowPreset | 'custom' {
  if (!window.since && !window.until) return '7d'
  if (!window.since || !window.until) return 'custom'
  const span = Date.parse(window.until) - Date.parse(window.since)
  return windowPresets.find(preset => presetSpan[preset] === span) ?? 'custom'
}

// canonicalWindowQuery returns the query with the server's echoed bounds
// when the URL holds anything else (missing, offset or shortened values),
// keeping every other field, the cursor included. It returns undefined when
// the URL already matches, so a replace never triggers another one.
export function canonicalWindowQuery(current: LocationQuery, echoed: { since: string; until: string }): LocationQuery | undefined {
  const out = flat(current)
  if (out.since === echoed.since && out.until === echoed.until) return undefined
  return { ...out, since: echoed.since, until: echoed.until }
}
