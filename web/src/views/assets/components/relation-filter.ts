import type { LocationQuery } from 'vue-router'
import type { AssetFamily, AssetKey, Provider } from '@/types/assets'

// URL fields of a relation drill-down on a family list. They are URL-only
// state: never written to the page session.
export const relatedToParam = 'related_to', relationParam = 'relation'

export interface RelationFilter { related_to: AssetKey; relation: string }

// The Global Constraints tuple matrix, client copy. It must equal the server
// matrix (internal/modules/assets/query/edges_test.go drillDownMatrix); the
// client never sends a tuple outside it.
export const drillDownMatrix: Record<string, { target: AssetFamily; source: AssetFamily; providers: Provider[] }> = {
  'R1.rev': { target: 'instance', source: 'vpc', providers: ['aws', 'aliyun', 'gcp'] },
  'R2.rev': { target: 'instance', source: 'subnet', providers: ['aws', 'aliyun', 'gcp'] },
  'R3.rev': { target: 'instance', source: 'firewall', providers: ['aws', 'aliyun', 'gcp'] },
  'R5.rev': { target: 'database', source: 'vpc', providers: ['aws', 'aliyun', 'gcp'] },
  'R6.rev': { target: 'database', source: 'subnet', providers: ['aws', 'aliyun'] },
  'R7.rev': { target: 'database', source: 'firewall', providers: ['aws'] },
  'R9.rev': { target: 'subnet', source: 'vpc', providers: ['aws', 'aliyun', 'gcp'] },
  'R8.rev': { target: 'firewall', source: 'vpc', providers: ['aws', 'aliyun', 'gcp'] },
  'R3.declared': { target: 'firewall', source: 'instance', providers: ['gcp'] },
  'R3.service_accounts': { target: 'firewall', source: 'instance', providers: ['gcp'] },
}

const maxRowID = '9223372036854775807'

// validRowID accepts a decimal from 1 to MaxInt64 with no sign, leading zero
// or whitespace. It compares losslessly as a string (length, then
// lexically), never as a JavaScript number.
function validRowID(id: string): boolean {
  if (!/^[1-9][0-9]*$/.test(id)) return false
  return id.length < maxRowID.length || (id.length === maxRowID.length && id <= maxRowID)
}

// canonicalSource returns the canonical source key of a valid related_to for
// the matrix row, or undefined. A bare decimal is a legacy AWS row ID.
function canonicalSource(value: string, row: (typeof drillDownMatrix)[string]): AssetKey | undefined {
  if (validRowID(value)) return row.providers.includes('aws') ? `aws:${row.source}:${value}` as AssetKey : undefined
  const parts = value.split(':')
  if (parts.length !== 3) return undefined
  const [provider, family, id] = parts as [string, string, string]
  if (family !== row.source || !row.providers.includes(provider as Provider) || !validRowID(id)) return undefined
  return value as AssetKey
}

// readRelationFilter validates the drill-down pair of a family list's URL.
// Valid only for single non-empty strings, a matrix tuple whose target is
// family, a source key of the matrix source family and a listed provider,
// and an id of 1..9223372036854775807 compared as a decimal string. A
// numeric AWS key is normalized to `aws:<source>:<id>`.
// normalizedQuery is set only when the URL must change: the pair is removed
// (invalid or half pair) or rewritten (numeric key); other keys are kept.
export function readRelationFilter(query: LocationQuery, family: AssetFamily): { filter?: RelationFilter; normalizedQuery?: LocationQuery } {
  const hasRelatedTo = Object.hasOwn(query, relatedToParam)
  const hasRelation = Object.hasOwn(query, relationParam)
  if (!hasRelatedTo && !hasRelation) return {}
  const { [relatedToParam]: relatedTo, [relationParam]: relation, ...rest } = query
  const row = typeof relation === 'string' && Object.hasOwn(drillDownMatrix, relation) ? drillDownMatrix[relation] : undefined
  const source = row && row.target === family && typeof relatedTo === 'string' ? canonicalSource(relatedTo, row) : undefined
  if (!source) return { normalizedQuery: rest }
  const filter: RelationFilter = { related_to: source, relation: relation as string }
  return source === relatedTo ? { filter } : { filter, normalizedQuery: { ...query, [relatedToParam]: source } }
}

// sameRelation reports whether two pairs (or their absence) are equal.
export function sameRelation(a: RelationFilter | undefined, b: RelationFilter | undefined): boolean {
  return a?.related_to === b?.related_to && a?.relation === b?.relation
}
