<template>
  <div class="change-diff">
    <template v-if="lines.length">
      <div v-for="line in lines" :key="line.field" data-testid="change-line">{{ line.text }}</div>
    </template>
    <span v-else>{{ t(`assets.changes.kind.${item.kind}`) }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/hooks/useI18n'
import type { ChangeItem, ChangeProjection } from '@/types/assets'

const props = defineProps<{ item: ChangeItem }>()
const { t } = useI18n()

const knownFields = ['status', 'addresses', 'publicly_accessible', 'engine_version']

function fieldLabel(field: string) {
  return knownFields.includes(field) ? t(`assets.changes.field.${field}`) : field
}

// A null value is unknown (not reported); an empty value renders as a dash.
function value(projection: ChangeProjection | null, field: string): string {
  const raw = projection ? (projection as Record<string, unknown>)[field] : undefined
  if (raw === null) return t('assets.changes.value.unknown')
  if (raw === undefined || raw === '') return '—'
  if (typeof raw === 'boolean') return t(raw ? 'assets.detail.yes' : 'assets.detail.no')
  if (Array.isArray(raw)) return raw.length ? raw.map(String).join(', ') : '—'
  return typeof raw === 'string' ? raw : JSON.stringify(raw)
}

// Projection fields in canonical order; empty for lifecycle families.
function fields(projection: ChangeProjection | null): string[] {
  return projection ? Object.keys(projection).sort((a, b) => order(a) - order(b)) : []
}
function order(field: string) {
  const index = knownFields.indexOf(field)
  return index < 0 ? knownFields.length : index
}

const lines = computed(() => {
  const { kind, before, after, changed_fields: changed } = props.item
  if (kind === 'updated') {
    return changed.map(field => ({
      field,
      text: t('assets.changes.diff.update', { field: fieldLabel(field), before: value(before, field), after: value(after, field) }),
    }))
  }
  // Entries carry the after projection, exits the before projection;
  // cascade exits carry neither and render the kind label only.
  const side = kind === 'first_seen' || kind === 'reappeared' ? after : kind === 'missing_sweep' ? before : null
  return fields(side).map(field => ({ field, text: t('assets.changes.diff.value', { field: fieldLabel(field), value: value(side, field) }) }))
})
</script>

<style scoped>
.change-diff { overflow-wrap: anywhere; }
</style>
