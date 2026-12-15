<template>
  <a-card class="resource-card app-detail">
    <a-space class="resource-toolbar" wrap>
      <router-link class="back-link" to="/containers/docker/compose">{{ $t('common.button.back') }}</router-link>
      <span v-if="app" class="app-title">{{ app.name }}</span>
      <a-button :loading="loading" class="refresh-app" @click="reload">{{ $t('common.refresh') }}</a-button>
      <template v-if="app">
        <a-button v-permission="DEPLOY" type="primary" class="deploy-app" @click="openDialog('up')">{{ $t('docker.compose.deploy') }}</a-button>
        <a-button v-permission="DEPLOY" class="pull-app" @click="openDialog('pull')">{{ $t('docker.compose.pull') }}</a-button>
        <a-button v-permission="DEPLOY" danger class="down-app" @click="openDialog('down')">{{ $t('docker.compose.down') }}</a-button>
        <a-button v-permission="DELETE_PERMS" danger class="delete-app" @click="openDialog('delete')">{{ $t('common.delete') }}</a-button>
      </template>
    </a-space>

    <a-spin :spinning="loading">
      <a-tabs v-model:active-key="activeTab" destroy-inactive-tab-pane>
        <a-tab-pane key="overview" :tab="$t('docker.compose.tab_overview')">
          <a-descriptions v-if="app" :column="1" bordered size="small">
            <a-descriptions-item :label="$t('docker.compose.source')">{{ app.repo_name }}@{{ app.branch }}:{{ app.path || '.' }}</a-descriptions-item>
            <a-descriptions-item :label="$t('docker.compose.host')">{{ app.host_name }}</a-descriptions-item>
            <a-descriptions-item :label="$t('docker.compose.project')">{{ app.project_name }}</a-descriptions-item>
            <a-descriptions-item :label="$t('docker.compose.status')">
              <a-badge :status="liveBadge(status?.status)" :text="status ? $t(`docker.compose.live.${status.status}`) : $t(`docker.compose.state.${app.runtime_state}`)" />
              <div v-for="reason in status?.reasons ?? []" :key="reason" class="reason">{{ reasonText(reason) }}</div>
            </a-descriptions-item>
            <a-descriptions-item :label="$t('docker.compose.head_sha')"><code>{{ status?.head_sha || '-' }}</code></a-descriptions-item>
            <a-descriptions-item :label="$t('docker.compose.deployed_sha')"><code>{{ app.last_deployed_sha || '-' }}</code></a-descriptions-item>
          </a-descriptions>
        </a-tab-pane>

        <a-tab-pane key="services" :tab="$t('docker.compose.tab_services')">
          <a-table :columns="serviceColumns" :data-source="status?.services ?? []" :pagination="false" row-key="name" size="small">
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'images'">{{ (record.images ?? []).join(', ') || '-' }}</template>
              <template v-else-if="column.key === 'running'">{{ record.running }}/{{ record.total }}</template>
              <template v-else-if="column.key === 'drift'">
                <a-tag v-if="record.drift" color="warning">{{ $t('docker.compose.drift') }}</a-tag>
                <template v-else>-</template>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <a-tab-pane key="file" :tab="$t('docker.compose.tab_file')">
          <a-radio-group v-model:value="fileRef" :options="fileRefs" button-style="solid" class="file-ref" />
          <a-spin :spinning="fileLoading">
            <a-empty v-if="!files?.files.length && !fileLoading" />
            <div v-for="file in files?.files ?? []" :key="file.path" class="compose-file">
              <div class="compose-file-name">{{ file.path }}</div>
              <pre>{{ file.content }}</pre>
            </div>
          </a-spin>
        </a-tab-pane>

        <a-tab-pane key="env" :tab="$t('docker.compose.tab_env')">
          <EnvEditor v-if="app" v-permission="WRITE" :app-id="app.id" :keys="app.env_keys" @saved="onEnvSaved" />
          <div v-if="app && !canWrite">
            <a-tag v-for="key in app.env_keys" :key="key">{{ key }}</a-tag>
          </div>
        </a-tab-pane>

        <a-tab-pane key="deployments" :tab="$t('docker.compose.tab_deployments')">
          <Deployments v-if="app" :key="deploymentsKey" :app-id="app.id" @finished="reload" />
        </a-tab-pane>
      </a-tabs>
    </a-spin>

    <DeployDialog
      v-if="app"
      v-model:open="deployOpen"
      :action="deployAction"
      :head-sha="status?.head_sha"
      :deployed-sha="app.last_deployed_sha"
      :loading="submitting"
      @confirm="payload => submitDeploy(deployAction, payload)"
    />
    <DownDialog
      v-if="app"
      v-model:open="downOpen"
      :project-name="app.project_name"
      :volumes="volumes"
      :load-error="volumesError"
      :mode="downMode"
      :loading="submitting"
      @confirm="onDownConfirm"
    />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { useAuthStore } from '@/stores/auth'
import DeployDialog from './DeployDialog.vue'
import DownDialog from './DownDialog.vue'
import Deployments from './Deployments.vue'
import EnvEditor from './EnvEditor.vue'
import { errorText } from '../scope'
import type { DockerComposeAppApi } from '@/api/docker/compose-app'
import type { ComposeApp, ComposeDeployRequest, ComposeEnvKeys, ComposeFiles, ComposeStatus } from '@/types/docker'

const WRITE = 'docker:compose:write'
const DEPLOY = 'docker:compose:deploy'
const DELETE_PERMS = [WRITE, DEPLOY]

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const appApi = inject<DockerComposeAppApi>('dockerComposeAppApi')!
const appId = Number(route.params.id)

// Everything below is fetched per visit and kept in component state only;
// deployment output and environment values are never retained elsewhere.
const app = ref<ComposeApp | null>(null)
const status = ref<ComposeStatus | null>(null)
const loading = ref(false)
const activeTab = ref('overview')
const deploymentsKey = ref(0)

const canWrite = computed(() => auth.permissions.includes(WRITE))
const canDeploy = computed(() => auth.permissions.includes(DEPLOY))

const serviceColumns = computed(() => [
  { key: 'name', title: t('docker.compose.service'), dataIndex: 'name' },
  { key: 'expected_image', title: t('docker.compose.expected_image'), dataIndex: 'expected_image' },
  { key: 'images', title: t('docker.container.image') },
  { key: 'running', title: t('docker.compose.running') },
  { key: 'drift', title: t('docker.compose.drift') },
])

const liveBadge = (s?: string) => (s === 'synced' ? 'success' : s === 'out_of_sync' ? 'warning' : s === 'unknown' ? 'error' : 'default')
const reasonText = (reason: string) => t(`docker.compose.reason.${reason}`)

async function loadApp() {
  app.value = await appApi.get(appId)
}
async function loadStatus() {
  try {
    status.value = await appApi.status(appId)
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  }
}
async function reload() {
  loading.value = true
  try {
    await loadApp()
    await loadStatus()
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    loading.value = false
  }
}

// ---- Compose file ----
const fileRef = ref<'head' | 'deployed'>('head')
const files = ref<ComposeFiles | null>(null)
const fileLoading = ref(false)
const fileRefs = computed(() => [
  { value: 'head', label: t('docker.compose.file_head') },
  { value: 'deployed', label: t('docker.compose.file_deployed'), disabled: !app.value?.last_deployed_sha },
])
let fileRequest = 0
async function loadFiles() {
  const request = ++fileRequest
  fileLoading.value = true
  try {
    const result = await appApi.files(appId, fileRef.value)
    if (request === fileRequest) files.value = result
  } catch (error) {
    if (request === fileRequest) {
      files.value = null
      message.error(errorText(error, t('network.error')))
    }
  } finally {
    if (request === fileRequest) fileLoading.value = false
  }
}
watch([activeTab, fileRef], ([tab]) => { if (tab === 'file') void loadFiles() })

// ---- Environment ----
function onEnvSaved(result: ComposeEnvKeys) {
  if (!app.value) return
  app.value = { ...app.value, env_keys: result.keys, env_revision: result.revision }
  void loadStatus()
}

// ---- Dialogs ----
const deployOpen = ref(false)
const deployAction = ref<'up' | 'pull'>('up')
const downOpen = ref(false)
const downMode = ref<'down' | 'delete'>('down')
const volumes = ref<string[]>([])
const volumesError = ref(false)
const submitting = ref(false)

// Named volumes come from the newest up deployment that recorded any, even a
// failed one (the backend records volumes once an up reached Replace). All
// pages are walked; a failure is surfaced in the dialog.
const MAX_VOLUME_LOOKUPS = 20
async function loadVolumes() {
  volumes.value = []
  volumesError.value = false
  try {
    let lookups = 0
    for (let page = 1; ; page++) {
      const list = await appApi.deployments(appId, { page, page_size: 50 })
      for (const d of list.items) {
        if (d.action !== 'up') continue
        if (++lookups > MAX_VOLUME_LOOKUPS) { volumesError.value = true; return }
        const found = (await appApi.deployment(appId, d.id)).volumes ?? []
        if (found.length) { volumes.value = found; return }
      }
      if (!list.items.length || page * list.page_size >= list.total) return
    }
  } catch {
    volumes.value = []
    volumesError.value = true
  }
}

function openDialog(kind: 'up' | 'pull' | 'down' | 'delete') {
  if (kind === 'up' || kind === 'pull') {
    deployAction.value = kind
    deployOpen.value = true
    return
  }
  downMode.value = kind
  downOpen.value = true
  void loadVolumes()
}

async function submitDeploy(action: ComposeDeployRequest['action'], extra: Partial<ComposeDeployRequest>) {
  if (submitting.value) return
  submitting.value = true
  try {
    await appApi.deploy(appId, { action, ...extra })
    deployOpen.value = false
    downOpen.value = false
    message.success(t('docker.compose.deployment_started'))
    activeTab.value = 'deployments'
    deploymentsKey.value++
    void loadApp()
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    submitting.value = false
  }
}

async function onDownConfirm(payload: { mode?: 'teardown' | 'detach'; remove_volumes: boolean; confirm_project?: string }) {
  if (downMode.value === 'down') {
    await submitDeploy('down', payload)
    return
  }
  if (submitting.value) return
  submitting.value = true
  try {
    // Teardown is synchronous and can take minutes; the dialog shows a loading state.
    const result = await appApi.remove(appId, payload)
    downOpen.value = false
    if (result.leftover_note) message.warning(t('docker.compose.leftover_note'))
    else message.success(t('docker.compose.deleted'))
    void router.push('/containers/docker/compose')
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    submitting.value = false
  }
}

// Row actions deep-link here with ?action=; open once, then clear the query
// so a refresh does not reopen the dialog.
function consumeAction() {
  const action = route.query.action
  if (action === undefined) return
  if (canDeploy.value && (action === 'up' || action === 'pull' || action === 'down')) openDialog(action)
  void router.replace({ query: {} })
}

onMounted(async () => {
  await reload()
  if (app.value) consumeAction()
})
</script>

<style scoped lang="scss">
.app-title { font-weight: 600; }
.reason { margin-top: 4px; }
.file-ref { margin-bottom: 12px; }
.compose-file pre { max-height: 480px; padding: 12px; overflow: auto; background: var(--ant-color-fill-quaternary, rgba(0, 0, 0, 0.04)); border-radius: 6px; }
.compose-file-name { font-weight: 600; margin-bottom: 4px; }
</style>
