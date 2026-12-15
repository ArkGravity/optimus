<template>
  <div class="docker-page">
    <div :key="auth.permissions.join('|')">
      <Hosts v-if="active === 'hosts'" />
      <Images v-else-if="active === 'images'" />
      <Containers v-else-if="active === 'containers'" />
      <Compose v-else-if="active === 'compose'" />
      <a-empty v-else :description="$t('errors.403_title')" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { useAuthStore } from '@/stores/auth'
import { sectionGroups, useSections } from '@/hooks/useSectionNav'
import Hosts from './docker/Hosts.vue'
import Images from './docker/Images.vue'
import Containers from './docker/Containers.vue'
import Compose from './docker/compose/Compose.vue'

const auth = useAuthStore()
// The section navigation lives in the app header (useSectionNav).
const { active } = useSections(sectionGroups.docker)
</script>

<style scoped lang="scss">
.docker-page { display: flex; flex-direction: column; gap: 12px; }
</style>
