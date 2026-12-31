<template>
  <a-card v-if="open" data-testid="asset-detail">
    <PageHeader :title="family === 'subnet' ? t('assets.subnet.detail') : t(`assets.detail.sections.${family}`)">
      <a-button data-testid="asset-detail-back" @click="goBack">{{ t('common.button.back') }}</a-button>
      <slot name="actions" />
    </PageHeader>
    <a-alert v-if="error" type="error" :message="error" show-icon />
    <a-spin :spinning="loading">
      <a-tabs v-if="detail" :active-key="tab" data-testid="asset-detail-tabs" @change="selectTab">
        <a-tab-pane key="details" :tab="t('assets.detail.tabs.details')">
          <DetailSections :sections="sections" />
          <!-- The backend reports one neutral unavailable state for every
               parent it does not resolve; never hint at the reason. -->
          <dl v-if="detail.family === 'subnet'" class="subnet-parent" data-testid="subnet-parent">
            <dt>{{ t('assets.subnet.parent') }}</dt>
            <dd>
              <RouterLink v-if="detail.data.parent.asset_key" :to="`/assets/vpcs/${detail.data.parent.asset_key}`">{{ detail.data.parent.asset_key }}</RouterLink>
              <template v-else>{{ t('assets.subnet.parent_unavailable') }}</template>
            </dd>
          </dl>
          <FirewallRules v-if="detail.family === 'firewall'" :firewall="detail.data" />
          <VPCSubnets v-if="detail.family === 'vpc'" :key="detail.data.asset_key" data-testid="vpc-subnets" :asset-key="detail.data.asset_key" />
          <!-- Live sources only: a deleted detail shows no card and sends no
               related request. Mounted only while the tab is active, like
               the timeline. -->
          <AssetRelated v-if="tab === 'details' && !detail.data.deleted" :key="`${detail.family}:${detail.data.asset_key}`" :family="detail.family" :asset-key="detail.data.asset_key" />
        </a-tab-pane>
        <a-tab-pane key="history" :tab="t('assets.detail.tabs.history')">
          <!-- Mounted only while active, so the timeline loads lazily. -->
          <AssetHistory v-if="tab === 'history' && historyKey !== undefined" :family="familySegment[family]" :asset-key="historyKey" />
        </a-tab-pane>
      </a-tabs>
    </a-spin>
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import type { AssetsResourceApi } from '@/api/assets/resource'
import PageHeader from '@/components/PageHeader.vue'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import { isBizError } from '@/utils/http-error'
import AssetHistory from './AssetHistory.vue'
import AssetRelated from './AssetRelated.vue'
import DetailSections from './DetailSections.vue'
import FirewallRules from './FirewallRules.vue'
import VPCSubnets from './VPCSubnets.vue'
import { detailReturnPath, searchFromState } from './detail-back'
import { detailSections, parseDetailKey, type DetailFamily, type DetailRecord } from './detail-fields'
import { familySegment } from './related'
import { listPaths } from '../overview/model'

const props = withDefaults(defineProps<{ family: DetailFamily; assetKey?: string | number; open?: boolean }>(), { open: true, assetKey: undefined })
const { t } = useI18n()
const router = useRouter()
const { has } = usePermission()
const canRead = computed(() => has('assets:resource:read'))
const auth = useAuthStore()
// The detail belongs to one user and permission set.
const identity = computed(() => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`)
const api = inject<AssetsResourceApi>('assetsResourceApi')!
// Back returns to the search that opened this detail, else to the family list.
function goBack() { void router.push(detailReturnPath(router.options?.history?.state) ?? listPaths[props.family]) }
const route = useRoute()
type DetailTab = 'details' | 'history'
const tab = computed<DetailTab>(() => route.query.tab === 'history' ? 'history' : 'details')
const historyKey = computed(() => parseDetailKey(props.assetKey, props.family))
// The tab lives in the URL and is written by replace, so it adds no history
// entry. The memory history does not merge state on replace, so the recorded
// return target is carried over explicitly; detailReturnPath still validates it.
function selectTab(key: string | number) {
  const query = { ...route.query }
  if (key === 'history') query.tab = 'history'
  else delete query.tab
  const from = (router.options?.history?.state as Record<string, unknown> | undefined)?.[searchFromState]
  void router.replace({ query, state: typeof from === 'string' ? { [searchFromState]: from } : undefined })
}
const detail = shallowRef<DetailRecord>()
const loading = ref(false)
const error = ref('')
const sections = computed(() => detail.value ? detailSections(detail.value) : [])
let generation = 0
let alive = true

// Drops the detail (and with it the deleted flag), the error and every
// pending continuation.
function invalidate() {
  generation += 1
  detail.value = undefined
  error.value = ''
  loading.value = false
}

async function load() {
  invalidate()
  const token = generation
  // Closed or signed out (codes left over after a null user included):
  // nothing is shown and nothing is sent.
  if (!alive || !props.open || !auth.user) return
  if (!canRead.value) { error.value = t('assets.detail.forbidden'); return }
  const key = parseDetailKey(props.assetKey, props.family)
  if (key === undefined) { error.value = t('assets.detail.invalid_key'); return }
  loading.value = true
  const current = () => alive && token === generation
  try {
    let result: DetailRecord
    const params = { include_deleted: true }
    switch (props.family) {
      case 'instance': result = { family: 'instance', data: await api.getInstance(key, params) }; break
      case 'vpc': result = { family: 'vpc', data: await api.getVPC(key, params) }; break
      case 'subnet': result = { family: 'subnet', data: await api.getSubnet(key, params) }; break
      case 'database': result = { family: 'database', data: await api.getDatabase(key, params) }; break
      case 'firewall': result = { family: 'firewall', data: await api.getFirewall(key, params) }; break
    }
    if (current()) detail.value = result
  } catch (cause) {
    if (current()) error.value = isBizError(cause) ? cause.message : t('network.error')
  } finally {
    if (current()) loading.value = false
  }
}
const inputs = [() => props.family, () => props.assetKey, () => props.open, canRead, identity] as const
// Synchronous: any change clears at once, before the reload.
watch(inputs, invalidate, { flush: 'sync' })
// Batched: one reload after the store has settled (sign-out and sign-in
// write the user and the codes separately).
watch(inputs, () => { void load() })
void load()
onBeforeUnmount(() => { alive = false; generation += 1; detail.value = undefined; error.value = ''; loading.value = false })
</script>

<style scoped>
.subnet-parent { margin: 16px 0; }
.subnet-parent dt { color: var(--ant-color-text-secondary); font-size: 12px; margin-bottom: 4px; }
.subnet-parent dd { margin: 0; overflow-wrap: anywhere; }
</style>
