<template>
  <div class="kubernetes-page">
    <div :key="auth.permissions.join('|')">
      <Clusters v-if="active === 'clusters'" />
      <ClusterResources v-else-if="active === 'nodes' || active === 'namespaces'" :key="active" :section="active" />
      <Workloads v-else-if="active === 'workloads'" />
      <Network v-else-if="active === 'network'" />
      <Storage v-else-if="active === 'storage'" />
      <Configs v-else-if="active === 'configs'" />
      <a-empty v-else :description="$t('errors.403_title')" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { useAuthStore } from '@/stores/auth'
import { sectionGroups, useSections } from '@/hooks/useSectionNav'
import Clusters from '@/views/k8s/clusters/List.vue'
import ClusterResources from '@/views/k8s/cluster-resources/List.vue'
import Workloads from '@/views/k8s/workloads/List.vue'
import Network from '@/views/k8s/network/List.vue'
import Configs from '@/views/k8s/config/List.vue'
import Storage from '@/views/k8s/storage/List.vue'

const auth = useAuthStore()
// The section navigation lives in the app header (useSectionNav).
const { active } = useSections(sectionGroups.kubernetes)
</script>

<style scoped lang="scss">
.kubernetes-page { display: flex; flex-direction: column; gap: 12px; }
</style>
