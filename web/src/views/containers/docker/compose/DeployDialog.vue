<template>
  <a-modal
    :open="open"
    :title="action === 'pull' ? $t('docker.compose.pull_title') : $t('docker.compose.deploy_title')"
    :confirm-loading="loading"
    :ok-button-props="{ disabled: action === 'pull' && !deployedSha }"
    :ok-text="action === 'pull' ? $t('docker.compose.pull') : $t('docker.compose.deploy')"
    destroy-on-close
    @ok="submit"
    @cancel="emit('update:open', false)"
  >
    <template v-if="action === 'pull'">
      <p>{{ $t('docker.compose.pull_hint') }}</p>
      <a-alert v-if="!deployedSha" type="warning" show-icon :message="$t('docker.compose.pull_requires_deploy')" />
    </template>
    <template v-else>
      <a-radio-group v-model:value="target" :options="targets" class="deploy-target" />
      <p class="target-sha">
        <code>{{ (target === 'deployed' ? deployedSha : headSha).slice(0, 12) || '-' }}</code>
      </p>
      <p v-if="target === 'deployed'">{{ $t('docker.compose.deploy_env_only_hint') }}</p>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from '@/hooks/useI18n'

const props = withDefaults(defineProps<{
  open: boolean
  action: 'up' | 'pull'
  headSha?: string
  deployedSha?: string
  loading?: boolean
}>(), { headSha: '', deployedSha: '', loading: false })
const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [payload: { commit_sha?: string }]
}>()

const { t } = useI18n()
const target = ref<'head' | 'deployed'>('head')
const targets = computed(() => [
  { value: 'head', label: t('docker.compose.target_head') },
  { value: 'deployed', label: t('docker.compose.target_deployed'), disabled: !props.deployedSha },
])

watch(() => props.open, open => { if (open) target.value = 'head' })

function submit() {
  if (props.loading) return
  emit('confirm', props.action === 'up' && target.value === 'deployed' ? { commit_sha: props.deployedSha } : {})
}
</script>
