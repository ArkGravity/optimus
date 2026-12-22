<template>
  <a-card class="resource-card">
    <a-space class="resource-toolbar" wrap>
      <a-input-search
        v-model:value="search"
        allow-clear
        style="width: 260px"
        :placeholder="$t('credentials.git_repo.search')"
        @search="onSearch"
      />
      <a-button :loading="table.loading.value" @click="reload">
        <template #icon><ReloadOutlined /></template>
        {{ $t('common.refresh') }}
      </a-button>
      <a-button v-permission="WRITE" type="primary" class="create-repo" @click="openCreate">
        <template #icon><PlusOutlined /></template>
        {{ $t('credentials.git_repo.create') }}
      </a-button>
    </a-space>

    <a-table
      :columns="columns"
      :data-source="table.items.value"
      :loading="table.loading.value"
      :pagination="false"
      :scroll="{ x: 'max-content' }"
      row-key="id"
      size="small"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'auth'">
          {{ authLabel(record) }}
        </template>
        <template v-else-if="column.key === 'fingerprint'">
          <code v-if="record.host_key_fingerprint">{{ record.host_key_fingerprint }}</code>
          <template v-else>-</template>
        </template>
        <template v-else-if="column.key === 'status'">
          <a-tooltip :title="record.last_check_error || undefined">
            <a-badge :status="statusBadge(record.last_check_ok)" :text="statusLabel(record.last_check_ok)" />
          </a-tooltip>
        </template>
        <template v-else-if="column.key === 'last_checked_at'">{{ formatTime(record.last_checked_at) }}</template>
        <template v-else-if="column.key === 'actions'">
          <a-space>
            <a v-permission="WRITE" class="edit-repo" @click="openEdit(record)">{{ $t('common.edit') }}</a>
            <a v-permission="WRITE" class="test-repo" :class="{ disabled: testing[record.id] }" @click="test(record)">{{ $t('credentials.git_repo.test') }}</a>
            <a-popconfirm
              v-if="record.host_key_fingerprint"
              :title="$t('credentials.git_repo.confirm_retrust', { name: record.name })"
              @confirm="retrust(record)"
            >
              <a v-permission="WRITE" class="retrust-repo">{{ $t('credentials.git_repo.retrust') }}</a>
            </a-popconfirm>
            <a-popconfirm :title="$t('credentials.git_repo.confirm_delete', { name: record.name })" @confirm="remove(record)">
              <a v-permission="DELETE" class="delete-repo danger">{{ $t('common.delete') }}</a>
            </a-popconfirm>
          </a-space>
        </template>
      </template>
    </a-table>

    <a-pagination
      class="u-mt-16"
      :current="table.page.value"
      :page-size="table.pageSize.value"
      :total="table.total.value"
      show-size-changer
      @change="table.setPage"
      @show-size-change="(_: number, size: number) => table.setPageSize(size)"
    />

    <GitRepoEditModal v-model:open="formOpen" :initial="editing" @saved="reload" />
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, reactive, ref } from 'vue'
import { message } from 'ant-design-vue'
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from '@/hooks/useI18n'
import { usePageState } from '@/hooks/usePageState'
import { useTable } from '@/hooks/useTable'
import GitRepoEditModal from './components/GitRepoEditModal.vue'
import { errorText, formatTime } from './format'
import type { GitRepoApi } from '@/api/credentials/git-repo'
import type { GitRepo } from '@/types/git-repo'

const WRITE = 'credentials:git_repo:write'
const DELETE = 'credentials:git_repo:delete'
const { t } = useI18n()
const repoApi = inject<GitRepoApi>('gitRepoApi')!
const search = ref('')
usePageState({ search })

const table = useTable<GitRepo, { search?: string }>({
  fetcher: async ({ page, pageSize, filters }) => {
    const result = await repoApi.list({ page, page_size: pageSize, search: filters?.search || undefined })
    return { items: result.items, total: result.total }
  },
})

const columns = computed(() => [
  { key: 'name', title: t('credentials.git_repo.name'), dataIndex: 'name' },
  { key: 'url', title: t('credentials.git_repo.url'), dataIndex: 'url' },
  { key: 'auth', title: t('credentials.git_repo.auth') },
  { key: 'fingerprint', title: t('credentials.git_repo.fingerprint') },
  { key: 'status', title: t('credentials.git_repo.status') },
  { key: 'last_checked_at', title: t('credentials.git_repo.last_checked_at') },
  { key: 'actions', title: t('common.actions') },
])

const formOpen = ref(false)
const editing = ref<GitRepo | null>(null)
const testing = reactive<Record<number, boolean>>({})

function authLabel(repo: GitRepo) {
  if (repo.auth_type === 'ssh_key') return repo.ssh_key_name || t('credentials.git_repo.auth_ssh_key')
  return repo.auth_type === 'token' ? t('credentials.git_repo.auth_token') : t('credentials.git_repo.auth_none')
}
function statusBadge(ok?: boolean) {
  return ok === true ? 'success' : ok === false ? 'error' : 'default'
}
function statusLabel(ok?: boolean) {
  return ok === true ? t('credentials.git_repo.reachable') : ok === false ? t('credentials.git_repo.unreachable') : t('credentials.git_repo.unknown')
}

function onSearch(value: string) {
  void table.setFilters({ search: value.trim() || undefined }).catch(error => message.error(errorText(error, t('network.error'))))
}

function openCreate() {
  editing.value = null
  formOpen.value = true
}

async function openEdit(repo: GitRepo) {
  try {
    editing.value = await repoApi.get(repo.id)
    formOpen.value = true
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  }
}

async function test(repo: GitRepo) {
  if (testing[repo.id]) return
  testing[repo.id] = true
  try {
    const result = await repoApi.test(repo.id)
    if (result.ok) message.success(t('credentials.git_repo.test_ok', { count: result.branches?.length ?? 0 }))
    else message.error(result.message || t('credentials.git_repo.test_failed'))
    reload()
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  } finally {
    testing[repo.id] = false
  }
}

async function retrust(repo: GitRepo) {
  try {
    await repoApi.retrust(repo.id)
    message.success(t('credentials.git_repo.retrusted'))
    reload()
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  }
}

async function remove(repo: GitRepo) {
  try {
    await repoApi.remove(repo.id)
    message.success(t('credentials.git_repo.deleted'))
    reload()
  } catch (error) {
    message.error(errorText(error, t('network.error')))
  }
}

function reload() {
  void table.reload().catch(error => message.error(errorText(error, t('network.error'))))
}

onMounted(reload)
</script>

<style scoped lang="scss">
.danger { color: var(--ant-color-error, #ff4d4f); }
.disabled { opacity: 0.5; pointer-events: none; }
</style>
