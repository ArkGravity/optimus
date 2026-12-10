<template>
  <div class="inventory-page">
    <div :key="auth.permissions.join('|')">
      <Accounts v-if="active === 'accounts'" />
      <VPCs v-else-if="active === 'vpcs'" />
      <Firewalls v-else-if="active === 'firewalls'" />
      <Instances v-else-if="active === 'instances'" />
      <Databases v-else-if="active === 'databases'" />
      <SyncRuns v-else-if="active === 'sync-runs'" />
      <a-empty v-else :description="$t('errors.403_title')" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { useAuthStore } from '@/stores/auth'
import { sectionGroups, useSections } from '@/hooks/useSectionNav'
import Accounts from '@/views/assets/cloud-accounts/List.vue'
import VPCs from '@/views/assets/vpcs/List.vue'
import Firewalls from '@/views/assets/firewalls/List.vue'
import Instances from '@/views/assets/instances/List.vue'
import Databases from '@/views/assets/databases/List.vue'
import SyncRuns from '@/views/assets/sync-runs/List.vue'

const auth = useAuthStore()
// The section navigation lives in the app header (useSectionNav).
const { active } = useSections(sectionGroups.inventory)
</script>

<style scoped lang="scss">
.inventory-page { display: flex; flex-direction: column; gap: 12px; }
</style>
