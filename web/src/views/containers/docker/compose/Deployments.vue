<template>
  <div class="deployments">
    <a-table
      :columns="columns"
      :data-source="items"
      :loading="loading"
      :pagination="false"
      :custom-row="customRow"
      row-key="id"
      size="small"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'action'">{{ $t(`docker.compose.${record.action === 'up' ? 'deploy' : record.action}`) }}<span v-if="record.remove_volumes"> (-v)</span></template>
        <template v-else-if="column.key === 'sha'">{{ record.commit_sha ? record.commit_sha.slice(0, 7) : '-' }}</template>
        <template v-else-if="column.key === 'status'">
          <a-badge :status="badge(record.status)" :text="$t(`docker.compose.result.${record.status}`)" />
        </template>
        <template v-else-if="column.key === 'created_at'">{{ formatTime(record.created_at) }}</template>
      </template>
    </a-table>
    <div v-if="selected" class="deployment-detail">
      <div v-if="selected.error" class="error-text">{{ selected.error }}</div>
      <pre class="deployment-output">{{ selected.output || $t('docker.compose.no_output') }}</pre>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { errorText, formatTime } from '../scope'
import type { DockerComposeAppApi } from '@/api/docker/compose-app'
import type { ComposeDeployment, ComposeDeploymentDetail } from '@/types/docker'

const POLL_MS = 3000

const props = defineProps<{ appId: number }>()
const emit = defineEmits<{ finished: [] }>()

const { t } = useI18n()
const appApi = inject<DockerComposeAppApi>('dockerComposeAppApi')!
// Deployment rows and output live only in this component, never in page state.
const items = ref<ComposeDeployment[]>([])
const selectedId = ref<number | null>(null)
const selected = ref<ComposeDeploymentDetail | null>(null)
const loading = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined
let disposed = false
let wasActive = false

const columns = computed(() => [
  { key: 'created_at', title: t('common.created_at') },
  { key: 'action', title: t('docker.compose.action') },
  { key: 'sha', title: t('docker.compose.deployed_sha') },
  { key: 'status', title: t('docker.compose.status') },
])

const isActive = (d?: ComposeDeployment) => d?.status === 'pending' || d?.status === 'running'
const badge = (status: string) => (status === 'succeeded' ? 'success' : status === 'failed' ? 'error' : 'processing')
const customRow = (record: ComposeDeployment) => ({ onClick: () => { selectedId.value = record.id; void loadDetail() } })

async function loadDetail() {
  const id = selectedId.value
  if (id === null) return
  try {
    const detail = await appApi.deployment(props.appId, id)
    if (!disposed && selectedId.value === id) selected.value = detail
  } catch (error) {
    if (!disposed) message.error(errorText(error, t('network.error')))
  }
}

async function load(first = false) {
  if (first) loading.value = true
  try {
    const result = await appApi.deployments(props.appId, { page: 1, page_size: 20 })
    if (disposed) return
    items.value = result.items
    // Follow the latest deployment until the user picks another one.
    if (selectedId.value === null || first || isActive(result.items[0])) selectedId.value = result.items[0]?.id ?? null
    await loadDetail()
  } catch (error) {
    if (!disposed) message.error(errorText(error, t('network.error')))
  } finally {
    loading.value = false
  }
  if (disposed) return
  const active = isActive(items.value[0])
  if (wasActive && !active) emit('finished')
  wasActive = active
  if (active) timer = setTimeout(() => { void load() }, POLL_MS)
}

onMounted(() => { void load(true) })
onBeforeUnmount(() => {
  disposed = true
  if (timer) clearTimeout(timer)
})
</script>

<style scoped lang="scss">
.deployment-output {
  max-height: 420px;
  margin-top: 12px;
  padding: 12px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  background: var(--ant-color-fill-quaternary, rgba(0, 0, 0, 0.04));
  border-radius: 6px;
}
</style>
