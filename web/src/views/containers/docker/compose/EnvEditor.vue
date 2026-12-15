<template>
  <div class="env-editor">
    <a-alert type="info" show-icon :message="$t('docker.compose.env_hint')" />
    <div class="env-keys">
      <span class="env-label">{{ $t('docker.compose.env_keys') }}</span>
      <span v-for="key in currentKeys" :key="key" class="env-key-item">
        <a-tag>{{ key }}</a-tag>
        <a-popconfirm :title="$t('docker.compose.env_remove_confirm', { key })" @confirm="remove(key)">
          <a class="remove-env">{{ $t('common.remove') }}</a>
        </a-popconfirm>
      </span>
      <span v-if="!currentKeys.length">-</span>
    </div>
    <div class="env-add">
      <a-input v-model:value="newKey" class="env-key" :placeholder="$t('docker.compose.env_key')" autocomplete="off" />
      <a-input-password v-model:value="newValue" class="env-value" :placeholder="$t('docker.compose.env_value')" autocomplete="new-password" />
      <a-button type="primary" class="add-env" :loading="saving" @click="add">{{ $t('docker.compose.env_add') }}</a-button>
    </div>
    <a-textarea
      v-model:value="bulk"
      class="env-bulk"
      :rows="5"
      :placeholder="$t('docker.compose.env_placeholder')"
      autocomplete="off"
      spellcheck="false"
    />
    <a-button class="apply-bulk" :loading="saving" @click="applyBulk">{{ $t('docker.compose.env_apply_bulk') }}</a-button>
  </div>
</template>

<script setup lang="ts">
import { inject, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { errorText } from '../scope'
import type { DockerComposeAppApi } from '@/api/docker/compose-app'
import type { ComposeEnvChange, ComposeEnvKeys } from '@/types/docker'

const props = defineProps<{ appId: number; keys: string[] }>()
const emit = defineEmits<{ saved: [result: ComposeEnvKeys] }>()

const { t } = useI18n()
const appApi = inject<DockerComposeAppApi>('dockerComposeAppApi')!
// Values are write-only: inputs start empty and are cleared after saving.
// Changes are merged server-side; nothing here implies removal of other keys.
// Nothing is stored in page state.
const newKey = ref('')
const newValue = ref('')
const bulk = ref('')
const saving = ref(false)
const currentKeys = ref<string[]>([...props.keys])
watch(() => props.keys, keys => { currentKeys.value = [...keys] })

const KEY = /^[A-Za-z_][A-Za-z0-9_]*$/

function parse(input: string): Record<string, string> | null {
  const vars: Record<string, string> = {}
  for (const raw of input.split('\n')) {
    const line = raw.replace(/\r$/, '')
    if (!line.trim() || line.trimStart().startsWith('#')) continue
    const index = line.indexOf('=')
    const key = index > 0 ? line.slice(0, index).trim() : ''
    if (!KEY.test(key)) return null
    vars[key] = line.slice(index + 1)
  }
  return vars
}

async function submit(change: ComposeEnvChange): Promise<boolean> {
  if (saving.value) return false
  saving.value = true
  try {
    const result = await appApi.putEnv(props.appId, change)
    currentKeys.value = result.keys
    message.success(t('docker.compose.env_saved'))
    emit('saved', result)
    return true
  } catch (error) {
    message.error(errorText(error, t('network.error')))
    return false
  } finally {
    saving.value = false
  }
}

async function add() {
  const key = newKey.value.trim()
  if (!KEY.test(key)) {
    message.error(t('docker.compose.env_invalid_key'))
    return
  }
  if (await submit({ set: { [key]: newValue.value } })) {
    newKey.value = ''
    newValue.value = ''
  }
}

async function applyBulk() {
  const vars = parse(bulk.value)
  if (!vars || !Object.keys(vars).length) {
    message.error(t('docker.compose.env_invalid'))
    return
  }
  if (await submit({ set: vars })) bulk.value = ''
}

function remove(key: string) {
  void submit({ unset: [key] })
}
</script>

<style scoped lang="scss">
.env-editor { display: flex; flex-direction: column; gap: 12px; }
.env-label { margin-right: 8px; }
.env-key-item { margin-right: 12px; white-space: nowrap; }
.env-add { display: flex; gap: 8px; }
.env-add .env-key { max-width: 220px; }
.env-add .env-value { max-width: 320px; }
</style>
