<template>
  <a-card>
    <div class="filter-row u-mb-16">
      <a-tag v-if="subjectFilter" class="subject-filter" closable @close="clearSubject">
        {{ $t('system.data_policies.filter_subject') }}:
        {{ subjectTypeLabel(subjectFilter.type) }} · {{ subjectFilter.name }} #{{ subjectFilter.id }}
      </a-tag>
      <a-select
        v-model:value="kindFilter"
        class="kind-filter"
        style="width: 160px;"
        :options="kindFilterOptions"
      />
      <a-select
        v-model:value="accountFilter"
        class="account-filter"
        style="width: 240px;"
        :options="accountFilterOptions"
        show-search
        option-filter-prop="label"
      />
      <a-button v-permission="'system:data_policy:write'" class="create-policy" type="primary" @click="openCreate">
        {{ $t('system.data_policies.create') }}
      </a-button>
    </div>

    <a-table
      :columns="columns"
      :data-source="policies"
      :loading="loading"
      :pagination="false"
      row-key="id"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'subject'">
          {{ subjectTypeLabel(record.subject_type) }} · {{ record.subject_name }} #{{ record.subject_id }}
        </template>
        <template v-else-if="column.key === 'kind'">
          {{ kindLabel(record.kind) }}
        </template>
        <template v-else-if="column.key === 'account'">
          {{ accountLabel(record) }}
        </template>
        <template v-else-if="column.key === 'scope'">
          {{ scopeLabel(record) }}
        </template>
        <template v-else-if="column.key === 'conditions'">
          {{ conditionsLabel(record) || $t('system.data_policies.no_conditions') }}
        </template>
        <template v-else-if="column.key === 'updated_at'">
          {{ formatDateTime(record.updated_at) }}
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-space>
            <a v-permission="'system:data_policy:write'" class="edit-policy" @click="openEdit(record)">
              {{ $t('system.data_policies.action_edit') }}
            </a>
            <a-popconfirm
              :title="$t('confirm.delete_title')"
              :description="$t('confirm.delete_desc')"
              @confirm="remove(record)"
            >
              <a v-permission="'system:data_policy:delete'" class="delete-policy">{{ $t('system.data_policies.action_delete') }}</a>
            </a-popconfirm>
          </a-space>
        </template>
      </template>
    </a-table>

    <PolicyForm v-model:open="formOpen" :initial="editing" @saved="reload" />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { usePageState } from '@/hooks/usePageState'
import { isBizError } from '@/utils/http-error'
import { formatDateTime } from '@/utils/date-time'
import PolicyForm from './PolicyForm.vue'
import { useDataPolicyLabels } from './labels'
import type {
  DataPolicyApi, PolicyAccountOption, PolicyKind, PolicyListQuery, PolicySubjectType, PolicyView
} from '@/api/data-policy'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const api = inject<DataPolicyApi>('dataPolicyApi')!
const { subjectTypeLabel, kindLabel, accountLabel, scopeLabel, conditionsLabel } = useDataPolicyLabels()

const policies = ref<PolicyView[]>([])
const accounts = ref<PolicyAccountOption[]>([])
const loading = ref(false)
const formOpen = ref(false)
const editing = ref<PolicyView | null>(null)
let listSeq = 0
// Only the latest New/Edit action may fill the form; closing it, or starting
// another action, drops detail responses still in flight.
let editSeq = 0

const kindFilter = ref<PolicyKind | ''>('')
// 0 means every account.
const accountFilter = ref<number>(0)

const SUBJECT_TYPES: readonly PolicySubjectType[] = ['user', 'group', 'role']

// The subject filter comes from the URL so user, group and role pages can link
// here; it is cleared by removing the query.
const subjectFilter = computed(() => {
  const type = route.query.subject_type
  const id = Number(route.query.subject_id)
  if (typeof type !== 'string' || !SUBJECT_TYPES.includes(type as PolicySubjectType)) return null
  if (!Number.isSafeInteger(id) || id <= 0) return null
  const name = typeof route.query.subject_name === 'string' ? route.query.subject_name : ''
  return { type: type as PolicySubjectType, id, name }
})

const kindFilterOptions = computed(() => [
  { value: '', label: t('system.data_policies.filter_kind_all') },
  { value: 'resource_read', label: kindLabel('resource_read') },
  { value: 'account_action', label: kindLabel('account_action') }
])
const accountFilterOptions = computed(() => [
  { value: 0, label: t('system.data_policies.filter_account_all') },
  ...accounts.value.map(a => ({ value: a.id, label: `${a.name} (${a.provider})` }))
])

const columns = computed(() => [
  { key: 'name', title: t('system.data_policies.col_name'), dataIndex: 'name' },
  { key: 'subject', title: t('system.data_policies.col_subject') },
  { key: 'kind', title: t('system.data_policies.col_kind'), className: 'u-nowrap' },
  { key: 'account', title: t('system.data_policies.col_account') },
  { key: 'scope', title: t('system.data_policies.col_scope') },
  { key: 'conditions', title: t('system.data_policies.col_conditions') },
  { key: 'updated_at', title: t('system.data_policies.col_updated_at'), className: 'u-nowrap' },
  { key: 'actions', title: t('system.data_policies.col_actions'), className: 'u-nowrap' }
])

function showError(e: unknown) {
  message.error(isBizError(e) ? e.message : t('network.error'))
}

async function reload() {
  const query: PolicyListQuery = {}
  if (subjectFilter.value) {
    query.subject_type = subjectFilter.value.type
    query.subject_id = subjectFilter.value.id
  }
  if (kindFilter.value) query.kind = kindFilter.value
  if (accountFilter.value) query.account_id = accountFilter.value
  const seq = ++listSeq
  loading.value = true
  try {
    const list = await api.list(query)
    if (seq === listSeq) policies.value = list
  } catch (e) {
    if (seq === listSeq) showError(e)
  } finally {
    if (seq === listSeq) loading.value = false
  }
}

async function loadAccounts() {
  try {
    accounts.value = await api.accountOptions()
  } catch (e) {
    showError(e)
  }
}

function clearSubject() {
  const query = { ...route.query }
  delete query.subject_type
  delete query.subject_id
  delete query.subject_name
  void router.replace({ query })
}

function openCreate() {
  editSeq++
  editing.value = null
  formOpen.value = true
}

async function openEdit(r: PolicyView) {
  const seq = ++editSeq
  try {
    const p = await api.get(r.id)
    if (seq !== editSeq) return
    editing.value = p
    formOpen.value = true
  } catch (e) {
    if (seq === editSeq) showError(e)
  }
}

watch(formOpen, open => { if (!open) editSeq++ })

async function remove(r: PolicyView) {
  try {
    await api.remove(r.id)
    message.success(t('system.data_policies.delete_ok'))
    await reload()
  } catch (e) {
    showError(e)
  }
}

usePageState({ kindFilter, accountFilter })
// Compare the subject by value so unrelated route updates do not refetch.
const subjectKey = computed(() => subjectFilter.value ? `${subjectFilter.value.type}:${subjectFilter.value.id}` : '')
watch([kindFilter, accountFilter, subjectKey], () => { void reload() })
onMounted(() => {
  void loadAccounts()
  void reload()
})
</script>

<style scoped lang="scss">
.filter-row {
  display: flex;
  gap: 12px;
  align-items: center;
}
</style>
