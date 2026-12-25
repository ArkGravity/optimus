<template>
  <a-tooltip v-if="tagStatus === 'not_applicable'" :title="t('assets.tags.status.not_applicable')">
    <span>—</span>
  </a-tooltip>
  <span v-else-if="tagStatus === 'not_collected'">{{ t('assets.tags.status.not_collected') }}</span>
  <span v-else-if="tagStatus === 'unknown'">
    <template v-if="pairs">{{ pairs }} </template><span class="tags-unknown">{{ t('assets.tags.status.unknown') }}</span>
  </span>
  <span v-else>{{ pairs || '—' }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/hooks/useI18n'
import type { TagStatus } from '@/types/assets'

const props = defineProps<{ tags: Record<string, string>; tagStatus: TagStatus }>()
const { t } = useI18n()
// Unknown rows may still carry historic pairs; they stay visible next to the status.
const pairs = computed(() => Object.entries(props.tags ?? {}).map(([key, value]) => `${key}=${value}`).join(', '))
</script>

<style scoped>
.tags-unknown { color: var(--ant-color-text-secondary); }
</style>
