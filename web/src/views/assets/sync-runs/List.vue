<template>
  <div class="sync-section">
    <a-segmented data-testid="sync-view" :value="view" :options="viewOptions" @change="setView" />
    <Health v-if="view === 'health'" />
    <Runs v-else />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from '@/hooks/useI18n'
import Health from './Health.vue'
import Runs from './Runs.vue'

type SyncView = 'runs' | 'health'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
// The view lives in the URL (?view=health) so health links and Back work.
const view = computed<SyncView>(() => route.query.view === 'health' ? 'health' : 'runs')
const viewOptions = computed(() => [
  { value: 'runs', label: t('assets.sync_health.view.runs') },
  { value: 'health', label: t('assets.sync_health.view.health') },
])

// Switching drops the other view's URL filters; runs keep their restored
// workspace filters.
function setView(value: string | number) {
  const next: SyncView = value === 'health' ? 'health' : 'runs'
  if (next === view.value) return
  void router.push({ path: route.path, query: next === 'health' ? { view: 'health' } : {} })
}
</script>

<style scoped>
.sync-section { display: flex; flex-direction: column; gap: 12px; align-items: stretch; }
.sync-section > :deep(.ant-segmented) { align-self: flex-start; }
</style>
