<template>
  <a-modal
    :open="open"
    :title="isEdit ? $t('system.user_groups.edit') : $t('system.user_groups.create')"
    :confirm-loading="saving"
    @ok="onOk"
    @cancel="emit('update:open', false)"
  >
    <a-form ref="formRef" :model="form" layout="vertical" :rules="rules">
      <a-form-item v-if="!isEdit" :label="$t('system.user_groups.form_code')" name="code">
        <a-input v-model:value="form.code" />
      </a-form-item>
      <a-form-item :label="$t('system.user_groups.form_name')" name="name">
        <a-input v-model:value="form.name" />
      </a-form-item>
      <a-form-item :label="$t('system.user_groups.form_description')" name="description">
        <a-textarea v-model:value="form.description" :rows="3" />
      </a-form-item>
    </a-form>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, inject, reactive, ref, watch } from 'vue'
import { message, type FormInstance } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { isBizError } from '@/utils/http-error'
import { formDiff } from '@/utils/form-diff'
import type { UserGroupApi, UserGroupSummary } from '@/api/user-group'

const props = defineProps<{
  open: boolean
  initial?: UserGroupSummary | null
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'saved'): void
}>()

const { t } = useI18n()
const api = inject<UserGroupApi>('userGroupApi')!

const isEdit = computed(() => !!props.initial)
const saving = ref(false)
const formRef = ref<FormInstance>()
const form = reactive({ code: '', name: '', description: '' })
let initialSnapshot = { name: '', description: '' }

const rules = computed(() => ({
  code: [{ required: true, min: 2, max: 64, message: t('form.required') }],
  name: [{ required: true, max: 128, message: t('form.required') }],
  description: [{ max: 512, message: t('form.max_length', { n: 512 }) }]
}))

watch(() => props.open, open => {
  if (!open) return
  formRef.value?.resetFields()
  form.code = props.initial?.code ?? ''
  form.name = props.initial?.name ?? ''
  form.description = props.initial?.description ?? ''
  initialSnapshot = { name: form.name, description: form.description }
}, { immediate: true })

async function onOk() {
  try {
    await formRef.value?.validate()
  } catch {
    return
  }
  saving.value = true
  try {
    if (props.initial) {
      const patch = formDiff(initialSnapshot, { name: form.name, description: form.description })
      if (Object.keys(patch).length > 0) await api.update(props.initial.id, patch)
      message.success(t('system.user_groups.update_ok'))
    } else {
      await api.create({ code: form.code, name: form.name, description: form.description })
      message.success(t('system.user_groups.create_ok'))
    }
    emit('saved')
    emit('update:open', false)
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  } finally {
    saving.value = false
  }
}
</script>
