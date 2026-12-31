<template>
  <a-card data-testid="asset-related" size="small" class="asset-related" :title="t('assets.related.title')">
    <a-alert v-if="failed" type="error" :message="t('assets.related.load_failed')" show-icon />
    <a-spin :spinning="loading">
      <dl v-if="related" class="related-groups">
        <div v-for="g in related.groups" :key="g.group" class="related-group" :data-group="g.group">
          <dt data-group-name>{{ relatedGroupName(g, t) }}</dt>
          <dd>
            <span v-if="relatedStatusText(g, t)" class="related-status" data-group-status>{{ relatedStatusText(g, t) }}</span>
            <ul v-if="g.items.length" class="related-items">
              <li v-for="(item, index) in g.items" :key="`${index}:${item.ref}`" data-item>
                <RouterLink v-if="relatedDetailLink(item, g.target_family)" :to="relatedDetailLink(item, g.target_family)!">{{ item.name || item.ref }}</RouterLink>
                <template v-else>
                  <span class="related-muted">{{ t('assets.related.not_visible') }}</span>
                  <code class="related-ref">{{ item.ref }}</code>
                </template>
                <span v-if="item.visible && (item.region || item.native_status)" class="related-muted">{{ [item.region, item.native_status].filter(Boolean).join(' · ') }}</span>
              </li>
            </ul>
            <RouterLink v-if="relatedMore(g) > 0 && relatedDrillDownLink(g)" data-testid="related-more" :to="relatedDrillDownLink(g)!">{{ t('assets.related.more', { n: relatedMore(g) }) }}</RouterLink>
          </dd>
        </div>
      </dl>
    </a-spin>
  </a-card>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { RouterLink } from 'vue-router'
import type { AssetsResourceApi } from '@/api/assets/resource'
import { useI18n } from '@/hooks/useI18n'
import { usePermission } from '@/hooks/usePermission'
import { useAuthStore } from '@/stores/auth'
import type { AssetFamily, AssetKey, RelatedResponse } from '@/types/assets'
import { relatedDetailLink, relatedDrillDownLink, relatedGroupName, relatedMore, relatedStatusText } from './related'

const props = defineProps<{ family: AssetFamily; assetKey: AssetKey }>()
const { t } = useI18n()
const { has } = usePermission()
const auth = useAuthStore()
const api = inject<AssetsResourceApi>('assetsResourceApi')!
const canRead = computed(() => has('assets:resource:read'))
// The card belongs to one user and permission set; codes left over after a
// null user never allow a request.
const identity = computed(() => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`)
const eligible = computed(() => !!auth.user && canRead.value)

const related = shallowRef<RelatedResponse>()
const loading = ref(false)
const failed = ref(false)
let generation = 0
let alive = true

// Drops the shown groups, the request state and every pending continuation.
function invalidate() {
  generation += 1
  related.value = undefined
  failed.value = false
  loading.value = false
}

async function load() {
  if (!alive || !eligible.value) { invalidate(); return }
  const token = ++generation
  const current = () => alive && token === generation
  related.value = undefined
  failed.value = false
  loading.value = true
  try {
    const result = await api.getRelated(props.family, props.assetKey)
    if (current()) related.value = result
  } catch {
    // Any failure has one neutral message; server text is never shown.
    if (current()) failed.value = true
  } finally {
    if (current()) loading.value = false
  }
}

const inputs = [() => props.family, () => props.assetKey, identity, eligible] as const
// Synchronous: a new source, user or permission set clears at once.
watch(inputs, invalidate, { flush: 'sync' })
// Batched: one reload after the store has settled (sign-out and sign-in
// write the user and the codes separately), only while eligible.
watch(inputs, () => { if (eligible.value) void load() })
void load()
onBeforeUnmount(() => { alive = false; generation += 1 })
</script>

<style scoped>
.asset-related { margin-top: 16px; }
.related-groups { margin: 0; }
.related-group { display: grid; grid-template-columns: minmax(120px, 220px) 1fr; gap: 12px; padding: 8px 0; border-bottom: 1px solid var(--ant-color-border-secondary); }
.related-group:last-child { border-bottom: none; }
.related-group dt { color: var(--ant-color-text-secondary); font-size: 12px; }
.related-group dd { margin: 0; overflow-wrap: anywhere; }
.related-items { list-style: none; margin: 0; padding: 0; }
.related-items li { display: flex; flex-wrap: wrap; gap: 8px; align-items: baseline; }
.related-muted, .related-status { color: var(--ant-color-text-secondary); }
.related-ref { font-size: 12px; }
</style>
