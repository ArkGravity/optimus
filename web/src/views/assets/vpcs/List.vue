<template>
  <a-card>
    <AssetFilters class="u-mb-16" :controller="controller" @change="reload" />
    <a-alert v-if="errorMessage" type="error" :message="errorMessage" show-icon class="u-mb-16" />
    <a-table :columns="columns" :data-source="items" :loading="controller.loading.value" :pagination="false" :locale="{ emptyText }" row-key="asset_key" :scroll="{ x: 'max-content' }">
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'native_id'"><RouterLink :to="{ name: 'assets.vpcs.detail', params: { id: record.asset_key } }" @click.stop>{{ record.native_id }}</RouterLink></template>
        <template v-else-if="column.key === 'provider'">{{ providerLabel(record.provider) }}</template>
        <template v-else-if="column.key === 'project_id'">{{ scalarFact(accountIdentity(record.provider, 'project_id', record.project_id), t) }}</template>
        <template v-else-if="column.key === 'account'">{{ record.cloud_account_name || record.cloud_account_id }}</template>
        <template v-else-if="column.key === 'location'">{{ locationLabel(record, t) }}</template>
        <template v-else-if="column.key === 'cidr'">{{ record.cidr_blocks.join(', ') || '—' }}</template>
        <template v-else-if="column.key === 'is_default'">{{ booleanFact(record.is_default, t) }}</template>
        <template v-else-if="column.key === 'tags'"><TagsCell :tags="record.tags" :tag-status="record.tag_status" /></template>
        <template v-else-if="column.key === 'deleted'"><a-tag v-if="record.deleted" color="red">{{ t('assets.resource.common.deleted_badge') }}</a-tag></template>
        <template v-else>{{ scalarFact(record[column.dataIndex], t) }}</template>
      </template>
    </a-table>
    <a-pagination class="u-mt-16" :current="controller.page.value" :page-size="controller.pageSize.value" :total="total" show-size-changer @change="onPageChange" />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject } from 'vue'
import { RouterLink } from 'vue-router'
import type { AssetsResourceApi } from '@/api/assets/resource'
import type { VPCSummary } from '@/types/assets'
import { useI18n } from '@/hooks/useI18n'
import AssetFilters from '../components/AssetFilters.vue'
import TagsCell from '../components/TagsCell.vue'
import { useResourceList, scalarFact, locationLabel, booleanFact, accountIdentity } from '../components/use-asset-list'
import { providerLabel } from '@/utils/cloud-provider'

const { t } = useI18n()
const api = inject<AssetsResourceApi>('assetsResourceApi')!
const { controller, items, total, errorMessage, emptyText, reload, onPageChange } = useResourceList<VPCSummary>('vpc', params => api.listVPCs(params), [])
const columns = computed(() => [
  { key: 'provider', title: t('assets.filters.provider'), dataIndex: 'provider' },
  { key: 'account', title: t('assets.account.title') },
  { key: 'project_id', title: t('assets.detail.fields.project_id'), dataIndex: 'project_id' },
  { key: 'location', title: t('assets.detail.fields.location') },
  { key: 'region', title: t('assets.filters.region'), dataIndex: 'region' },
  { key: 'zone', title: t('assets.filters.zone'), dataIndex: 'zone' },
  { key: 'native_id', title: t('assets.detail.fields.native_id') },
  { key: 'name', title: t('assets.detail.fields.name'), dataIndex: 'name' },
  { key: 'native_status', title: t('assets.detail.fields.native_status'), dataIndex: 'native_status' },

  { key: 'network_ref', title: t('assets.filters.network_ref'), dataIndex: 'network_ref' },
  { key: 'cidr', title: t('assets.resource.vpc.cidr') },
  { key: 'is_default', title: t('assets.resource.vpc.is_default') },
  { key: 'state', title: t('assets.resource.vpc.state'), dataIndex: 'state' },
  { key: 'tags', title: t('assets.resource.common.tags') },
  { key: 'last_seen_at', title: t('assets.resource.common.last_seen_at'), dataIndex: 'last_seen_at' },
  { key: 'deleted', title: '' },
])
</script>
