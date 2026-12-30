<template>
  <div class="asset-history" data-testid="asset-history">
    <a-alert v-if="error" type="error" :message="error" show-icon />
    <a-spin :spinning="loading">
      <template v-if="timeline">
        <HistoryFacts
          mode="timeline" :history="timeline.history" :coverage="coverage"
          :earliest-retained-at="timeline.earliest_retained_at" :omit-caveat="hasRowsBeforeBaseline"
        />
        <!-- Rows observed before the coverage start (from before a reset, or
             cascade exits) are shown normally and explained by the caveat,
             which then moves here from the facts panel: one copy on screen. -->
        <p v-if="hasRowsBeforeBaseline" class="asset-history__caveat" data-testid="history-caveat">{{ t('assets.changes.coverage.caveat') }}</p>
        <a-table
          v-if="timeline.items.length" class="asset-history__table" row-key="id" size="small"
          :columns="columns" :data-source="timeline.items" :pagination="false" :custom-row="customRow"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'observed_at'">{{ formatDateTime(record.observed_at, '—') }}</template>
            <template v-else-if="column.key === 'kind'">{{ t(`assets.changes.kind.${record.kind}`) }}</template>
            <template v-else-if="column.key === 'change'"><ChangeDiff :item="record" /></template>
            <template v-else-if="column.key === 'evidence_source'">{{ t(`assets.changes.evidence.${record.evidence}`) }} / {{ t(`assets.changes.source.${record.source}`) }}</template>
            <template v-else-if="column.key === 'run'">
              <RouterLink v-if="record.sync && canSync" :to="runLink(record.sync)">#{{ record.sync.run_id }}</RouterLink>
              <template v-else>—</template>
            </template>
          </template>
        </a-table>
        <!-- An empty timeline never claims that nothing happened: it names
             what the coverage facts can prove. -->
        <a-empty v-else :description="emptyText" />
        <div class="asset-history__paging">
          <!-- A cursor page can go stale (retention prunes what it continued
               from); the first page is always one step away. -->
          <a-button v-if="seek" data-testid="history-first" :disabled="loading" @click="load({})">{{ t('assets.changes.paging.first') }}</a-button>
          <a-button data-testid="history-newer" :disabled="!timeline.newer_cursor || loading" @click="goPage('newer')">{{ t('assets.changes.paging.newer') }}</a-button>
          <a-button data-testid="history-older" :disabled="!timeline.older_cursor || loading" @click="goPage('older')">{{ t('assets.changes.paging.older') }}</a-button>
        </div>
      </template>
    </a-spin>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { RouterLink } from 'vue-router'
import type { AssetsHistoryApi, PageDirection, TimelineParams } from '@/api/assets/history'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import type { AssetKey, ChangeItem, ChangeSyncRef, TimelineFamily, TimelineResponse } from '@/types/assets'
import { formatDateTime } from '@/utils/date-time'
import { isBizError } from '@/utils/http-error'
import ChangeDiff from './ChangeDiff.vue'
import HistoryFacts from './HistoryFacts.vue'

const props = defineProps<{ family: TimelineFamily; assetKey: AssetKey | number }>()
const { t } = useI18n()
const { has } = usePermission()
const auth = useAuthStore()
const canRead = computed(() => has('assets:resource:read'))
// Coverage and run links are sync-only facts; they are rendered only while
// the current permissions still allow them.
const canSync = computed(() => has('assets:sync:read'))
const identity = computed(() => auth.user?.id ?? null)
const api = inject<AssetsHistoryApi>('assetsHistoryApi')!

// The visible page is always exactly one server page: Older and Newer
// replace it, so rows are never duplicated or appended.
const timeline = shallowRef<TimelineResponse>()
// Whether the visible page answered a cursor request (Older or Newer).
const seek = ref(false)
const loading = ref(false)
const error = ref('')
let generation = 0
let alive = true

async function load(params: TimelineParams) {
  const token = ++generation
  error.value = ''
  loading.value = false
  // Signed out (or not yet known) or without resource read: nothing is sent.
  if (!canRead.value || identity.value === null) { timeline.value = undefined; seek.value = false; return }
  loading.value = true
  // A visible page means navigation within the same asset and user (the
  // watcher clears it on any change of those); a first load has none.
  const navigating = timeline.value !== undefined
  const current = () => alive && token === generation
  try {
    const result = await api.getTimeline(props.family, props.assetKey, params)
    if (current()) { timeline.value = result; seek.value = !!params.cursor }
  } catch (cause) {
    if (!current()) return
    // A failed first load has nothing to show. A failed Older, Newer or
    // First page keeps the visible page and its cursors only when the
    // failure is retryable; a definitive answer (hidden or absent, denied)
    // withdraws what was shown.
    if (!navigating || !retryable(cause)) { timeline.value = undefined; seek.value = false }
    error.value = isBizError(cause) ? cause.message : t('network.error')
  } finally {
    if (current()) loading.value = false
  }
}

// Network failures and server-side (1xxxx, 5xxxx) or rate-limit errors may
// pass on retry; every other business error is the server's answer about
// this asset for this caller.
function retryable(cause: unknown): boolean {
  if (!isBizError(cause)) return true
  return cause.code < 40000 || cause.code >= 50000 || cause.code === 42901
}

function goPage(direction: PageDirection) {
  const cursor = direction === 'older' ? timeline.value?.older_cursor : timeline.value?.newer_cursor
  if (cursor) void load({ cursor, direction })
}

// A new asset, family, user or either permission starts over at the first
// page: the visible page and its cursors are dropped synchronously and every
// earlier response is invalidated before the reload (if resource read stays).
watch([() => props.family, () => props.assetKey, canRead, canSync, identity], () => {
  timeline.value = undefined
  seek.value = false
  void load({})
}, { immediate: true, flush: 'sync' })
onBeforeUnmount(() => { alive = false; generation += 1; timeline.value = undefined })

// Instants carry microseconds, which Date drops: order them as integer
// microseconds (exact for every instant up to year 2255).
function micros(at: string): number {
  const match = /^(.*T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/i.exec(at)
  if (!match) return Date.parse(at) * 1000
  return Date.parse(`${match[1]}${match[3]}`) * 1000 + Number((match[2] ?? '').padEnd(6, '0').slice(0, 6))
}
const coverage = computed(() => (canSync.value ? timeline.value?.coverage ?? null : null))
const baselineMicros = computed(() => {
  const at = coverage.value?.baseline_at
  return at ? micros(at) : undefined
})
function beforeBaseline(item: ChangeItem) {
  return baselineMicros.value !== undefined && micros(item.observed_at) < baselineMicros.value
}
const hasRowsBeforeBaseline = computed(() => timeline.value?.items.some(beforeBaseline) ?? false)
function customRow(record: ChangeItem) {
  return beforeBaseline(record) ? { 'data-before-baseline': 'true' } : {}
}

// An empty first page is described by what coverage can prove; an empty
// seek describes only that page, since earlier pages may still hold rows.
const emptyText = computed(() => {
  if (seek.value) return t('assets.changes.empty.page')
  const facts = coverage.value
  if (!facts) return t('assets.changes.empty.hidden')
  if (!facts.baseline_at) return t('assets.changes.empty.no_baseline')
  return t('assets.changes.empty.since', { time: formatDateTime(facts.baseline_at, '—') })
})

function runLink(sync: ChangeSyncRef) {
  return `/assets/sync/runs?round_id=${sync.round_id}&focus_run=${sync.run_id}`
}

const columns = computed(() => [
  { key: 'observed_at', title: t('assets.changes.columns.observed_at') },
  { key: 'kind', title: t('assets.changes.columns.kind') },
  { key: 'change', title: t('assets.changes.columns.change') },
  { key: 'evidence_source', title: t('assets.changes.columns.evidence_source') },
  { key: 'run', title: t('assets.changes.columns.run') },
])
</script>

<style scoped>
.asset-history { display: flex; flex-direction: column; gap: 12px; }
.asset-history__caveat { margin: 0; color: var(--ant-color-warning); }
.asset-history__table { margin-top: 4px; }
.asset-history__paging { display: flex; gap: 8px; justify-content: flex-end; margin-top: 16px; }
</style>
