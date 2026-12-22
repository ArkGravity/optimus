// Stored and API provider values stay lowercase slugs; only the UI shows brand names.
export type CloudProviderSlug = 'aws' | 'aliyun' | 'gcp'

const providerNames: Record<CloudProviderSlug, string> = { aws: 'AWS', aliyun: 'Aliyun', gcp: 'GCP' }

export const providerOptions: ReadonlyArray<{ value: CloudProviderSlug; label: string }> =
  (Object.keys(providerNames) as CloudProviderSlug[]).map(value => ({ value, label: providerNames[value] }))

// Unknown values fall through unchanged so a newer backend provider still renders.
export function providerLabel(provider: string | null | undefined): string {
  if (!provider) return ''
  return providerNames[provider as CloudProviderSlug] ?? provider
}
