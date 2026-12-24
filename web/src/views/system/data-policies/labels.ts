import { useI18n } from '@/hooks/useI18n'
import type {
  GrantSource, PolicyAction, PolicyFamily, PolicyKind, PolicySubjectType, PolicyView
} from '@/api/data-policy'

/** Localised labels shared by the data policy pages and the user grants drawer. */
export function useDataPolicyLabels() {
  const { t } = useI18n()

  const families: Record<PolicyFamily, () => string> = {
    instance: () => t('system.data_policies.family_instance'),
    network: () => t('system.data_policies.family_network'),
    firewall: () => t('system.data_policies.family_firewall'),
    database: () => t('system.data_policies.family_database')
  }
  const kinds: Record<PolicyKind, () => string> = {
    resource_read: () => t('system.data_policies.kind_resource_read'),
    account_action: () => t('system.data_policies.kind_account_action')
  }
  const actions: Record<PolicyAction, () => string> = {
    operate: () => t('system.data_policies.action_operate'),
    manage: () => t('system.data_policies.action_manage')
  }
  const subjectTypes: Record<PolicySubjectType, () => string> = {
    user: () => t('system.data_policies.subject_user'),
    group: () => t('system.data_policies.subject_group'),
    role: () => t('system.data_policies.subject_role')
  }
  const sources: Record<GrantSource, () => string> = {
    direct: () => t('system.data_policies.source_direct'),
    group: () => t('system.data_policies.source_group'),
    role: () => t('system.data_policies.source_role')
  }

  const familyLabel = (f: PolicyFamily) => families[f]?.() ?? f
  const kindLabel = (k: PolicyKind) => kinds[k]?.() ?? k
  const actionLabel = (a: PolicyAction) => actions[a]?.() ?? a
  const subjectTypeLabel = (s: PolicySubjectType) => subjectTypes[s]?.() ?? s
  const sourceLabel = (s: GrantSource) => sources[s]?.() ?? s

  function accountLabel(p: Pick<PolicyView, 'account_mode' | 'account_name'>): string {
    return p.account_mode === 'all' ? t('system.data_policies.all_accounts') : p.account_name
  }

  /** Families for resource read policies, the action for account actions. */
  function scopeLabel(p: Pick<PolicyView, 'kind' | 'families' | 'action'>): string {
    if (p.kind === 'account_action') return p.action ? actionLabel(p.action) : ''
    return (p.families ?? []).map(familyLabel).join(', ')
  }

  /** Short summary of the conditions; empty when the policy has none. */
  function conditionsLabel(p: Pick<PolicyView, 'regions' | 'name_pattern' | 'tag_exact' | 'tag_present'>): string {
    const parts: string[] = []
    if (p.regions?.length) parts.push(`${t('system.data_policies.form_regions')}: ${p.regions.join(', ')}`)
    if (p.name_pattern) parts.push(`${t('system.data_policies.form_name_pattern')}: ${p.name_pattern}`)
    const exact = Object.entries(p.tag_exact ?? {}).map(([k, v]) => `${k}=${v}`)
    if (exact.length) parts.push(`${t('system.data_policies.form_tag_exact')}: ${exact.join(', ')}`)
    if (p.tag_present?.length) parts.push(`${t('system.data_policies.form_tag_present')}: ${p.tag_present.join(', ')}`)
    return parts.join('; ')
  }

  return {
    familyLabel, kindLabel, actionLabel, subjectTypeLabel, sourceLabel,
    accountLabel, scopeLabel, conditionsLabel
  }
}
