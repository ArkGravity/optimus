<template>
  <div class="network-section">
    <!-- The switch stays usable in every state, including no scope. -->
    <a-segmented data-testid="network-type" :value="type ?? ''" :options="typeOptions" @change="selectType" />
    <a-alert v-if="failed" data-testid="network-scope-error" type="error" show-icon :message="t('assets.scope.load_failed')">
      <template #action>
        <a-button size="small" data-testid="network-scope-retry" @click="status?.retry()">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>
    <!-- Nothing is listed before the landing or while the scope is pending. -->
    <div v-if="!type || pending" class="network-pending" data-testid="network-scope-pending">
      <a-spin />
    </div>
    <!-- The link needs read (the policy list route) and write (configuring). -->
    <a-empty v-else-if="noScope" data-testid="no-asset-scope" :description="t('assets.scope.none')">
      <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ t('assets.scope.configure') }}</router-link>
    </a-empty>
    <a-empty v-else-if="outOfScope" data-testid="no-family-scope" :description="t('assets.scope.family_none')">
      <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ t('assets.scope.configure') }}</router-link>
    </a-empty>
    <VPCs v-else-if="type === 'vpcs'" />
    <Subnets v-else-if="type === 'subnets'" />
    <Firewalls v-else-if="type === 'firewalls'" />
  </div>
</template>

<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from '@/hooks/useI18n'
import { useAuthStore } from '@/stores/auth'
import { assetsScopeKey, assetsScopeStatusKey } from '@/views/assets/scope'
import { networkLanding, networkTypes, type NetworkType } from '@/views/assets/sections'
import VPCs from '@/views/assets/vpcs/List.vue'
import Subnets from '@/views/assets/subnets/List.vue'
import Firewalls from '@/views/assets/firewalls/List.vue'

const NETWORK_PATH = '/assets/inventory/network'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
// Inventory owns the summary; it is null until fetched for the current
// identity and permission set.
const scope = inject(assetsScopeKey, ref(null))
const status = inject(assetsScopeStatusKey, undefined)
const failed = computed(() => !!status?.failed.value)
const pending = computed(() => !scope.value && !failed.value)

const type = computed<NetworkType | undefined>(() => {
  const raw = route.params.type
  return networkTypes.find(item => item.key === raw)?.key
})
const typeOptions = computed(() => networkTypes.map(item => ({ value: item.key, label: t(item.label) })))
const noScope = computed(() => scope.value?.has_read_grant === false)
// Only a fetched summary that leaves out the type's family hides the list;
// after a failed lookup the server still scopes the rows.
const outOfScope = computed(() => {
  const family = networkTypes.find(item => item.key === type.value)?.family
  return !!family && !!scope.value && !scope.value.families.includes(family)
})

function selectType(value: string | number) {
  const next = networkTypes.find(item => item.key === value)?.key
  if (!next || next === type.value) return
  void router.push(`${NETWORK_PATH}/${next}`)
}

// /assets/inventory/network lands on a type once the summary is settled for
// the current identity: the first type in scope, else vpcs (a failed lookup
// included). The owner exposes a summary only for the identity it was
// fetched for and drops stale generations; this watcher stops on unmount,
// and a route that already left the section base is not replaced.
function land() {
  if (type.value || route.path.replace(/\/+$/, '') !== NETWORK_PATH) return
  if (!auth.permissions.includes('assets:resource:read')) return
  let target: NetworkType
  if (scope.value) target = networkLanding(scope.value.has_read_grant ? scope.value.families : null)
  else if (failed.value) target = 'vpcs'
  else return
  void router.replace({ path: `${NETWORK_PATH}/${target}`, query: route.query, hash: route.hash })
}
watch([scope, failed, () => route.path, () => auth.permissions.join('|')], land, { immediate: true })
</script>

<style scoped lang="scss">
.network-section { display: flex; flex-direction: column; gap: 12px; align-items: stretch; }
.network-section > :deep(.ant-segmented) { align-self: flex-start; }
.network-pending { display: flex; justify-content: center; padding: 48px 0; }
</style>
