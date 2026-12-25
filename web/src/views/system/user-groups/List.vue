<template>
  <a-card>
    <div class="filter-row u-mb-16">
      <a-button v-permission="'system:user_group:write'" class="create-group" type="primary" @click="openCreate">
        {{ $t('system.user_groups.create') }}
      </a-button>
    </div>

    <a-table
      :columns="columns"
      :data-source="groups"
      :loading="loading"
      :pagination="false"
      row-key="id"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'created_at'">
          {{ formatDateTime(record.created_at) }}
        </template>
        <template v-else-if="column.key === 'actions'">
          <a-space>
            <a class="members-group" @click="openMembers(record)">{{ $t('system.user_groups.action_members') }}</a>
            <a v-permission="'system:user_group:write'" class="edit-group" @click="openEdit(record)">
              {{ $t('system.user_groups.action_edit') }}
            </a>
            <a v-permission="'system:data_policy:read'" class="policies-group" @click="openPolicies(record)">
              {{ $t('system.user_groups.action_policies') }}
            </a>
            <a-popconfirm
              :title="$t('confirm.delete_title')"
              :description="$t('confirm.delete_desc')"
              @confirm="remove(record)"
            >
              <a v-permission="'system:user_group:delete'" class="delete-group">{{ $t('system.user_groups.action_delete') }}</a>
            </a-popconfirm>
          </a-space>
        </template>
      </template>
    </a-table>

    <GroupEditModal v-model:open="editOpen" :initial="editing" @saved="reload" />

    <a-drawer
      :open="membersOpen"
      :title="detail ? `${$t('system.user_groups.members_title')} · ${detail.name}` : $t('system.user_groups.members_title')"
      :width="520"
      @close="closeMembers"
    >
      <template v-if="detail">
        <div class="member-tags u-mb-16">
          <a-tag v-for="m in detail.members" :key="m.id">{{ memberLabel(m) }}</a-tag>
          <a-empty v-if="detail.members.length === 0" :description="$t('system.user_groups.members_empty')" />
        </div>
        <div v-permission="'system:user_group:write'" class="member-editor">
          <div class="member-editor-label">{{ $t('system.user_groups.members_edit') }}</div>
          <a-select
            v-model:value="selectedIds"
            class="member-select u-w-full"
            mode="multiple"
            :options="memberOptions"
            :filter-option="false"
            :placeholder="$t(canSearchUsers ? 'system.user_groups.members_placeholder' : 'system.user_groups.members_remove_placeholder')"
            :disabled="savingMembers"
            :show-search="canSearchUsers"
                       @search="searchUsers"
          />
          <!-- Adding members searches the user directory (system:user:read);
               without it the select only removes existing members. -->
          <p v-if="!canSearchUsers" class="member-hint" data-testid="members-add-forbidden">
            {{ $t('system.user_groups.members_add_forbidden') }}
          </p>
          <a-button class="save-members u-mt-16" type="primary" :loading="savingMembers" @click="saveMembers">
            {{ $t('system.user_groups.members_save') }}
          </a-button>
        </div>
      </template>
    </a-drawer>
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import { useI18n } from '@/hooks/useI18n'
import { isBizError } from '@/utils/http-error'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/date-time'
import GroupEditModal from './components/GroupEditModal.vue'
import type { UserApi } from '@/api/user'
import type { UserGroupApi, UserGroupDetail, UserGroupMember, UserGroupSummary } from '@/api/user-group'

const { t } = useI18n()
const router = useRouter()
const api = inject<UserGroupApi>('userGroupApi')!
const userApi = inject<UserApi>('userApi')!
const auth = useAuthStore()

const groups = ref<UserGroupSummary[]>([])
const loading = ref(false)
const editOpen = ref(false)
const editing = ref<UserGroupSummary | null>(null)

const membersOpen = ref(false)
const detail = ref<UserGroupDetail | null>(null)
const selectedIds = ref<number[]>([])
const searchResults = ref<UserGroupMember[]>([])
const savingMembers = ref(false)
// Identifies one opening of the drawer; responses for an older opening
// (another group, or a closed drawer) never touch the current one.
let drawerSeq = 0
let searchSeq = 0

const columns = computed(() => [
  { key: 'code', title: t('system.user_groups.col_code'), dataIndex: 'code' },
  { key: 'name', title: t('system.user_groups.col_name'), dataIndex: 'name' },
  { key: 'description', title: t('system.user_groups.col_description'), dataIndex: 'description' },
  { key: 'member_count', title: t('system.user_groups.col_member_count'), dataIndex: 'member_count', className: 'u-nowrap' },
  { key: 'created_at', title: t('system.user_groups.col_created_at'), className: 'u-nowrap' },
  { key: 'actions', title: t('system.user_groups.col_actions'), className: 'u-nowrap' }
])

function showError(e: unknown) {
  message.error(isBizError(e) ? e.message : t('network.error'))
}

async function reload() {
  loading.value = true
  try {
    groups.value = await api.list()
  } catch (e) {
    showError(e)
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editing.value = null
  editOpen.value = true
}
function openEdit(r: UserGroupSummary) {
  editing.value = r
  editOpen.value = true
}

function openPolicies(r: UserGroupSummary) {
  void router.push({
    path: '/system/data-policies',
    query: { subject_type: 'group', subject_id: String(r.id), subject_name: r.name }
  })
}

function memberLabel(m: UserGroupMember): string {
  return m.display_name ? `${m.username} (${m.display_name})` : m.username
}

// Options keep the current members first, then search hits not already listed.
const memberOptions = computed(() => {
  const seen = new Set<number>()
  const out: Array<{ value: number; label: string }> = []
  for (const m of [...(detail.value?.members ?? []), ...searchResults.value]) {
    if (seen.has(m.id)) continue
    seen.add(m.id)
    out.push({ value: m.id, label: memberLabel(m) })
  }
  return out
})

async function loadDetail(id: number, seq: number) {
  const d = await api.get(id)
  if (seq !== drawerSeq || !membersOpen.value) return
  detail.value = d
  selectedIds.value = d.members.map(m => m.id)
}

// Searching candidates reads the user list, so it needs system:user:read in
// addition to member editing; without it only existing members can be removed.
const canSearchUsers = computed(() =>
  auth.permissions.includes('system:user_group:write') && auth.permissions.includes('system:user:read'))

async function searchUsers(q = '') {
  if (!canSearchUsers.value) return
  const seq = ++searchSeq
  try {
    const r = await userApi.list({ page: 1, page_size: 50, search: q || undefined })
    if (seq !== searchSeq) return
    searchResults.value = r.items.map(u => ({ id: u.id, username: u.username, display_name: u.display_name }))
  } catch (e) {
    if (seq === searchSeq) showError(e)
  }
}

async function openMembers(r: UserGroupSummary) {
  const seq = ++drawerSeq
  membersOpen.value = true
  detail.value = null
  selectedIds.value = []
  searchResults.value = []
  savingMembers.value = false
  void searchUsers('')
  try {
    await loadDetail(r.id, seq)
  } catch (e) {
    if (seq !== drawerSeq) return
    showError(e)
    membersOpen.value = false
  }
}

function closeMembers() {
  membersOpen.value = false
  drawerSeq++
  searchSeq++
  detail.value = null
  savingMembers.value = false
}

// The select stays disabled until the save and its re-read finish, so the
// re-read never overwrites edits made after the save was sent.
async function saveMembers() {
  const d = detail.value
  if (!d || savingMembers.value) return
  const seq = drawerSeq
  savingMembers.value = true
  try {
    // The write response may be {id} only; re-read the list, and the detail
    // only while the same drawer is still open for this group.
    await api.setMembers(d.id, { user_ids: [...selectedIds.value] })
    void reload()
    if (seq !== drawerSeq) {
      message.success(`${d.name}: ${t('system.user_groups.members_ok')}`)
      return
    }
    message.success(t('system.user_groups.members_ok'))
    await loadDetail(d.id, seq)
  } catch (e) {
    // A failed write is always reported, named when another drawer is open.
    if (seq === drawerSeq) showError(e)
    else message.error(`${d.name}: ${isBizError(e) ? e.message : t('network.error')}`)
  } finally {
    if (seq === drawerSeq) savingMembers.value = false
  }
}

async function remove(r: UserGroupSummary) {
  try {
    await api.remove(r.id)
    message.success(t('system.user_groups.delete_ok'))
    await reload()
  } catch (e) {
    showError(e)
  }
}

onMounted(reload)
</script>

<style scoped lang="scss">
.filter-row {
  display: flex;
  gap: 12px;
  align-items: center;
}
.member-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.member-hint {
  margin: 8px 0 0;
  color: var(--ant-color-text-secondary);
  font-size: 12px;
}
.member-editor-label {
  margin-bottom: 8px;
}
</style>
