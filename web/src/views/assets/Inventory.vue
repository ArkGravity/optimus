<template>
  <div class="inventory-page">
    <div :key="auth.permissions.join('|')">
      <!-- Action-only managers keep the account list (limited rows) beneath the notice.
           The link needs read (the policy list route) and write (configuring). -->
      <a-alert v-if="noScope && active === 'accounts'" class="u-mb-16" data-testid="no-asset-scope" type="info" show-icon>
        <template #message>
          {{ $t('assets.scope.none') }}
          <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ $t('assets.scope.configure') }}</router-link>
        </template>
      </a-alert>
      <Accounts v-if="active === 'accounts'" />
      <a-empty v-else-if="noScope && active" data-testid="no-asset-scope" :description="$t('assets.scope.none')">
        <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ $t('assets.scope.configure') }}</router-link>
      </a-empty>
      <!-- A read grant that leaves out this section's family (for example a
           database-only policy on the instance list). -->
      <a-empty v-else-if="familyOutOfScope" data-testid="no-family-scope" :description="$t('assets.scope.family_none')">
        <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ $t('assets.scope.configure') }}</router-link>
      </a-empty>
      <VPCs v-else-if="active === 'vpcs'" />
      <Firewalls v-else-if="active === 'firewalls'" />
      <Instances v-else-if="active === 'instances'" />
      <Databases v-else-if="active === 'databases'" />
      <Search v-else-if="active === 'search'" />
      <SyncRuns v-else-if="active === 'sync-runs'" />
      <a-empty v-else :description="$t('errors.403_title')" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, provide, ref, watch } from 'vue'
import type { AssetsScopeApi } from '@/api/assets/scope'
import { useAuthStore } from '@/stores/auth'
import { sectionGroups, useSections } from '@/hooks/useSectionNav'
import type { AssetsScopeSummary } from '@/types/assets'
import { assetsScopeKey, assetsScopeStatusKey } from '@/views/assets/scope'
import { sectionFamilies } from '@/views/assets/sections'
import Accounts from '@/views/assets/cloud-accounts/List.vue'
import VPCs from '@/views/assets/vpcs/List.vue'
import Firewalls from '@/views/assets/firewalls/List.vue'
import Instances from '@/views/assets/instances/List.vue'
import Databases from '@/views/assets/databases/List.vue'
import Search from '@/views/assets/search/List.vue'
import SyncRuns from '@/views/assets/sync-runs/List.vue'

const auth = useAuthStore()
// The section navigation lives in the app header (useSectionNav).
const { active } = useSections(sectionGroups.inventory)

const scopeApi = inject<AssetsScopeApi>('assetsScopeApi')!
const scope = ref<AssetsScopeSummary | null>(null)
const scopeLoading = ref(false)
const scopeFailed = ref(false)
provide(assetsScopeKey, scope)
provide(assetsScopeStatusKey, { loading: scopeLoading, failed: scopeFailed, retry: () => { void loadScope() } })
// Only a fetched summary without a read grant shows the notice; an unknown
// scope (loading or failed) leaves the lists to report their own state.
const noScope = computed(() => scope.value?.has_read_grant === false)
// The same rule per family section: only a fetched summary that leaves out
// the section's family shows the state.
const familyOutOfScope = computed(() => {
  const family = active.value ? sectionFamilies[active.value] : undefined
  return !!family && !!scope.value && !scope.value.families.includes(family)
})
let scopeGeneration = 0
let alive = true

async function loadScope() {
  const token = ++scopeGeneration
  const current = () => alive && token === scopeGeneration
  scope.value = null
  scopeFailed.value = false
  scopeLoading.value = true
  try {
    const summary = await scopeApi.get()
    if (current()) scope.value = summary
  } catch {
    // An unknown scope hides the notice and the create action; the lists
    // still surface their own request errors, and search shows the failure
    // with a retry.
    if (current()) scopeFailed.value = true
  } finally {
    if (current()) scopeLoading.value = false
  }
}
// The summary belongs to one identity and permission set.
watch([() => auth.permissions, () => auth.user?.id], () => { void loadScope() }, { immediate: true })
onBeforeUnmount(() => { alive = false; scopeGeneration++ })
</script>

<style scoped lang="scss">
.inventory-page { display: flex; flex-direction: column; gap: 12px; }
</style>
