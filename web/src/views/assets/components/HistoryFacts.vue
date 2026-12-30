<template>
  <ul class="history-facts" data-testid="history-facts">
    <li v-for="line in lines" :key="line.key" :class="{ 'history-facts__warning': line.warning }">{{ line.text }}</li>
  </ul>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/hooks/useI18n'
import type { HistoryFacts, UnitCoverage } from '@/types/assets'
import { formatDateTime } from '@/utils/date-time'

// list mode shows configuration facts only; timeline mode adds the unit's
// coverage, which is null when the caller may not read sync history.
// omitCaveat leaves the coverage caveat to a copy the parent renders next
// to the rows it explains, so the page shows it once.
const props = defineProps<{
  history: HistoryFacts
  coverage?: UnitCoverage | null
  earliestRetainedAt?: string | null
  mode: 'list' | 'timeline'
  omitCaveat?: boolean
}>()
const { t } = useI18n()

interface Line { key: string; text: string; warning?: boolean }

function time(value: string) { return formatDateTime(value, '—') }

const lines = computed<Line[]>(() => {
  const h = props.history
  const out: Line[] = []
  // The installation date is a server-local date and is rendered as given.
  out.push(h.schema_installed_on
    ? { key: 'schema', text: t('assets.changes.coverage.schema_installed', { date: h.schema_installed_on }) }
    : { key: 'schema', text: t('assets.changes.coverage.schema_unknown') })
  // The explanation holds for retained rows whatever the current setting;
  // a disabled configuration adds its warning once.
  out.push({ key: 'recording', text: t('assets.changes.coverage.recording_note') })
  if (!h.recording_enabled) out.push({ key: 'recording-disabled', text: t('assets.changes.coverage.recording_disabled'), warning: true })
  if (props.mode === 'timeline') out.push(...coverageLines(props.coverage ?? null))
  if (h.retention_days === 0) out.push({ key: 'retention', text: t('assets.changes.coverage.retention_disabled') })
  else if (h.retention_horizon) out.push({ key: 'retention', text: t('assets.changes.coverage.retention', { time: time(h.retention_horizon) }) })
  if (props.earliestRetainedAt) out.push({ key: 'oldest', text: t('assets.changes.coverage.oldest', { time: time(props.earliestRetainedAt) }) })
  return out
})

function coverageLines(coverage: UnitCoverage | null): Line[] {
  if (!coverage) return [{ key: 'hidden', text: t('assets.changes.coverage.hidden') }]
  if (!coverage.unit_known) return [{ key: 'unit', text: t('assets.changes.coverage.unit_unknown') }]
  const out: Line[] = [coverage.baseline_at
    ? { key: 'baseline', text: t('assets.changes.coverage.baseline', { time: time(coverage.baseline_at) }) }
    : { key: 'baseline', text: t('assets.changes.coverage.baseline_pending') }]
  if (coverage.gap_open_since) out.push({ key: 'gap-open', text: t('assets.changes.coverage.gap_open', { time: time(coverage.gap_open_since) }), warning: true })
  // When both gap facts are set, the end belongs to an earlier gap.
  if (coverage.previous_gap_ended_at) out.push({ key: 'gap-ended', text: t('assets.changes.coverage.gap_ended', { time: time(coverage.previous_gap_ended_at) }) })
  if (!props.omitCaveat) out.push({ key: 'caveat', text: t('assets.changes.coverage.caveat') })
  return out
}
</script>

<style scoped>
.history-facts { margin: 0; padding-left: 20px; color: var(--ant-color-text-secondary); }
.history-facts__warning { color: var(--ant-color-warning); }
</style>
