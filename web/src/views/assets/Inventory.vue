<template>
  <div class="inventory-page">
    <div :key="auth.permissions.join('|')">
      <!-- The link needs read (the policy list route) and write (configuring). -->
      <!-- The network section owns its no-scope state below its type switch. -->
      <a-empty v-if="noScope && active && active !== 'network'" data-testid="no-asset-scope" :description="$t('assets.scope.none')">
        <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ $t('assets.scope.configure') }}</router-link>
      </a-empty>
      <!-- A read grant that leaves out this section's family (for example a
           database-only policy on compute). -->
      <a-empty v-else-if="familyOutOfScope" data-testid="no-family-scope" :description="$t('assets.scope.family_none')">
        <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ $t('assets.scope.configure') }}</router-link>
      </a-empty>
      <Instances v-else-if="active === 'compute'" />
      <NetworkSection v-else-if="active === 'network'" />
      <Databases v-else-if="active === 'databases'" />
      <Search v-else-if="active === 'search'" />
      <Changes v-else-if="active === 'changes'" />
      <a-empty v-else :description="$t('errors.403_title')" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { sectionGroups, useSections } from '@/hooks/useSectionNav'
import { provideAssetsScopeState } from '@/views/assets/scope'
import { sectionFamilies } from '@/views/assets/sections'
import NetworkSection from '@/views/assets/NetworkSection.vue'
import Instances from '@/views/assets/instances/List.vue'
import Databases from '@/views/assets/databases/List.vue'
import Search from '@/views/assets/search/List.vue'
import Changes from '@/views/assets/changes/List.vue'

const auth = useAuthStore()
// The section navigation lives in the app header (useSectionNav).
const { active } = useSections(sectionGroups.inventory)

// The owner loads only for a signed-in resource reader.
const { scope } = provideAssetsScopeState(() => auth.permissions.includes('assets:resource:read'))
// Only a fetched summary without a read grant shows the notice; an unknown
// scope (loading or failed) leaves the lists to report their own state.
const noScope = computed(() => scope.value?.has_read_grant === false)
// The same rule per family section: only a fetched summary that leaves out
// the section's family shows the state.
const familyOutOfScope = computed(() => {
  const family = active.value ? sectionFamilies[active.value] : undefined
  return !!family && !!scope.value && !scope.value.families.includes(family)
})
</script>

<style scoped lang="scss">
.inventory-page { display: flex; flex-direction: column; gap: 12px; }
</style>
