<template>
  <a-card class="resource-card">
    <a-space class="resource-toolbar" wrap>
      <a-input-search
        v-model:value="search"
        allow-clear
        style="width: 260px"
        :placeholder="$t('docker.compose.search')"
        @search="onSearch"
      />
      <a-button :loading="table.loading.value" @click="reload">
        <template #icon><ReloadOutlined /></template>
        {{ $t('common.refresh') }}
      </a-button>
      <a-button v-permission="WRITE" type="primary" class="create-app" @click="openCreate">
        <template #icon><PlusOutlined /></template>
        {{ $t('docker.compose.create') }}
      </a-button>
    </a-space>

    <a-table
      :columns="columns"
      :data-source="table.items.value"
      :loading="table.loading.value"
      :pagination="false"
      :scroll="{ x: 'max-content' }"
      row-key="id"
      size="small"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <router-link class="app-link" :to="detailPath(record.id)">{{ record.name }}</router-link>
        </template>
        <template v-else-if="column.key === 'source'">{{ record.repo_name }}@{{ record.branch }}:{{ record.path || '.' }}</template>
        <template v-else-if="column.key === 'state'">
          <a-badge :status="stateBadge(record.runtime_state)" :text="$t(`docker.compose.state.${record.runtime_state}`)" />
          <a-tooltip v-if="liveOf(record.id)" :title="liveOf(record.id)?.reasons?.join('\n') || undefined">
            <a-badge class="live-status" :status="liveBadge(liveOf(record.id)!.status)" :text="$t(`docker.compose.live.${liveOf(record.id)!.status}`)" />
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'sha'">{{ shortSha(record.last_deployed_sha) }}</template>
        <template v-else-if="column.key === 'result'">
          <a-badge
            v-if="record.last_deploy_status"
            :status="resultBadge(record.last_deploy_status)"
            :text="$t(`docker.compose.result.${record.last_deploy_status}`)"
          />
          <template v-else>-</template>
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-space>
            <a class="check-app" :class="{ disabled: checking[record.id] }" @click="check(record)">{{ $t('docker.compose.check') }}</a>
            <router-link v-permission="DEPLOY" class="deploy-app" :to="actionPath(record.id, 'up')">{{ $t('docker.compose.deploy') }}</router-link>
            <router-link v-permission="DEPLOY" class="pull-app" :to="actionPath(record.id, 'pull')">{{ $t('docker.compose.pull') }}</router-link>
            <router-link v-permission="DEPLOY" class="down-app danger" :to="actionPath(record.id, 'down')">{{ $t('docker.compose.down') }}</router-link>
            <a v-permission="WRITE" class="edit-app" @click="openEdit(record)">{{ $t('common.edit') }}</a>
          </a-space>
        </template>
      </template>
    </a-table>

    <a-pagination
      class="u-mt-16"
      :current="table.page.value"
      :page-size="table.pageSize.value"
      :total="table.total.value"
      show-size-changer
      @change="table.setPage"
      @show-size-change="(_: number, size: number) => table.setPageSize(size)"
    />

    <AppForm v-model:open="formOpen" :initial="editing" @saved="reload" />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from '@/hooks/useI18n'
import { usePageState } from '@/hooks/usePageState'
import { useTable } from '@/hooks/useTable'
import AppForm from './AppForm.vue'
import { errorText } from '../scope'
import type { DockerComposeAppApi } from '@/api/docker/compose-app'
import type { ComposeApp, ComposeDeployAction, ComposeStatus } from '@/types/docker'

const WRITE = 'docker:compose:write'
const DEPLOY = 'docker:compose:deploy'
const { t } = useI18n()
const appApi = inject<DockerComposeAppApi>('dockerComposeAppApi')!
const search = ref('')
usePageState({ search })

const table = useTable<ComposeApp, { search?: string }>({
  fetcher: async ({ page, pageSize, filters }) => {
    const result = await appApi.list({ page, page_size: pageSize, search: filters?.search || undefined })
    return { items: result.items, total: result.total }
  },
})

const columns = computed(() => [
  { key: 'name', title: t('docker.compose.name'), dataIndex: 'name' },
  { key: 'source', title: t('docker.compose.source') },
  { key: 'host', title: t('docker.compose.host'), dataIndex: 'host_name' },
  { key: 'project', title: t('docker.compose.project'), dataIndex: 'project_name' },
  { key: 'state', title: t('docker.compose.status') },
  { key: 'sha', title: t('docker.compose.deployed_sha') },
  { key: 'result', title: t('docker.compose.last_result') },
  { key: 'actions', title: t('common.actions') },
])

const formOpen = ref(false)
const editing = ref<ComposeApp | null>(null)
const checking = reactive<Record<number, boolean>>({})
const live = reactive<Record<number, ComposeStatus>>({})

// The detail page (docker compose detail route) owns the deploy dialogs; the
// row actions deep-link there with the requested action.
const detailPath = (id: number) => `/containers/docker/compose/${id}`
const actionPath = (id: number, action: ComposeDeployAction) => `${detailPath(id)}?action=${action}`
const liveOf = (id: number): ComposeStatus | undefined => live[id]
const shortSha = (sha: string) => (sha ? sha.slice(0, 7) : '-')

function stateBadge(state: string) {
  return state === 'deployed' ? 'success' : state === 'stopped' ? 'warning' : 'default'
}
function liveBadge(status: string) {
  return status === 'synced' ? 'success' : status === 'out_of_sync' ? 'warning' : status === 'unknown' ? 'error' : 'default'
}
function resultBadge(status: string) {
  return status === 'succeeded' ? 'success' : status === 'failed' ? 'error' : 'processing'
}

function onSearch(value: string) {
  void table.setFilters({ search: value.trim() || undefined }).catch(error => message.error(errorText(error, t('network.error'))))
}

function openCreate() {
  editing.value = null
  formOpen.value = true
}

async function openEdit(app: ComposeApp) {
  try {
    editing.value = await appApi.get(app.id)
    formOpen.value = true
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  }
}

// On-demand live status; one request per click, never polled.
async function check(app: ComposeApp) {
  if (checking[app.id]) return
  checking[app.id] = true
  try {
    live[app.id] = await appApi.status(app.id)
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    checking[app.id] = false
  }
}

function reload() {
  void table.reload().catch(error => message.error(errorText(error, t('network.error'))))
}

onMounted(reload)
</script>

<style scoped lang="scss">
.danger { color: var(--ant-color-error, #ff4d4f); }
.disabled { opacity: 0.5; pointer-events: none; }
.live-status { margin-left: 8px; }
</style>
