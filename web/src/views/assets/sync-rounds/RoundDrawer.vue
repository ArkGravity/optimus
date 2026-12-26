<template>
  <a-drawer
    :open="roundId !== undefined" :title="roundId !== undefined ? t('assets.sync_rounds.round_title', { id: roundId }) : ''"
    width="min(960px, 100vw)" destroy-on-close @close="emit('close')"
  >
    <template #extra>
      <router-link v-if="roundId !== undefined" data-testid="round-view-runs" :to="{ path: '/assets/sync/runs', query: { round_id: String(roundId) } }">
        {{ t('assets.sync_rounds.view_runs') }}
      </router-link>
    </template>

    <!-- The round is gone or not visible to this caller: retrying cannot help. -->
    <a-alert v-if="notFound" data-testid="round-not-found" type="info" :message="t('assets.sync_rounds.not_found')" show-icon class="u-mb-16" />
    <a-alert v-else-if="failed" data-testid="round-error" type="error" :message="t('network.error')" show-icon class="u-mb-16">
      <template #action>
        <a-button size="small" data-testid="round-retry" @click="load">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>

    <a-spin v-else :spinning="loading">
      <template v-if="detail">
        <a-descriptions size="small" :column="2" bordered class="u-mb-16">
          <a-descriptions-item :label="t('assets.account.title')">{{ detail.cloud_account_name || detail.cloud_account_id }}</a-descriptions-item>
          <a-descriptions-item :label="t('assets.filters.provider')">{{ providerLabel(detail.provider) }}</a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync_rounds.state_label')">
            <a-tag :color="roundStateColor[detail.state]">{{ t(`assets.sync_rounds.state.${detail.state}`) }}</a-tag>
          </a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync_rounds.close_reason')">
            {{ detail.close_reason ? t(`assets.sync_rounds.close_reasons.${detail.close_reason}`) : '—' }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync_rounds.coverage')">{{ coverageText(detail) }}</a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync.trigger')">{{ t(`assets.sync.triggers.${detail.trigger}`) }}</a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync.started_at')">{{ formatTime(detail.started_at) }}</a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync.finished_at')">{{ formatTime(detail.finished_at) }}</a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync_rounds.planning')">
            {{ t(`assets.sync.run_status.${detail.planning.status}`) }}
            <a-tooltip v-if="detail.planning.error_code != null" :title="errorText(detail.planning.error_code)">
              <span class="error-code">{{ detail.planning.error_code }}</span>
            </a-tooltip>
          </a-descriptions-item>
          <a-descriptions-item :label="t('assets.sync_rounds.scope_revision')">
            {{ detail.scope_revision === detail.current_revision ? detail.scope_revision : t('assets.sync_rounds.revision_changed', { round: detail.scope_revision, current: detail.current_revision }) }}
          </a-descriptions-item>
        </a-descriptions>

        <a-table :columns="columns" :data-source="detail.units" :pagination="false" row-key="identity" size="small" :scroll="{ x: 'max-content' }">
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'resource_type'">{{ t(`assets.sync.resource_types.${unitResourceType(record.identity)}`) }}</template>
            <template v-else-if="column.key === 'location'">{{ record.zone || record.region || t('assets.filters.location.global') }}</template>
            <template v-else-if="column.key === 'state'">
              <a-tag :color="roundUnitStateColor[record.state as RoundUnitState]">{{ t(`assets.sync_rounds.unit_state.${record.state}`) }}</a-tag>
            </template>
            <template v-else-if="column.key === 'note'">{{ unitNote(record.state) }}</template>
            <template v-else-if="column.key === 'started_at'">{{ formatTime(record.started_at) }}</template>
            <template v-else-if="column.key === 'finished_at'">{{ formatTime(record.finished_at) }}</template>
            <template v-else-if="column.key === 'error_code'">
              <a-tooltip v-if="record.error_code != null" :title="errorText(record.error_code)">
                <span class="error-code">{{ record.error_code }}</span>
              </a-tooltip>
              <template v-else>—</template>
            </template>
            <template v-else>{{ record[column.dataIndex] ?? '—' }}</template>
          </template>
        </a-table>
      </template>
    </a-spin>
  </a-drawer>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'
import type { AssetsSyncApi } from '@/api/assets/sync'
import { useI18n } from '@/hooks/useI18n'
import type { RoundCloseReason, RoundUnitState, SyncRoundDetail } from '@/types/assets'
import { providerLabel } from '@/utils/cloud-provider'
import { formatDateTime } from '@/utils/date-time'
import { isBizError } from '@/utils/http-error'
import { coverageText, roundStateColor, roundUnitStateColor, storedErrorKey } from './rounds'

// GET /sync-rounds/:id answers 40401 for any id that is not a visible round.
const NOT_FOUND = 40401

const props = defineProps<{ roundId?: number }>()
const emit = defineEmits<{ close: [] }>()

const { t, te } = useI18n()
const api = inject<AssetsSyncApi>('assetsSyncApi')!

const detail = ref<SyncRoundDetail | null>(null)
const loading = ref(false)
const failed = ref(false)
const notFound = ref(false)
let generation = 0
let alive = true

// Each round opened takes a new generation; a late response for an earlier
// round (or after closing) is dropped.
async function load() {
  const token = ++generation
  const current = () => alive && token === generation
  detail.value = null
  failed.value = false
  notFound.value = false
  loading.value = false
  const id = props.roundId
  if (id === undefined) return
  loading.value = true
  try {
    const result = await api.getRound(id)
    if (current()) detail.value = result
  } catch (error) {
    if (!current()) return
    if (isBizError(error) && error.code === NOT_FOUND) notFound.value = true
    else failed.value = true
  } finally {
    if (current()) loading.value = false
  }
}
watch(() => props.roundId, () => { void load() }, { immediate: true })
onBeforeUnmount(() => { alive = false; generation += 1 })

// Units that never ran: pending ones wait in an open round; omitted ones
// were left out when the round closed. Their note names only the cause, as
// the state column already says "Not run".
const omittedReasons = new Set<string>(['completed', 'stopped_identity', 'stopped_deadline', 'stopped_canceled', 'stopped_error', 'planning_failed', 'skipped', 'expired'] satisfies RoundCloseReason[])
function unitNote(state: RoundUnitState): string {
  if (state === 'pending') return t('assets.sync_rounds.unit_note.pending')
  if (state !== 'omitted') return ''
  const reason = detail.value?.close_reason
  return t(`assets.sync_rounds.unit_note.omitted.${reason && omittedReasons.has(reason) ? reason : 'unknown'}`)
}
// A unit identity is "<resource_type>/<location_type>/<location>".
function unitResourceType(identity: string) { return identity.split('/')[0] }
function errorText(code: number) {
  const key = storedErrorKey(code)
  return te(key) ? t(key) : t('assets.sync_health.error_code', { code })
}
function formatTime(value: string | null | undefined) { return formatDateTime(value ?? '', '—') }

const columns = computed(() => [
  { key: 'resource_type', title: t('assets.sync.resource_type') },
  { key: 'location', title: t('assets.detail.fields.location') },
  { key: 'state', title: t('assets.sync_rounds.state_label') },
  { key: 'note', title: t('assets.sync_rounds.note') },
  { key: 'run_id', title: t('assets.sync_rounds.run_id'), dataIndex: 'run_id' },
  { key: 'started_at', title: t('assets.sync.started_at') },
  { key: 'finished_at', title: t('assets.sync.finished_at') },
  { key: 'items_seen', title: t('assets.sync.items_seen'), dataIndex: 'items_seen' },
  { key: 'error_code', title: t('assets.sync.error') },
])
</script>

<style scoped lang="scss">
.error-code { margin-left: 8px; color: var(--ant-color-error, #ff4d4f); cursor: help; text-decoration: underline dotted; }
</style>
