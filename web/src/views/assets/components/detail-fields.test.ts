import { describe, expect, it } from 'vitest'
import { detailSections, parseDetailKey } from './detail-fields'
describe('asset detail identities', () => {
  it('keeps the backend int64 range exact for canonical and legacy string identities', () => {
    expect(parseDetailKey('gcp:instance:9223372036854775807', 'instance')).toBe('gcp:instance:9223372036854775807')
    expect(parseDetailKey('9223372036854775807', 'instance')).toBe('aws:instance:9223372036854775807')
    expect(parseDetailKey('9007199254740993', 'vpc')).toBe('aws:vpc:9007199254740993')
    expect(parseDetailKey('42', 'database')).toBe(42)
    expect(parseDetailKey(42, 'firewall')).toBe(42)
    expect(parseDetailKey('aws:subnet:5', 'subnet')).toBe('aws:subnet:5')
    expect(parseDetailKey('5', 'subnet')).toBe(5)
    expect(parseDetailKey('aws:vpc:5', 'subnet')).toBeUndefined()
  })
  it('rejects overflowing, rounded, mismatched and noncanonical identities', () => {
    for (const raw of ['9223372036854775808', 'aws:instance:9223372036854775808', 'gcp:vpc:42', 'aws:instance:042', '042', '0', '-1', 'AWS:instance:42', 'aws:instance:1e3', Number.MAX_SAFE_INTEGER + 2, NaN, undefined]) {
      expect(parseDetailKey(raw, 'instance'), String(raw)).toBeUndefined()
    }
  })
  // The zone is the common section's; the subnet section never repeats it.
  it('adds a subnet section with its network reference, CIDRs and native facts', () => {
    const data = {
      id: 5, asset_key: 'aws:subnet:5', provider: 'aws', cloud_account_id: 7, cloud_account_name: 'a', project_id: '', location_type: 'region', location: 'eu-west-1', region: 'eu-west-1', zone: '',
      native_id: 'subnet-1', native_status: '', tags_observed_at: null, tag_status: 'observed', network_ref: 'vpc-1', cidr_blocks: ['10.0.0.0/24'],
      native_details: { available_ip_count: 0, purpose: 'PRIVATE', private_ip_google_access: false }, subnet_id: 'subnet-1', vpc_id: 'vpc-1', name: 's', availability_zone: 'eu-west-1a',
      tags: {}, last_seen_at: '', deleted: false, parent: { status: 'unavailable' },
    } as const
    const sections = detailSections({ family: 'subnet', data: { ...data, cidr_blocks: [...data.cidr_blocks], native_details: { ...data.native_details }, tags: {}, parent: { ...data.parent } } })
    expect(sections.map(section => section.key)).toEqual(['common', 'subnet'])
    expect(sections[1]!.fields).toEqual([
      { label: 'network_ref', value: 'vpc-1' }, { label: 'cidr_blocks', value: ['10.0.0.0/24'] },
      { label: 'available_ip_count', value: 0 }, { label: 'purpose', value: 'PRIVATE' }, { label: 'private_ip_google_access', value: false },
    ])
  })
})
