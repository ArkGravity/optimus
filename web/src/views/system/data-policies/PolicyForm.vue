<template>
  <a-modal
    :open="open"
    :title="isEdit ? $t('system.data_policies.edit') : $t('system.data_policies.create')"
    :confirm-loading="saving"
    :width="720"
    @ok="onOk"
    @cancel="emit('update:open', false)"
  >
    <a-form ref="formRef" :model="form" layout="vertical" :rules="rules">
      <a-form-item :label="$t('system.data_policies.form_name')" name="name">
        <a-input v-model:value="form.name" class="policy-name-input" />
      </a-form-item>
      <a-form-item :label="$t('system.data_policies.form_description')" name="description">
        <a-textarea v-model:value="form.description" :rows="2" />
      </a-form-item>

      <a-form-item :label="$t('system.data_policies.form_subject')" name="subjectId">
        <a-space>
          <a-select
            class="subject-type-select"
            :value="form.subjectType || undefined"
            :options="subjectTypeOptions"
            :placeholder="$t('system.data_policies.form_subject_type')"
            style="width: 140px;"
            @change="onSubjectTypeChange"
          />
          <a-select
            v-model:value="form.subjectId"
            class="subject-select"
            :options="subjectSelectOptions"
            :disabled="!form.subjectType"
            :filter-option="false"
            :placeholder="$t('system.data_policies.form_subject_placeholder')"
            show-search
            style="width: 280px;"
            @search="loadSubjects"
          />
        </a-space>
      </a-form-item>

      <a-form-item :label="$t('system.data_policies.form_kind')" name="kind">
        <a-radio-group
          v-model:value="form.kind"
          class="kind-radio"
          :options="kindOptions"
          option-type="button"
        />
      </a-form-item>

      <a-form-item :label="$t('system.data_policies.form_account')" name="account">
        <a-select
          class="account-select"
          :value="accountValue"
          :options="accountSelectOptions"
          :placeholder="$t('system.data_policies.form_account_placeholder')"
          show-search
          option-filter-prop="label"
          @change="onAccountChange"
        />
      </a-form-item>

      <a-form-item v-if="form.kind === 'account_action'" :label="$t('system.data_policies.form_action')" name="action">
        <a-select v-model:value="form.action" class="action-select" :options="actionOptions" />
      </a-form-item>

      <template v-else>
        <a-form-item :label="$t('system.data_policies.form_families')" name="families">
          <a-checkbox-group v-model:value="form.families" class="families-group" :options="familyOptions" />
        </a-form-item>

        <div v-if="conditionsAllowed" class="policy-conditions">
          <a-divider orientation="left" plain>{{ $t('system.data_policies.form_conditions') }}</a-divider>
          <a-alert
            class="condition-warning u-mb-16"
            type="warning"
            show-icon
            :message="$t('system.data_policies.condition_warning')"
          />
          <a-form-item :label="$t('system.data_policies.form_regions')" :extra="$t('system.data_policies.form_regions_help')">
            <a-select
              v-model:value="form.regions"
              class="region-select"
              mode="multiple"
              :options="regionOptions"
              :disabled="accountValue === undefined || accountValue === ALL"
              allow-clear
            />
          </a-form-item>
          <a-form-item :label="$t('system.data_policies.form_name_pattern')" :extra="$t('system.data_policies.form_name_pattern_help')">
            <a-input v-model:value="form.namePattern" class="name-pattern-input" :maxlength="128" />
          </a-form-item>
          <a-form-item :label="$t('system.data_policies.form_tag_exact')">
            <div v-for="(row, i) in form.tagExact" :key="i" class="tag-exact-row">
              <a-input v-model:value="row.key" :placeholder="$t('system.data_policies.form_tag_key')" :maxlength="128" />
              <a-input v-model:value="row.value" :placeholder="$t('system.data_policies.form_tag_value')" :maxlength="128" />
              <a-button class="remove-tag-exact" @click="form.tagExact.splice(i, 1)">{{ $t('common.remove') }}</a-button>
            </div>
            <a-button class="add-tag-exact" :disabled="form.tagExact.length >= 10" @click="form.tagExact.push({ key: '', value: '' })">
              {{ $t('system.data_policies.form_tag_add') }}
            </a-button>
          </a-form-item>
          <a-form-item :label="$t('system.data_policies.form_tag_present')" :extra="$t('system.data_policies.form_tag_present_help')">
            <a-select v-model:value="form.tagPresent" class="tag-present-select" mode="tags" :options="[]" />
          </a-form-item>
        </div>

        <a-space class="preview-row">
          <a-button class="preview-btn" :loading="previewing" :disabled="!canPreview" @click="runPreview">
            {{ $t('system.data_policies.preview') }}
          </a-button>
          <span v-if="previewCounts" class="preview-counts">
            {{ $t('system.data_policies.preview_result') }}
            <span v-for="f in previewFamilies" :key="f" class="preview-count" :data-family="f">
              {{ familyLabel(f) }}: <strong class="preview-count-value">{{ previewCounts[f] ?? 0 }}</strong>
            </span>
          </span>
        </a-space>
      </template>
    </a-form>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, inject, reactive, ref, watch } from 'vue'
import { Modal, message, type FormInstance } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { isBizError } from '@/utils/http-error'
import {
  CONDITION_FAMILIES, POLICY_FAMILIES,
  type DataPolicyApi, type PolicyAccountOption, type PolicyAction, type PolicyFamily,
  type PolicyInput, type PolicyKind, type PolicyPreviewResult, type PolicySubjectOption,
  type PolicySubjectType, type PolicyView
} from '@/api/data-policy'
import { useDataPolicyLabels } from './labels'

const props = defineProps<{
  open: boolean
  initial?: PolicyView | null
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'saved'): void
}>()

const { t } = useI18n()
const api = inject<DataPolicyApi>('dataPolicyApi')!
const { familyLabel, kindLabel, actionLabel, subjectTypeLabel } = useDataPolicyLabels()

// Sentinel select value for "all accounts, including future accounts".
const ALL = 'all' as const
type AccountValue = number | typeof ALL | undefined

const isEdit = computed(() => !!props.initial)
const formRef = ref<FormInstance>()
const saving = ref(false)
const previewing = ref(false)
const previewCounts = ref<PolicyPreviewResult['counts'] | null>(null)

const accounts = ref<PolicyAccountOption[]>([])
const subjects = ref<PolicySubjectOption[]>([])
const accountValue = ref<AccountValue>(undefined)
// Set only by the explicit all-accounts confirmation.
const allConfirmed = ref(false)
let subjectSeq = 0

const form = reactive({
  name: '',
  description: '',
  subjectType: '' as PolicySubjectType | '',
  subjectId: undefined as number | undefined,
  kind: 'resource_read' as PolicyKind,
  action: 'operate' as PolicyAction,
  families: [] as PolicyFamily[],
  regions: [] as string[],
  namePattern: '',
  tagExact: [] as Array<{ key: string; value: string }>,
  tagPresent: [] as string[]
})

const rules = computed(() => ({
  name: [{ required: true, whitespace: true, max: 128, message: t('form.required') }],
  subjectId: [{ required: true, type: 'number' as const, message: t('form.required') }],
  account: [{ validator: () => accountValue.value === undefined ? Promise.reject(t('form.required')) : Promise.resolve() }],
  families: [{
    validator: () => form.kind === 'resource_read' && form.families.length === 0
      ? Promise.reject(t('form.required'))
      : Promise.resolve()
  }]
}))

const subjectTypeOptions = computed(() => (['user', 'group', 'role'] as const).map(v => ({ value: v, label: subjectTypeLabel(v) })))
const subjectSelectOptions = computed(() => subjects.value.map(s => ({ value: s.id, label: s.name })))
const kindOptions = computed(() => (['resource_read', 'account_action'] as const).map(v => ({ value: v, label: kindLabel(v) })))
const actionOptions = computed(() => (['operate', 'manage'] as const).map(v => ({ value: v, label: actionLabel(v) })))
const familyOptions = computed(() => POLICY_FAMILIES.map(v => ({ value: v, label: familyLabel(v) })))
const accountSelectOptions = computed(() => [
  { value: ALL, label: t('system.data_policies.all_accounts') },
  ...accounts.value.map(a => ({ value: a.id, label: `${a.name} (${a.provider})` }))
])

const selectedAccount = computed(() =>
  typeof accountValue.value === 'number' ? accounts.value.find(a => a.id === accountValue.value) : undefined)
const regionOptions = computed(() => (selectedAccount.value?.enabled_regions ?? []).map(r => ({ value: r, label: r })))

const uniqueFamilies = computed(() => [...new Set(form.families)])
// Conditions apply only when every chosen family is instance or database.
const conditionsAllowed = computed(() =>
  form.kind === 'resource_read' &&
  uniqueFamilies.value.length > 0 &&
  uniqueFamilies.value.every(f => CONDITION_FAMILIES.includes(f)))
const canPreview = computed(() =>
  form.kind === 'resource_read' && uniqueFamilies.value.length > 0 && accountValue.value !== undefined)
const previewFamilies = computed(() => POLICY_FAMILIES.filter(f => uniqueFamilies.value.includes(f)))

// Region choices follow the account: drop regions it does not enable.
watch(accountValue, () => {
  const enabled = new Set(regionOptions.value.map(o => o.value))
  form.regions = form.regions.filter(r => enabled.has(r))
})
// Any edit invalidates a previous preview.
watch(() => [form.kind, form.families, form.regions, form.namePattern, form.tagExact, form.tagPresent, accountValue.value],
  () => { previewCounts.value = null }, { deep: true })

async function loadAccounts() {
  try {
    accounts.value = await api.accountOptions()
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  }
}

async function loadSubjects(q = '') {
  const type = form.subjectType
  if (!type) return
  const seq = ++subjectSeq
  try {
    const list = await api.subjectOptions(type, q)
    if (seq !== subjectSeq || type !== form.subjectType) return
    // Keep the current subject selectable while searching.
    const current = subjects.value.find(s => s.id === form.subjectId)
    subjects.value = current && !list.some(s => s.id === current.id) ? [current, ...list] : list
  } catch (e) {
    if (seq === subjectSeq) message.error(isBizError(e) ? e.message : t('network.error'))
  }
}

function onSubjectTypeChange(v: PolicySubjectType) {
  form.subjectType = v
  form.subjectId = undefined
  subjects.value = []
  void loadSubjects('')
}

function confirmAllAccounts(): Promise<boolean> {
  return new Promise(resolve => {
    Modal.confirm({
      title: t('system.data_policies.all_accounts_confirm_title'),
      content: t('system.data_policies.all_accounts_confirm_desc'),
      okText: t('common.ok'),
      cancelText: t('common.cancel'),
      onOk: () => resolve(true),
      onCancel: () => resolve(false)
    })
  })
}

async function onAccountChange(v: AccountValue) {
  if (v !== ALL) {
    accountValue.value = v
    allConfirmed.value = false
    return
  }
  if (await confirmAllAccounts()) {
    accountValue.value = ALL
    allConfirmed.value = true
    form.regions = []
  }
}

function reset() {
  const p = props.initial
  previewCounts.value = null
  allConfirmed.value = false
  form.name = p?.name ?? ''
  form.description = p?.description ?? ''
  form.subjectType = p?.subject_type ?? ''
  form.subjectId = p?.subject_id
  form.kind = p?.kind ?? 'resource_read'
  form.action = p?.action || 'operate'
  form.families = [...(p?.families ?? [])]
  form.regions = [...(p?.regions ?? [])]
  form.namePattern = p?.name_pattern ?? ''
  form.tagExact = Object.entries(p?.tag_exact ?? {}).map(([key, value]) => ({ key, value }))
  form.tagPresent = [...(p?.tag_present ?? [])]
  subjects.value = p ? [{ id: p.subject_id, name: p.subject_name }] : []
  accountValue.value = p ? (p.account_mode === 'all' ? ALL : p.cloud_account_id ?? undefined) : undefined
}

watch(() => props.open, async open => {
  if (!open) return
  formRef.value?.resetFields()
  reset()
  // Regions are pruned against the loaded account once options arrive, so
  // restore the policy's regions after loading.
  const regions = [...form.regions]
  await loadAccounts()
  form.regions = regions.filter(r => !selectedAccount.value || selectedAccount.value.enabled_regions.includes(r))
  if (form.subjectType) void loadSubjects('')
}, { immediate: true })

function buildPayload(): PolicyInput {
  const read = form.kind === 'resource_read'
  const cond = read && conditionsAllowed.value
  const all = accountValue.value === ALL
  const tagExact: Record<string, string> = {}
  if (cond) for (const row of form.tagExact) if (row.key !== '') tagExact[row.key] = row.value
  return {
    name: form.name.trim(),
    description: form.description,
    subject_type: form.subjectType,
    subject_id: form.subjectId ?? 0,
    kind: form.kind,
    account_mode: all ? 'all' : 'one',
    cloud_account_id: typeof accountValue.value === 'number' ? accountValue.value : null,
    families: read ? uniqueFamilies.value : [],
    regions: cond && !all ? [...new Set(form.regions)] : [],
    name_pattern: cond ? form.namePattern : '',
    tag_exact: tagExact,
    tag_present: cond ? [...new Set(form.tagPresent.filter(k => k !== ''))] : [],
    action: read ? '' : form.action,
    confirm_all_accounts: all && allConfirmed.value
  }
}

async function runPreview() {
  previewing.value = true
  try {
    const body = buildPayload()
    // Preview needs no subject; send a complete subject or none at all.
    if (!body.subject_type || !body.subject_id) {
      body.subject_type = ''
      body.subject_id = 0
    }
    const r = await api.preview(body)
    previewCounts.value = r.counts ?? {}
  } catch (e) {
    message.error(isBizError(e) ? e.message : t('network.error'))
  } finally {
    previewing.value = false
  }
}

async function onOk() {
  try {
    await formRef.value?.validate()
  } catch {
    return
  }
  // Editing an all-accounts policy asks again before saving it.
  if (accountValue.value === ALL && !allConfirmed.value) {
    if (!(await confirmAllAccounts())) return
    allConfirmed.value = true
  }
  saving.value = true
  try {
    const body = buildPayload()
    if (props.initial) {
      await api.update(props.initial.id, body)
      message.success(t('system.data_policies.update_ok'))
    } else {
      await api.create(body)
      message.success(t('system.data_policies.create_ok'))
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

<style scoped lang="scss">
.tag-exact-row {
  display: flex;
  gap: 8px;
  margin-bottom: 8px;
}
.preview-counts {
  display: inline-flex;
  gap: 12px;
  flex-wrap: wrap;
}
</style>
