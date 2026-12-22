<template>
  <a-modal
    :open="open"
    :title="isEdit ? $t('docker.compose.edit') : $t('docker.compose.create')"
    :confirm-loading="saving"
    width="640px"
    destroy-on-close
    @cancel="emit('update:open', false)"
  >
    <a-form ref="formRef" :model="form" layout="vertical" :rules="rules">
      <a-form-item :label="$t('docker.compose.name')" name="name">
        <a-input v-model:value="form.name" class="f-name" :maxlength="128" />
      </a-form-item>
      <a-form-item :label="$t('docker.compose.description')" name="description">
        <a-textarea v-model:value="form.description" :rows="2" :maxlength="4096" />
      </a-form-item>
      <a-form-item :label="$t('docker.compose.repo')" name="repo_id">
        <a-select
          v-model:value="form.repo_id"
          class="f-repo"
          :options="repoOptions"
          :loading="loadingRepos"
          option-filter-prop="label"
          show-search
          @change="onRepoChange"
        />
        <div v-if="reposError" class="repos-error">{{ reposError }}</div>
        <a class="manage-git-repos hint" href="/credentials/git-repos" target="_blank" rel="noopener">
          {{ $t('docker.compose.manage_git_repos') }}
        </a>
      </a-form-item>
      <a-form-item :label="$t('docker.compose.branch')" name="branch">
        <a-select
          v-model:value="form.branch"
          class="f-branch"
          :options="branchOptions"
          :loading="loadingBranches"
          :disabled="!form.repo_id"
          option-filter-prop="label"
          show-search
          @change="onBranchChange"
        />
      </a-form-item>
      <a-form-item :label="$t('docker.compose.path')" name="path">
        <a-select
          v-model:value="form.path"
          class="f-path"
          :options="dirOptions"
          :loading="loadingDirs"
          :disabled="!form.branch"
          :placeholder="$t('docker.compose.path_hint')"
          option-filter-prop="label"
          show-search
          allow-clear
        />
      </a-form-item>
      <a-form-item :label="$t('docker.compose.host')" name="host_id">
        <a-select
          v-model:value="form.host_id"
          class="f-host"
          :options="hostOptions"
          :loading="loadingHosts"
          :disabled="locked"
          option-filter-prop="label"
          show-search
        />
      </a-form-item>
      <a-form-item :label="$t('docker.compose.project')" name="project_name">
        <a-input v-model:value="form.project_name" class="f-project" :maxlength="63" :disabled="locked" />
        <div class="hint">{{ locked ? $t('docker.compose.locked_hint') : $t('docker.compose.project_hint') }}</div>
      </a-form-item>
    </a-form>
    <template #footer>
      <a-button @click="emit('update:open', false)">{{ $t('common.cancel') }}</a-button>
      <a-button class="save-app" type="primary" :loading="saving" @click="onOk">{{ $t('common.save') }}</a-button>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, inject, reactive, ref, watch } from 'vue'
import { message, type FormInstance } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { isBizError } from '@/utils/http-error'
import { errorText } from '../scope'
import type { DockerComposeAppApi } from '@/api/docker/compose-app'
import type { GitRepoApi } from '@/api/credentials/git-repo'
import type { DockerHostApi } from '@/api/docker/host'
import type { ComposeApp, ComposeAppUpdateRequest, DockerHost } from '@/types/docker'
import type { GitRepo } from '@/types/git-repo'

const FORBIDDEN = 40301
const props = defineProps<{ open: boolean; initial?: ComposeApp | null }>()
const emit = defineEmits<{ 'update:open': [open: boolean]; saved: [] }>()

const { t } = useI18n()
const appApi = inject<DockerComposeAppApi>('dockerComposeAppApi')!
const repoApi = inject<GitRepoApi>('gitRepoApi')!
const hostApi = inject<DockerHostApi>('dockerHostApi')!
const formRef = ref<FormInstance>()
const saving = ref(false)
const isEdit = computed(() => !!props.initial)
// The host and project name are immutable once the application was deployed.
const locked = computed(() => !!props.initial?.ever_deployed)

interface FormShape {
  name: string
  description: string
  repo_id: number | undefined
  branch: string | undefined
  path: string | undefined
  host_id: number | undefined
  project_name: string
}
const blank = (): FormShape => ({
  name: '', description: '', repo_id: undefined, branch: undefined, path: undefined, host_id: undefined, project_name: '',
})
const form = reactive<FormShape>(blank())

const required = computed(() => [{ required: true, message: t('form.required') }])
const rules = computed(() => ({
  name: required.value,
  repo_id: [{ required: true, type: 'number' as const, message: t('form.required') }],
  branch: required.value,
  host_id: [{ required: true, type: 'number' as const, message: t('form.required') }],
  project_name: [
    ...required.value,
    { pattern: /^[a-z0-9][a-z0-9_-]*$/, message: t('docker.compose.project_invalid') },
  ],
}))

const repos = ref<GitRepo[]>([])
const hosts = ref<DockerHost[]>([])
const branches = ref<string[]>([])
const dirs = ref<string[]>([])
const loadingRepos = ref(false)
// Listing repositories needs credentials:git_repo:read; say so instead of
// showing an empty picker.
const reposError = ref('')
const loadingHosts = ref(false)
const loadingBranches = ref(false)
const loadingDirs = ref(false)

const withCurrent = (options: string[], current?: string) =>
  [...new Set(current ? [current, ...options] : options)].map(value => ({ value, label: value }))
const repoOptions = computed(() => repos.value.map(repo => ({ value: repo.id, label: repo.name })))
const hostOptions = computed(() => hosts.value.map(host => ({ value: host.id, label: host.name })))
const branchOptions = computed(() => withCurrent(branches.value, form.branch))
const dirOptions = computed(() => withCurrent(dirs.value, form.path))

async function loadBranches(repoId: number) {
  loadingBranches.value = true
  try {
    const result = await repoApi.branches(repoId)
    if (form.repo_id !== repoId) return
    branches.value = result.branches
    if (!form.branch && result.default_branch) {
      form.branch = result.default_branch
      void loadDirs()
    }
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    loadingBranches.value = false
  }
}

async function loadDirs() {
  const repoId = form.repo_id
  const branch = form.branch
  if (!repoId || !branch) return
  loadingDirs.value = true
  try {
    const result = await appApi.repoDirs(repoId, branch)
    if (form.repo_id === repoId && form.branch === branch) dirs.value = result.dirs
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    loadingDirs.value = false
  }
}

function onRepoChange(id: number) {
  form.branch = undefined
  form.path = undefined
  branches.value = []
  dirs.value = []
  void loadBranches(id)
}

function onBranchChange() {
  form.path = undefined
  dirs.value = []
  void loadDirs()
}

async function loadOptions() {
  loadingRepos.value = true
  loadingHosts.value = true
  reposError.value = ''
  try {
    repos.value = (await repoApi.list({ page: 1, page_size: 200 })).items
  } catch (error) {
    repos.value = []
    reposError.value = isBizError(error) && error.code === FORBIDDEN
      ? t('docker.compose.git_repos_load_failed')
      : errorText(error, t('network.error'))
  } finally {
    loadingRepos.value = false
  }
  try {
    hosts.value = (await hostApi.list({ page: 1, page_size: 200 })).items
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    loadingHosts.value = false
  }
}

watch(() => props.open, open => {
  if (!open) return
  branches.value = []
  dirs.value = []
  const initial = props.initial
  Object.assign(form, blank(), initial ? {
    name: initial.name,
    description: initial.description ?? '',
    repo_id: initial.repo_id,
    branch: initial.branch,
    path: initial.path || undefined,
    host_id: initial.host_id,
    project_name: initial.project_name,
  } : {})
  void loadOptions()
  if (initial) {
    void loadBranches(initial.repo_id)
    void loadDirs()
  }
}, { immediate: true })

function updatePatch(initial: ComposeApp): ComposeAppUpdateRequest {
  const patch: ComposeAppUpdateRequest = {}
  if (form.name !== initial.name) patch.name = form.name
  if (form.description !== (initial.description ?? '')) patch.description = form.description
  if (form.repo_id !== initial.repo_id) patch.repo_id = form.repo_id
  if (form.branch !== initial.branch) patch.branch = form.branch
  if ((form.path ?? '') !== initial.path) patch.path = form.path ?? ''
  if (!locked.value) {
    if (form.host_id !== initial.host_id) patch.host_id = form.host_id
    if (form.project_name !== initial.project_name) patch.project_name = form.project_name
  }
  return patch
}

async function onOk() {
  try {
    await formRef.value?.validate()
  } catch {
    return
  }
  saving.value = true
  try {
    if (props.initial) {
      const patch = updatePatch(props.initial)
      if (Object.keys(patch).length) await appApi.update(props.initial.id, patch)
      message.success(t('docker.compose.updated'))
    } else {
      await appApi.create({
        name: form.name,
        description: form.description || undefined,
        repo_id: form.repo_id!,
        branch: form.branch!,
        path: form.path || undefined,
        host_id: form.host_id!,
        project_name: form.project_name,
      })
      message.success(t('docker.compose.created'))
    }
    emit('update:open', false)
    emit('saved')
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    saving.value = false
  }
}
</script>

<style scoped lang="scss">
.hint { color: var(--ant-color-text-tertiary); font-size: 12px; margin-top: 4px; }
.manage-git-repos { display: inline-block; }
.repos-error { color: var(--ant-color-error, #ff4d4f); font-size: 12px; margin-top: 4px; }
</style>
