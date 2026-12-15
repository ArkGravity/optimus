<template>
  <div class="compose-page">
    <a-radio-group v-model:value="resource" button-style="solid" class="resource-switch">
      <a-radio-button value="apps">{{ $t('docker.compose.apps') }}</a-radio-button>
      <a-radio-button value="repos">{{ $t('docker.git.repos') }}</a-radio-button>
    </a-radio-group>
    <Apps v-if="resource === 'apps'" />
    <GitRepos v-else />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { usePageState } from '@/hooks/usePageState'
import Apps from './Apps.vue'
import GitRepos from './GitRepos.vue'

const resource = ref<'apps' | 'repos'>('apps')
usePageState({ resource })
</script>

<style scoped lang="scss">
.compose-page { display: flex; flex-direction: column; gap: 12px; }
</style>
