<template>
  <div class="sync-center-page">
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
      <!-- Sync history is resource data and follows the same scope. -->
      <a-empty v-else-if="noScope && active" data-testid="no-asset-scope" :description="$t('assets.scope.none')">
        <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ $t('assets.scope.configure') }}</router-link>
      </a-empty>
      <SyncRounds v-else-if="active === 'rounds'" />
      <SyncRuns v-else-if="active === 'runs'" />
      <a-empty v-else :description="$t('errors.403_title')" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { sectionGroups, useSections } from '@/hooks/useSectionNav'
import { anySectionOpen } from '@/utils/section-access'
import { provideAssetsScope } from '@/views/assets/scope'
import { syncSections } from '@/views/assets/sections'
import Accounts from '@/views/assets/cloud-accounts/List.vue'
import SyncRounds from '@/views/assets/sync-rounds/List.vue'
import SyncRuns from '@/views/assets/sync-runs/List.vue'

const auth = useAuthStore()
// The section navigation lives in the app header (useSectionNav).
const { active } = useSections(sectionGroups.sync)

// Account-only users keep the summary: any open Sync Center section suffices.
const scope = provideAssetsScope(() => anySectionOpen(syncSections, auth.permissions))
// Only a fetched summary without a read grant shows the notice; an unknown
// scope (loading or failed) leaves the lists to report their own state.
const noScope = computed(() => scope.value?.has_read_grant === false)
</script>

<style scoped lang="scss">
.sync-center-page { display: flex; flex-direction: column; gap: 12px; }
</style>
