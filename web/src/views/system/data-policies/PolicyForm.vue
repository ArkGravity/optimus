<template>
  <a-modal
    :open="open"
    :title="isEdit ? $t('system.data_policies.edit') : $t('system.data_policies.create')"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !optionsReady }"
    :width="720"
    @ok="onOk"
    @cancel="emit('update:open', false)"
  >
    <a-alert v-if="stale" data-testid="policy-stale" class="u-mb-16" type="warning" show-icon :message="$t('system.data_policies.stale')" />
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
            :disabled="!form.subjectType || !subjectTypeAllowed(form.subjectType)"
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
          :key="kindKey"
          :value="form.kind"
          class="kind-radio"
          :options="kindOptions"
          option-type="button"
          @update:value="onKindChange"
        />
      </a-form-item>

      <a-form-item :label="$t('system.data_policies.form_account')" name="account">
        <a-select
          class="account-select"
          :value="form.account"
          :options="accountSelectOptions"
          :loading="loadingOptions"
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
          <a-checkbox-group
            :key="familiesKey"
            :value="form.families"
            class="families-group"
            :options="familyOptions"
            @update:value="onFamiliesChange"
          />
        </a-form-item>

        <div v-if="conditionsAllowed" class="policy-conditions">
          <a-divider orientation="left" plain>{{ $t('system.data_policies.form_conditions') }}</a-divider>
          <a-alert
            class="condition-warning u-mb-16"
            type="warning"
            show-icon
            :message="$t('system.data_policies.condition_warning')"
          />
          <a-form-item
            :label="$t('system.data_policies.form_regions')"
            :extra="$t('system.data_policies.form_regions_help')"
            :validate-status="staleRegions.length ? 'error' : undefined"
            :help="staleRegions.length ? $t('system.data_policies.regions_stale') : undefined"
          >
            <a-select
              v-model:value="form.regions"
              class="region-select"
              mode="multiple"
              :options="regionOptions"
              :disabled="!optionsReady || form.account === undefined || form.account === ALL"
              allow-clear
            />
          </a-form-item>
          <a-form-item :label="$t('system.data_policies.form_name_pattern')" :extra="$t('system.data_policies.form_name_pattern_help')">
            <a-input v-model:value="form.namePattern" class="name-pattern-input" :maxlength="128" />
          </a-form-item>
          <a-form-item
            :label="$t('system.data_policies.form_tag_exact')"
            :validate-status="tagExactError ? 'error' : undefined"
            :help="tagExactError ?? undefined"
          >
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
              {{ familyLabel(f) }}: <strong class="preview-count-value">{{ previewCounts[f] ?? '—' }}</strong>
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
import { usePermission } from '@/hooks/usePermission'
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
const { familyLabel, kindLabel, actionLabel, subjectTypeLabel, conditionsLabel } = useDataPolicyLabels()

// Sentinel select value for "all accounts, including future accounts".
const ALL = 'all' as const
type AccountValue = number | typeof ALL | undefined

const isEdit = computed(() => !!props.initial)
const formRef = ref<FormInstance>()
const saving = ref(false)
// 46103: the policy changed since this dialog opened it.
const VERSION_CONFLICT = 46103
const previewing = ref(false)
const previewCounts = ref<PolicyPreviewResult['counts'] | null>(null)

const accounts = ref<PolicyAccountOption[]>([])
// Save and preview stay disabled until this dialog's account options arrive,
// so region conditions are never judged against missing options.
const accountsLoaded = ref(false)
const loadingOptions = ref(false)
const optionsReady = computed(() => accountsLoaded.value && !loadingOptions.value)
const subjects = ref<PolicySubjectOption[]>([])
// Set only by the explicit all-accounts confirmation.
const allConfirmed = ref(false)
// The policy this dialog edits, pinned when the dialog initialises.
const targetId = ref<number | null>(null)
// updated_at of the version this dialog opened; sent with every update.
const openedVersion = ref('')
// Another editor saved the policy after this dialog opened it: the draft is
// kept and the administrator is asked to reload before saving again.
const stale = ref(false)
// Bumped to re-render controlled groups after a cancelled change.
const kindKey = ref(0)
const familiesKey = ref(0)

// Each counter drops responses that belong to an older dialog or draft.
let openSeq = 0
let subjectSeq = 0
let previewSeq = 0

const form = reactive({
  name: '',
  description: '',
  subjectType: '' as PolicySubjectType | '',
  subjectId: undefined as number | undefined,
  kind: 'resource_read' as PolicyKind,
  action: 'operate' as PolicyAction,
  account: undefined as AccountValue,
  families: [] as PolicyFamily[],
  regions: [] as string[],
  namePattern: '',
  tagExact: [] as Array<{ key: string; value: string }>,
  tagPresent: [] as string[]
})

const rules = computed(() => ({
  name: [{ required: true, whitespace: true, max: 128, message: t('form.required') }],
  subjectId: [{ required: true, type: 'number' as const, message: t('form.required') }],
  account: [{
    validator: (_rule: unknown, value: AccountValue) =>
      value === undefined ? Promise.reject(t('form.required')) : Promise.resolve()
  }],
  families: [{
    validator: (_rule: unknown, value: PolicyFamily[] | undefined) =>
      form.kind === 'resource_read' && !value?.length ? Promise.reject(t('form.required')) : Promise.resolve()
  }]
}))

// Listing users or roles reads their directory, which needs its own code.
// A subject type the editor may not list is offered only when the edited
// policy already uses it, disabled, so the current subject stays shown.
const { has } = usePermission()
const SUBJECT_READ_CODES: Partial<Record<PolicySubjectType, string>> = { user: 'system:user:read', role: 'system:role:read' }
function subjectTypeAllowed(v: PolicySubjectType) {
  const code = SUBJECT_READ_CODES[v]
  return !code || has(code)
}
const subjectTypeOptions = computed(() => (['user', 'group', 'role'] as const)
  .filter(v => subjectTypeAllowed(v) || v === form.subjectType)
  .map(v => ({ value: v, label: subjectTypeLabel(v), disabled: !subjectTypeAllowed(v) })))
// The ID disambiguates groups or roles that share a name.
const subjectSelectOptions = computed(() => subjects.value.map(s => ({ value: s.id, label: `${s.name} (#${s.id})` })))
const kindOptions = computed(() => (['resource_read', 'account_action'] as const).map(v => ({ value: v, label: kindLabel(v) })))
const actionOptions = computed(() => (['operate', 'manage'] as const).map(v => ({ value: v, label: actionLabel(v) })))
const familyOptions = computed(() => POLICY_FAMILIES.map(v => ({ value: v, label: familyLabel(v) })))
const accountSelectOptions = computed(() => [
  { value: ALL, label: t('system.data_policies.all_accounts') },
  ...accounts.value.map(a => ({ value: a.id, label: `${a.name} (${a.provider})` }))
])

const selectedAccount = computed(() =>
  typeof form.account === 'number' ? accounts.value.find(a => a.id === form.account) : undefined)
const enabledRegions = computed(() => selectedAccount.value?.enabled_regions ?? [])
// Selected regions the chosen account does not enable. They are kept, shown
// and block saving until removed on purpose: silently dropping them would
// widen the policy to every region.
const staleRegions = computed(() =>
  optionsReady.value && typeof form.account === 'number'
    ? form.regions.filter(r => !enabledRegions.value.includes(r))
    : [])
const regionOptions = computed(() => [
  ...enabledRegions.value.map(r => ({ value: r, label: r })),
  ...staleRegions.value.map(r => ({ value: r, label: `${r} ${t('system.data_policies.region_not_enabled_suffix')}` }))
])

const uniqueFamilies = computed(() => [...new Set(form.families)])
function allowsConditions(families: readonly PolicyFamily[]): boolean {
  return families.every(f => CONDITION_FAMILIES.includes(f))
}
// Conditions apply only when every chosen family is instance or database.
const conditionsAllowed = computed(() =>
  form.kind === 'resource_read' && uniqueFamilies.value.length > 0 && allowsConditions(uniqueFamilies.value))
const hasConditions = computed(() =>
  form.regions.length > 0 || form.namePattern !== '' || form.tagPresent.length > 0 ||
  form.tagExact.some(r => r.key !== '' || r.value !== ''))

// Duplicate keys and values without a key are rejected rather than merged or
// dropped; an empty value is legitimate.
const tagExactError = computed<string | null>(() => {
  const seen = new Set<string>()
  for (const row of form.tagExact) {
    if (row.key === '') {
      if (row.value !== '') return t('system.data_policies.tag_key_required')
      continue
    }
    if (seen.has(row.key)) return t('system.data_policies.tag_key_duplicate')
    seen.add(row.key)
  }
  return null
})
// Problems antd rules cannot express; they block preview and save.
const draftError = computed<string | null>(() => {
  if (!conditionsAllowed.value) return null
  if (staleRegions.value.length) return t('system.data_policies.regions_stale')
  return tagExactError.value
})

const canPreview = computed(() =>
  optionsReady.value && form.kind === 'resource_read' && uniqueFamilies.value.length > 0 && form.account !== undefined)
const previewFamilies = computed(() => POLICY_FAMILIES.filter(f => uniqueFamilies.value.includes(f)))

function invalidatePreview() {
  previewSeq++
  previewCounts.value = null
  previewing.value = false
}
// Any edit invalidates a previous or in-flight preview.
watch(() => [form.kind, form.families, form.regions, form.namePattern, form.tagExact, form.tagPresent, form.account],
  invalidatePreview, { deep: true })

function tagExactMap(): Record<string, string> {
  // Object.fromEntries defines own properties, so a "__proto__" key survives.
  return Object.fromEntries(form.tagExact.filter(r => r.key !== '').map(r => [r.key, r.value]))
}

function clearConditions() {
  form.regions = []
  form.namePattern = ''
  form.tagExact = []
  form.tagPresent = []
}

function ask(title: string, content: string): Promise<boolean> {
  return new Promise(resolve => {
    Modal.confirm({
      title,
      content,
      okText: t('common.ok'),
      cancelText: t('common.cancel'),
      onOk: () => resolve(true),
      onCancel: () => resolve(false)
    })
  })
}

function confirmDropConditions(): Promise<boolean> {
  const summary = conditionsLabel({
    regions: form.regions, name_pattern: form.namePattern,
    tag_exact: tagExactMap(), tag_present: form.tagPresent
  })
  return ask(t('system.data_policies.drop_conditions_title'), `${t('system.data_policies.drop_conditions_desc')} ${summary}`)
}

function confirmAllAccounts(): Promise<boolean> {
  let content = t('system.data_policies.all_accounts_confirm_desc')
  if (form.regions.length) content += ` ${t('system.data_policies.all_accounts_drops_regions')}`
  return ask(t('system.data_policies.all_accounts_confirm_title'), content)
}

async function onFamiliesChange(next: PolicyFamily[]) {
  const unique = [...new Set(next)]
  if (unique.length > 0 && !allowsConditions(unique) && hasConditions.value) {
    if (!(await confirmDropConditions())) {
      familiesKey.value++
      return
    }
    clearConditions()
  }
  form.families = next
}

async function onKindChange(next: PolicyKind) {
  if (next === form.kind) return
  if (next === 'account_action' && hasConditions.value) {
    if (!(await confirmDropConditions())) {
      kindKey.value++
      return
    }
    clearConditions()
  }
  form.kind = next
}

async function onAccountChange(v: AccountValue) {
  if (v === form.account) return
  if (v !== ALL) {
    // Regions are kept; any the new account does not enable show as stale.
    form.account = v
    allConfirmed.value = false
    return
  }
  if (await confirmAllAccounts()) {
    form.account = ALL
    allConfirmed.value = true
    form.regions = []
  }
}

async function loadSubjects(q = '') {
  const type = form.subjectType
  if (!type || !subjectTypeAllowed(type)) return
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

function reset() {
  const p = props.initial
  targetId.value = p?.id ?? null
  openedVersion.value = p?.updated_at ?? ''
  stale.value = false
  allConfirmed.value = false
  form.name = p?.name ?? ''
  form.description = p?.description ?? ''
  form.subjectType = p?.subject_type ?? ''
  form.subjectId = p?.subject_id
  form.kind = p?.kind ?? 'resource_read'
  form.action = p?.action || 'operate'
  form.account = p ? (p.account_mode === 'all' ? ALL : p.cloud_account_id ?? undefined) : undefined
  form.families = [...(p?.families ?? [])]
  form.regions = [...(p?.regions ?? [])]
  form.namePattern = p?.name_pattern ?? ''
  form.tagExact = Object.entries(p?.tag_exact ?? {}).map(([key, value]) => ({ key, value }))
  form.tagPresent = [...(p?.tag_present ?? [])]
  subjects.value = p ? [{ id: p.subject_id, name: p.subject_name }] : []
}

async function init() {
  const seq = ++openSeq
  subjectSeq++
  formRef.value?.resetFields()
  reset()
  invalidatePreview()
  accounts.value = []
  accountsLoaded.value = false
  loadingOptions.value = true
  if (form.subjectType) void loadSubjects('')
  try {
    const list = await api.accountOptions()
    if (seq !== openSeq) return
    accounts.value = list
    accountsLoaded.value = true
  } catch (e) {
    if (seq === openSeq) message.error(isBizError(e) ? e.message : t('network.error'))
  } finally {
    if (seq === openSeq) loadingOptions.value = false
  }
}

watch(() => [props.open, props.initial] as const, ([open]) => {
  if (open) {
    void init()
  } else {
    openSeq++
    subjectSeq++
    invalidatePreview()
  }
}, { immediate: true })

function buildPayload(): PolicyInput {
  const read = form.kind === 'resource_read'
  const cond = read && conditionsAllowed.value
  const all = form.account === ALL
  return {
    name: form.name.trim(),
    description: form.description,
    subject_type: form.subjectType,
    subject_id: form.subjectId ?? 0,
    kind: form.kind,
    account_mode: all ? 'all' : 'one',
    cloud_account_id: typeof form.account === 'number' ? form.account : null,
    families: read ? uniqueFamilies.value : [],
    regions: cond && !all ? [...new Set(form.regions)] : [],
    name_pattern: cond ? form.namePattern : '',
    tag_exact: cond ? tagExactMap() : {},
    tag_present: cond ? [...new Set(form.tagPresent.filter(k => k !== ''))] : [],
    action: read ? '' : form.action,
    confirm_all_accounts: all && allConfirmed.value
  }
}

async function runPreview() {
  if (!canPreview.value) return
  if (draftError.value) {
    message.error(draftError.value)
    return
  }
  const body = buildPayload()
  // Preview needs no subject; send a complete subject or none at all.
  if (!body.subject_type || !body.subject_id) {
    body.subject_type = ''
    body.subject_id = 0
  }
  const seq = ++previewSeq
  previewing.value = true
  try {
    const r = await api.preview(body)
    if (seq === previewSeq) previewCounts.value = r.counts ?? {}
  } catch (e) {
    if (seq === previewSeq) message.error(isBizError(e) ? e.message : t('network.error'))
  } finally {
    if (seq === previewSeq) previewing.value = false
  }
}

async function onOk() {
  if (!optionsReady.value || saving.value) return
  try {
    await formRef.value?.validate()
  } catch {
    return
  }
  if (draftError.value) {
    message.error(draftError.value)
    return
  }
  const id = targetId.value
  // The dialog must still describe the policy it was opened for.
  if ((props.initial?.id ?? null) !== id) return
  // Editing an all-accounts policy asks again before saving it.
  if (form.account === ALL && !allConfirmed.value) {
    if (!(await confirmAllAccounts())) return
    allConfirmed.value = true
  }
  const seq = openSeq
  saving.value = true
  try {
    const body = buildPayload()
    if (id !== null) {
      await api.update(id, { ...body, expected_updated_at: openedVersion.value })
      message.success(t('system.data_policies.update_ok'))
    } else {
      await api.create(body)
      message.success(t('system.data_policies.create_ok'))
    }
    emit('saved')
    if (seq === openSeq) emit('update:open', false)
  } catch (e) {
    if (isBizError(e) && e.code === VERSION_CONFLICT) {
      if (seq === openSeq) stale.value = true
      return
    }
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
