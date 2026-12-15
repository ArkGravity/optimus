<template>
  <a-modal
    :open="open"
    :title="mode === 'delete' ? $t('docker.compose.delete_title') : $t('docker.compose.down_title')"
    :confirm-loading="loading"
    :ok-button-props="{ disabled: !valid }"
    :ok-text="mode === 'delete' ? $t('common.delete') : $t('docker.compose.down')"
    destroy-on-close
    @ok="submit"
    @cancel="emit('update:open', false)"
  >
    <a-radio-group v-if="mode === 'delete'" v-model:value="choice" :options="choices" class="delete-mode" />
    <p v-if="mode === 'delete'">{{ choice === 'detach' ? $t('docker.compose.detach_hint') : $t('docker.compose.teardown_hint') }}</p>
    <p v-else>{{ $t('docker.compose.down_hint', { project }) }}</p>
    <a-alert v-if="loadError" class="volume-load-error" type="warning" show-icon :message="$t('docker.compose.volumes_load_failed')" />
    <template v-if="choice === 'teardown'">
      <a-checkbox v-model:checked="removeVolumes" class="remove-volumes">{{ $t('docker.compose.remove_volumes') }}</a-checkbox>
      <div v-if="removeVolumes" class="volume-warning">
        <a-alert type="warning" show-icon :message="$t('docker.compose.remove_volumes_warning')" />
        <ul class="volume-list">
          <li v-for="volume in volumes" :key="volume">{{ volume }}</li>
        </ul>
        <p v-if="!volumes.length" class="no-volumes">{{ $t('docker.compose.no_named_volumes') }}</p>
        <p class="kept-note">{{ $t('docker.compose.down_kept_note') }}</p>
        <p>{{ $t('docker.compose.type_project', { project }) }}</p>
        <a-input v-model:value="typed" class="confirm-input" :placeholder="project" />
      </div>
    </template>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from '@/hooks/useI18n'

const props = withDefaults(defineProps<{
  open: boolean
  projectName: string
  // Named volumes recorded by the last successful deployment.
  volumes?: string[]
  mode?: 'down' | 'delete'
  loading?: boolean
  // True when the volume list could not be loaded.
  loadError?: boolean
}>(), { volumes: () => [], mode: 'down', loading: false, loadError: false })
const emit = defineEmits<{
  'update:open': [value: boolean]
  confirm: [payload: { mode?: 'teardown' | 'detach'; remove_volumes: boolean; confirm_project?: string }]
}>()

const { t } = useI18n()
const choice = ref<'teardown' | 'detach'>('teardown')
const removeVolumes = ref(false)
const typed = ref('')
const project = computed(() => props.projectName)
const choices = computed(() => [
  { value: 'teardown', label: t('docker.compose.mode_teardown') },
  { value: 'detach', label: t('docker.compose.mode_detach') },
])
const wantsVolumes = computed(() => choice.value === 'teardown' && removeVolumes.value)
const valid = computed(() => !wantsVolumes.value || typed.value === props.projectName)

watch(() => props.open, open => {
  if (!open) return
  choice.value = 'teardown'
  removeVolumes.value = false
  typed.value = ''
})

function submit() {
  if (!valid.value || props.loading) return
  const payload: { mode?: 'teardown' | 'detach'; remove_volumes: boolean; confirm_project?: string } = { remove_volumes: wantsVolumes.value }
  if (props.mode === 'delete') payload.mode = choice.value
  if (wantsVolumes.value) payload.confirm_project = typed.value
  emit('confirm', payload)
}
</script>

<style scoped lang="scss">
.volume-list { margin: 8px 0; padding-left: 20px; }
.delete-mode { margin-bottom: 12px; }
</style>
