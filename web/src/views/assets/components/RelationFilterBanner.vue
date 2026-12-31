<template>
  <div class="relation-filter" data-testid="relation-filter">
    <div class="relation-filter__text">
      <span data-testid="relation-filter-text">{{ t('assets.related.filter.banner', { group: groupName, source: filter.related_to }) }}</span>
      <span v-if="subgroupName" class="relation-filter__detail" data-testid="relation-filter-detail">{{ subgroupName }}</span>
    </div>
    <a-button type="link" size="small" data-testid="clear-relation" @click="emit('clear')">{{ t('assets.related.filter.clear') }}</a-button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/hooks/useI18n'
import type { AssetFamily } from '@/types/assets'
import type { RelationFilter } from './relation-filter'

// The active relation drill-down of a family list, with its clear action.
const props = defineProps<{ family: AssetFamily; filter: RelationFilter }>()
const emit = defineEmits<{ clear: [] }>()
const { t } = useI18n()
// Static keys so the i18n checker sees every group name.
const groupKeys: Record<AssetFamily, string> = {
  instance: 'assets.related.group.instances',
  vpc: 'assets.related.group.vpc',
  subnet: 'assets.related.group.subnets',
  firewall: 'assets.related.group.firewalls',
  database: 'assets.related.group.databases',
}
const groupName = computed(() => t(groupKeys[props.family]))
// A relation whose destination is a subgroup of the family keeps its own
// meaning: the GCP firewall groups of an instance are a declared-target
// match and an unevaluated service-account rule, never a plain relation.
// Ordinary reverse links have no subgroup line.
const subgroupKeys: Record<string, string> = {
  'R3.declared': 'assets.related.group.firewall_declared_targets',
  'R3.service_accounts': 'assets.related.group.firewall_service_accounts',
}
const subgroupName = computed(() => {
  const key = subgroupKeys[props.filter.relation]
  return key ? t(key) : undefined
})
</script>

<style scoped>
.relation-filter {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 6px;
  background: var(--ant-color-primary-bg);
  color: var(--ant-color-text);
}
.relation-filter__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.relation-filter__detail {
  color: var(--ant-color-text-secondary);
}
</style>
