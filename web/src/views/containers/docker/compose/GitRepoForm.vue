<template>
  <a-modal
    :open="open"
    :title="isEdit ? $t('docker.git.edit') : $t('docker.git.create')"
    :confirm-loading="saving"
    width="640px"
    destroy-on-close
    @cancel="emit('update:open', false)"
  >
    <a-form ref="formRef" :model="form" layout="vertical" :rules="rules">
      <a-form-item :label="$t('docker.git.name')" name="name">
        <a-input v-model:value="form.name" class="f-name" :maxlength="128" />
      </a-form-item>
      <a-form-item :label="$t('docker.git.description')" name="description">
        <a-textarea v-model:value="form.description" :rows="2" :maxlength="4096" />
      </a-form-item>
      <a-form-item :label="$t('docker.git.url')" name="url">
        <a-input v-model:value="form.url" class="f-url" :maxlength="512" placeholder="git@git.example.com:team/app.git" />
        <div v-if="mismatch" class="url-auth-error">{{ $t('docker.git.url_auth_mismatch') }}</div>
      </a-form-item>
      <a-form-item :label="$t('docker.git.auth')" name="auth_type">
        <a-radio-group v-model:value="form.auth_type">
          <a-radio-button value="none">{{ $t('docker.git.auth_none') }}</a-radio-button>
          <a-radio-button value="ssh_key">{{ $t('docker.git.auth_ssh_key') }}</a-radio-button>
          <a-radio-button value="token">{{ $t('docker.git.auth_token') }}</a-radio-button>
        </a-radio-group>
      </a-form-item>
      <template v-if="form.auth_type === 'ssh_key'">
        <a-form-item :label="$t('docker.git.ssh_key')" name="ssh_key_id">
          <a-space>
            <a-select
              v-model:value="form.ssh_key_id"
              :options="keyOptions"
              :loading="loadingKeys"
              :placeholder="$t('docker.git.ssh_key')"
              option-filter-prop="label"
              show-search
              style="width: 320px"
            />
            <a-button :loading="loadingKeys" :title="$t('common.refresh')" @click="reloadKeys">
              <template #icon><ReloadOutlined /></template>
            </a-button>
            <a class="ssh-keys-link" href="/credentials/ssh-keys" target="_blank" rel="noopener">{{ $t('docker.git.ssh_key_manage') }}</a>
          </a-space>
          <div class="hint">{{ $t('docker.git.ssh_hint') }}</div>
        </a-form-item>
      </template>
      <template v-else-if="form.auth_type === 'token'">
        <a-form-item :label="$t('docker.git.username')" name="username">
          <a-input v-model:value="form.username" class="f-username" :maxlength="128" autocomplete="off" />
        </a-form-item>
        <a-form-item :label="$t('docker.git.token')" name="token">
          <a-input-password
            v-model:value="form.token"
            class="f-token"
            :maxlength="4096"
            autocomplete="new-password"
            :placeholder="keepsToken ? $t('docker.git.token_keep') : undefined"
          />
        </a-form-item>
      </template>
    </a-form>
    <div v-if="probe" class="probe-result">
      <a-alert v-if="probe.ok" type="success" show-icon>
        <div>{{ $t('docker.git.probe_branches', { count: probe.branches?.length ?? 0 }) }}</div>
        <div v-if="probe.default_branch">{{ $t('docker.git.probe_default', { branch: probe.default_branch }) }}</div>
        <div v-if="probe.host_key_fingerprint">
          {{ $t('docker.git.probe_fingerprint') }} <code class="fingerprint">{{ probe.host_key_fingerprint }}</code>
        </div>
      </a-alert>
      <a-alert v-else type="error" show-icon :message="probe.message || $t('docker.git.test_failed')" />
    </div>
    <template #footer>
      <a-button @click="emit('update:open', false)">{{ $t('common.cancel') }}</a-button>
      <a-button class="test-connection" :loading="testing" @click="onTest">{{ $t('docker.git.test_connection') }}</a-button>
      <a-button class="save-repo" type="primary" :loading="saving" @click="onOk">{{ $t('common.save') }}</a-button>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, inject, reactive, ref, watch } from 'vue'
import { message, type FormInstance } from 'ant-design-vue'
import { ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from '@/hooks/useI18n'
import { errorText } from '../scope'
import type { DockerGitRepoApi } from '@/api/docker/git-repo'
import type { SshKeyApi } from '@/api/credentials/ssh-key'
import type {
  GitAuthType, GitRepo, GitRepoProbeRequest, GitRepoTestResult, GitRepoUpdateRequest,
} from '@/types/docker'

const props = defineProps<{ open: boolean; initial?: GitRepo | null }>()
const emit = defineEmits<{ 'update:open': [open: boolean]; saved: [] }>()

const { t } = useI18n()
const repoApi = inject<DockerGitRepoApi>('dockerGitRepoApi')!
const sshKeyApi = inject<SshKeyApi>('sshKeyApi')!
const formRef = ref<FormInstance>()
const saving = ref(false)
const testing = ref(false)
const probe = ref<GitRepoTestResult | null>(null)
const isEdit = computed(() => !!props.initial)
// Editing a token repository may leave the token blank to keep the stored one.
const keepsToken = computed(() => props.initial?.auth_type === 'token' && props.initial.has_token)

interface FormShape {
  name: string
  description: string
  url: string
  auth_type: GitAuthType
  ssh_key_id: number | undefined
  username: string
  token: string
}
const blank = (): FormShape => ({
  name: '', description: '', url: '', auth_type: 'none', ssh_key_id: undefined, username: '', token: '',
})
const form = reactive<FormShape>(blank())

// ssh://… and scp-like git@host:path URLs use SSH; http(s):// uses HTTPS.
function urlKind(url: string): 'ssh' | 'http' | null {
  const value = url.trim()
  if (/^https?:\/\//i.test(value)) return 'http'
  if (/^ssh:\/\//i.test(value) || /^[\w.-]+@[^/:\s]+:/.test(value)) return 'ssh'
  return null
}
const mismatch = computed(() => {
  const kind = urlKind(form.url)
  return (kind === 'ssh' && form.auth_type !== 'ssh_key') || (kind === 'http' && form.auth_type === 'ssh_key')
})

watch(() => form.url, url => {
  const kind = urlKind(url)
  if (kind === 'ssh') form.auth_type = 'ssh_key'
  else if (kind === 'http' && form.auth_type === 'ssh_key') form.auth_type = 'none'
})

const required = computed(() => [{ required: true, message: t('form.required') }])
const rules = computed(() => ({
  name: required.value,
  url: required.value,
  ssh_key_id: form.auth_type === 'ssh_key' ? [{ required: true, type: 'number' as const, message: t('form.required') }] : [],
  token: form.auth_type === 'token' && !keepsToken.value ? required.value : [],
}))

const loadingKeys = ref(false)
const keys = ref<Array<{ id: number; name: string; username: string }>>([])
const keyOptions = computed(() => {
  const options = keys.value.map(key => ({ value: key.id, label: key.name }))
  const current = props.initial
  if (current?.ssh_key_id && !options.some(option => option.value === current.ssh_key_id)) {
    options.unshift({ value: current.ssh_key_id, label: current.ssh_key_name || `#${current.ssh_key_id}` })
  }
  return options
})

async function reloadKeys() {
  if (loadingKeys.value) return
  loadingKeys.value = true
  try {
    keys.value = (await sshKeyApi.list({ page: 1, page_size: 200 })).items
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    loadingKeys.value = false
  }
}
async function loadKeys() {
  if (!keys.value.length) await reloadKeys()
}

watch(() => form.auth_type, type => { if (props.open && type === 'ssh_key') void loadKeys() })

watch(() => props.open, open => {
  form.token = ''
  probe.value = null
  if (!open) return
  keys.value = []
  const initial = props.initial
  Object.assign(form, blank(), initial ? {
    name: initial.name,
    description: initial.description ?? '',
    url: initial.url,
    auth_type: initial.auth_type,
    ssh_key_id: initial.ssh_key_id,
    username: initial.username,
  } : {})
  if (form.auth_type === 'ssh_key') void loadKeys()
}, { immediate: true })

function updatePatch(initial: GitRepo): GitRepoUpdateRequest {
  const patch: GitRepoUpdateRequest = {}
  if (form.name !== initial.name) patch.name = form.name
  if (form.description !== (initial.description ?? '')) patch.description = form.description
  if (form.url !== initial.url) patch.url = form.url
  if (form.auth_type !== initial.auth_type) patch.auth_type = form.auth_type
  if (form.auth_type === 'ssh_key' && form.ssh_key_id !== initial.ssh_key_id) patch.ssh_key_id = form.ssh_key_id
  if (form.auth_type === 'token') {
    if (form.username !== initial.username) patch.username = form.username
    if (form.token) patch.token = form.token
  }
  return patch
}

function probeBody(): GitRepoProbeRequest {
  const body: GitRepoProbeRequest = { url: form.url, auth_type: form.auth_type }
  if (form.auth_type === 'ssh_key') body.ssh_key_id = form.ssh_key_id
  if (form.auth_type === 'token') {
    body.username = form.username || undefined
    if (form.token) body.token = form.token
  }
  if (props.initial) body.repo_id = props.initial.id
  return body
}

async function validate(): Promise<boolean> {
  if (mismatch.value) return false
  try {
    await formRef.value?.validate()
    return true
  } catch {
    return false
  }
}

async function runProbe(): Promise<boolean> {
  const result = await repoApi.probe(probeBody())
  probe.value = result
  if (!result.ok) message.error(result.message || t('docker.git.test_failed'))
  return result.ok
}

async function onTest() {
  if (!(await validate())) return
  testing.value = true
  try {
    await runProbe()
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    testing.value = false
  }
}

async function onOk() {
  if (!(await validate())) return
  saving.value = true
  try {
    if (!(await runProbe())) return
    if (props.initial) {
      const patch = updatePatch(props.initial)
      if (Object.keys(patch).length) await repoApi.update(props.initial.id, patch)
      message.success(t('docker.git.updated'))
    } else {
      await repoApi.create({
        name: form.name,
        description: form.description || undefined,
        url: form.url,
        auth_type: form.auth_type,
        ssh_key_id: form.auth_type === 'ssh_key' ? form.ssh_key_id : undefined,
        username: form.auth_type === 'token' ? form.username || undefined : undefined,
        token: form.auth_type === 'token' ? form.token : undefined,
      })
      message.success(t('docker.git.created'))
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
.url-auth-error { color: var(--ant-color-error, #ff4d4f); font-size: 12px; margin-top: 4px; }
.probe-result { margin-top: 8px; }
</style>
