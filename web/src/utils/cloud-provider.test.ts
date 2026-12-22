import { describe, expect, it } from 'vitest'
import { providerLabel, providerOptions } from './cloud-provider'

describe('cloud provider labels', () => {
  it('maps stored slugs to brand names', () => {
    expect(providerLabel('aws')).toBe('AWS')
    expect(providerLabel('aliyun')).toBe('Aliyun')
    expect(providerLabel('gcp')).toBe('GCP')
  })

  it('passes unknown values through and blanks empty ones', () => {
    expect(providerLabel('azure')).toBe('azure')
    expect(providerLabel('')).toBe('')
    expect(providerLabel(undefined)).toBe('')
  })

  it('offers options with slug values and brand labels', () => {
    expect(providerOptions).toEqual([{ value: 'aws', label: 'AWS' }, { value: 'aliyun', label: 'Aliyun' }, { value: 'gcp', label: 'GCP' }])
  })
})
