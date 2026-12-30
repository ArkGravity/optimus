import { describe, expect, it } from 'vitest'
import { canonicalWindowQuery, fieldsFor, presetWindow, readChangesQuery, uiKinds, windowPresets, writeFilters } from '../url-state'

const cursorQuery = { since: '2026-12-23T10:00:00.123456Z', until: '2026-12-30T10:00:00.123456Z', family: 'instance', field: 'status', cursor: 'MTIzLjQ1', direction: 'older' }

describe('readChangesQuery', () => {
  it('keeps every well-formed filter, the window, the cursor and the size', () => {
    expect(readChangesQuery({
      since: '2026-12-23T10:00:00.123456Z', until: '2026-12-30T10:00:00.123456Z', provider: 'gcp', account_id: '7', family: 'instance',
      kind: 'updated,first_seen', source: 'sync', region: 'us-central1', field: 'status', cursor: 'MTIzLjQ1', direction: 'newer', size: '20',
    })).toEqual({
      since: '2026-12-23T10:00:00.123456Z', until: '2026-12-30T10:00:00.123456Z', provider: 'gcp', account_id: '7', family: 'instance',
      kind: 'first_seen,updated', source: 'sync', region: 'us-central1', field: 'status', cursor: 'MTIzLjQ1', direction: 'newer', size: 20,
    })
  })

  it('drops account_deleted, account_delete, unknown kinds and malformed values', () => {
    expect(readChangesQuery({ kind: 'account_deleted,bogus,updated,updated', source: 'account_delete' })).toEqual({ kind: 'updated' })
    expect(readChangesQuery({ kind: 'account_deleted' })).toEqual({})
    expect(readChangesQuery({ provider: 'azure', account_id: '0', family: 'nope', size: '0', since: 'yesterday', direction: 'older', region: ' ' })).toEqual({})
    // A field needs a family that has it.
    expect(readChangesQuery({ field: 'status' })).toEqual({})
    expect(readChangesQuery({ family: 'vpc', field: 'status' })).toEqual({ family: 'vpc' })
    expect(readChangesQuery({ family: 'database', field: 'status' })).toEqual({ family: 'database' })
    // A direction without a cursor means nothing.
    expect(readChangesQuery({ direction: 'newer' })).toEqual({})
  })

  it('keeps every account ID the server accepts as its decimal string', () => {
    // 16 digits: beyond the old 15-digit limit, still a safe integer.
    expect(readChangesQuery({ account_id: '1000000000000000' })).toEqual({ account_id: '1000000000000000' })
    // Beyond the safe integer range the digits are kept exactly.
    expect(readChangesQuery({ account_id: '9223372036854775807' })).toEqual({ account_id: '9223372036854775807' })
    for (const raw of ['9223372036854775808', '10000000000000000000', '07', '-1', '1e3', '1.0']) {
      expect(readChangesQuery({ account_id: raw }), raw).toEqual({})
    }
  })

  it('never offers account_deleted', () => {
    expect(uiKinds).not.toContain('account_deleted')
    expect(fieldsFor('instance')).toEqual(['addresses', 'status'])
    expect(fieldsFor('database')).toEqual(['engine_version', 'publicly_accessible'])
    expect(fieldsFor('subnet')).toEqual([])
  })
})

describe('writeFilters', () => {
  it.each([
    [{ provider: 'aws' as const }],
    [{ region: 'eu-west-1' }],
    [{ kind: 'updated' }],
    [{ source: 'scope_change' as const }],
    [{ account_id: '9' }],
    [{ since: '2026-12-01T00:00:00Z', until: '2026-12-02T00:00:00Z' }],
    [{ size: 100 }],
  ])('drops both cursor fields for %o', (patch) => {
    const next = writeFilters(cursorQuery, patch)
    expect(next.cursor).toBeUndefined()
    expect(next.direction).toBeUndefined()
    expect(next.field).toBe('status')
    for (const [key, value] of Object.entries(patch)) expect(next[key]).toBe(String(value))
  })

  it('drops the field on a family change and removes cleared values', () => {
    expect(writeFilters(cursorQuery, { family: 'database' })).toEqual({ since: cursorQuery.since, until: cursorQuery.until, family: 'database' })
    expect(writeFilters(cursorQuery, { family: undefined })).toEqual({ since: cursorQuery.since, until: cursorQuery.until })
    expect(writeFilters(cursorQuery, { family: 'instance' }).field).toBe('status')
    expect(writeFilters(cursorQuery, { field: undefined }).field).toBeUndefined()
  })
})

describe('presetWindow', () => {
  it('counts back from the fixed instant and keeps its fraction', () => {
    expect(presetWindow('7d', '2026-12-30T10:00:00.123456Z')).toEqual({ since: '2026-12-23T10:00:00.123456Z', until: '2026-12-30T10:00:00.123456Z' })
    expect(presetWindow('24h', '2026-03-01T00:30:00Z')).toEqual({ since: '2026-02-28T00:30:00Z', until: '2026-03-01T00:30:00Z' })
    expect(presetWindow('31d', '2026-12-31T12:00:00.5+02:00')).toEqual({ since: '2026-11-30T10:00:00.5Z', until: '2026-12-31T10:00:00.5Z' })
    expect(windowPresets).toEqual(['24h', '7d', '31d'])
  })
})

describe('canonicalWindowQuery', () => {
  const echoed = { since: '2026-12-23T10:00:00.123456Z', until: '2026-12-30T10:00:00.123456Z' }

  it('returns undefined when the URL already holds the echoed strings', () => {
    expect(canonicalWindowQuery(cursorQuery, echoed)).toBeUndefined()
  })

  it('replaces missing and noncanonical bounds and keeps the cursor fields', () => {
    expect(canonicalWindowQuery({ family: 'instance', cursor: 'MTIzLjQ1', direction: 'newer' }, echoed)).toEqual({ ...echoed, family: 'instance', cursor: 'MTIzLjQ1', direction: 'newer' })
    expect(canonicalWindowQuery({ until: '2026-12-30T12:00:00.123456+02:00' }, echoed)).toEqual(echoed)
  })
})
