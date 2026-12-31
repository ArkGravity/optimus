<template>
  <div class="assets-overview" data-testid="assets-overview">
    <div class="overview-toolbar">
      <a-select
        data-testid="overview-provider" class="overview-provider" :value="provider ?? ''" :options="providerChoices"
        :aria-label="t('assets.filters.provider')" @change="setProvider"
      />
    </div>

    <!-- Without resource read nothing is requested; the route guard sends
         the user away on the next navigation. -->
    <a-empty v-if="!canRead" data-testid="overview-no-access" :description="t('assets.overview.no_access')" />
    <a-alert v-else-if="scopeFailed" data-testid="overview-scope-error" type="error" show-icon :message="t('assets.scope.load_failed')">
      <template #action>
        <a-button size="small" data-testid="overview-scope-retry" @click="status.retry()">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>
    <div v-else-if="scopePending" class="overview-pending" data-testid="overview-scope-pending">
      <a-spin />
    </div>
    <!-- The link needs read (the policy list route) and write (configuring). -->
    <a-empty v-else-if="noScope" data-testid="no-asset-scope" :description="t('assets.scope.none')">
      <router-link v-permission="['system:data_policy:read', 'system:data_policy:write']" data-testid="configure-data-policies" to="/system/data-policies">{{ t('assets.scope.configure') }}</router-link>
    </a-empty>
    <a-alert v-else-if="failed" data-testid="overview-error" type="error" show-icon :message="t('assets.overview.error')">
      <template #action>
        <a-button size="small" data-testid="overview-retry" @click="retry">{{ t('common.retry') }}</a-button>
      </template>
    </a-alert>
    <div v-else-if="!view" class="overview-pending" data-testid="overview-loading">
      <a-spin />
    </div>

    <div v-else class="overview-tiles" data-testid="overview-tiles">
      <!-- 1. KPI row -->
      <div class="overview-kpis">
        <div class="overview-kpi" data-testid="kpi-visible">
          <span class="overview-kpi__label">{{ t('assets.overview.kpi.visible_assets') }}</span>
          <span class="overview-kpi__value">{{ formatCount(view.kpis.visible) }}</span>
        </div>
        <div class="overview-kpi" data-testid="kpi-accounts">
          <span class="overview-kpi__label">{{ t('assets.overview.accounts_in_scope') }}</span>
          <span class="overview-kpi__value">{{ formatCount(view.kpis.accounts) }}</span>
        </div>
        <div v-if="view.kpis.roundsComplete" class="overview-kpi" data-testid="kpi-rounds">
          <span class="overview-kpi__label">{{ t('assets.overview.kpi.rounds_complete') }}</span>
          <span class="overview-kpi__value">{{ formatCount(view.kpis.roundsComplete.complete) }} / {{ formatCount(view.kpis.roundsComplete.of) }}</span>
        </div>
        <div class="overview-kpi" data-testid="kpi-changes">
          <span class="overview-kpi__label">{{ t('assets.overview.kpi.changes_24h') }}</span>
          <span class="overview-kpi__value">{{ formatCount(view.kpis.changes24h) }}</span>
        </div>
        <div class="overview-kpi" data-testid="kpi-tag-unknown">
          <span class="overview-kpi__label">{{ t('assets.overview.kpi.tag_unknown') }}</span>
          <span class="overview-kpi__value">{{ formatCount(view.kpis.tagUnknown) }}</span>
        </div>
      </div>

      <!-- 2. Family × provider grid and the region breakdown -->
      <div class="overview-row">
        <a-card class="overview-card overview-card--wide" :title="t('assets.overview.by_family')">
          <table class="overview-table" data-testid="overview-grid">
            <thead>
              <tr>
                <th>{{ t('assets.changes.columns.family') }}</th>
                <th v-for="p in columns" :key="p" :data-provider="p">{{ providerLabel(p) }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="family in overviewFamilies" :key="family">
                <th scope="row">{{ familyLabel(family) }}</th>
                <td v-for="p in columns" :key="p" :data-cell="`${family}-${p}`" :class="`overview-cell--${view.grid[family][p]?.state}`">
                  <template v-if="view.grid[family][p]?.state === 'count'">
                    <router-link :to="cellLink(family, p)">{{ formatCount(cellLive(family, p)) }}</router-link>
                  </template>
                  <template v-else-if="view.grid[family][p]?.state === 'outside_scope'">{{ t('assets.overview.outside_scope') }}</template>
                  <template v-else-if="view.grid[family][p]?.state === 'not_collected'">{{ t('assets.overview.provider_not_collected', { provider: providerLabel(p) }) }}</template>
                  <template v-else>–</template>
                </td>
              </tr>
            </tbody>
          </table>
        </a-card>
        <a-card class="overview-card" :title="t('assets.overview.by_region')">
          <ul class="overview-regions" data-testid="overview-regions">
            <li v-for="row in view.regions" :key="row.region" :data-region="row.region">
              <span>{{ regionLabel(row.region) }}</span>
              <span class="overview-regions__live">{{ formatCount(row.live) }}</span>
            </li>
          </ul>
        </a-card>
      </div>

      <!-- 3. Sync health: both codes and a sync tile only -->
      <a-card v-if="view.sync" class="overview-card" data-testid="overview-sync" :title="t('assets.overview.sync.title')">
        <template v-if="view.sync.tone">
          <p class="overview-sync__tone" :class="`overview-sync__tone--${view.sync.tone.tone}`">
            <span class="status-dot" aria-hidden="true" />
            {{ view.sync.tone.text }}
            <span v-if="view.sync.tone.progress" class="overview-sync__progress">{{ view.sync.tone.progress }}</span>
          </p>
          <p class="overview-sync__denominator">{{ t('assets.overview.sync.denominator', { n: view.sync.accounts }, view.sync.accounts) }}</p>
        </template>
        <p v-else class="overview-sync__denominator">{{ t('assets.overview.whole_account_none') }}</p>
      </a-card>

      <!-- 4. Recent changes -->
      <a-card class="overview-card" data-testid="overview-recent" :title="t('assets.overview.recent.title')">
        <template #extra>
          <router-link data-testid="overview-all-changes" :to="view.allChanges">{{ t('assets.overview.recent.all') }}</router-link>
        </template>
        <p v-if="!view.recordingEnabled" class="overview-recording" data-testid="overview-recording-disabled">{{ t('assets.changes.coverage.recording_disabled') }}</p>
        <p v-if="view.items.length === 0" class="overview-empty">{{ t('assets.overview.recent.empty') }}</p>
        <table v-else class="overview-table">
          <thead>
            <tr>
              <th>{{ t('assets.changes.columns.observed_at') }}</th>
              <th>{{ t('assets.changes.columns.kind') }}</th>
              <th>{{ t('assets.changes.columns.asset') }}</th>
              <th>{{ t('assets.changes.columns.provider') }}</th>
              <th>{{ t('assets.changes.columns.account') }}</th>
              <th v-if="canReadSync">{{ t('assets.changes.columns.run') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in view.items" :key="item.id" :data-change="item.id">
              <td>{{ formatDateTime(item.observed_at, '—', {}, app.locale) }}</td>
              <td>{{ kindLabel(item.kind) }}</td>
              <td>
                <router-link data-testid="change-asset" :to="{ name: detailRoute[item.family], params: { id: item.asset_key } }">{{ item.native_id || item.asset_key }}</router-link>
                <span v-if="item.name" class="overview-muted">{{ item.name }}</span>
              </td>
              <td>{{ providerLabel(item.provider) }}</td>
              <td>{{ item.cloud_account_name || item.cloud_account_id }}</td>
              <td v-if="canReadSync">
                <router-link v-if="item.sync" data-testid="change-run" :to="runLink(item.sync)">#{{ item.sync.run_id }}</router-link>
                <span v-else>—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </a-card>

      <!-- 5. Tag gaps -->
      <a-card class="overview-card" data-testid="overview-tag-gaps" :title="t('assets.overview.tag_gaps.title')">
        <p v-if="view.gaps.length === 0" class="overview-empty" data-testid="overview-tag-gaps-empty">{{ t('assets.overview.tag_gaps.empty') }}</p>
        <table v-else class="overview-table">
          <thead>
            <tr>
              <th>{{ t('assets.changes.columns.family') }}</th>
              <th>{{ t('assets.changes.columns.provider') }}</th>
              <th>{{ t('assets.overview.tag_gaps.live') }}</th>
              <th>{{ t('assets.overview.tag_gaps.unknown') }}</th>
              <th>{{ t('assets.overview.tag_gaps.untagged') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="gap in view.gaps" :key="`${gap.family}-${gap.provider}`" :data-gap="`${gap.family}-${gap.provider}`">
              <td>{{ familyLabel(gap.family) }}</td>
              <td>{{ providerLabel(gap.provider) }}</td>
              <td data-column="live">{{ formatCount(gap.live) }}</td>
              <template v-if="gap.capability === 'supported'">
                <td data-column="unknown">{{ formatCount(gap.unknown ?? 0) }}</td>
                <td data-column="untagged">{{ formatCount(gap.untagged ?? 0) }}</td>
              </template>
              <td v-else colspan="2" class="overview-muted" data-column="capability">{{ capabilityLabel(gap.capability) }}</td>
            </tr>
          </tbody>
        </table>
      </a-card>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter, type LocationQuery } from 'vue-router'
import type { AssetsOverviewApi } from '@/api/assets/overview'
import { useI18n } from '@/hooks/useI18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { AssetsOverview, ChangeFamily, ChangeKind, ChangeSyncRef, Provider, TagCapability } from '@/types/assets'
import { providerLabel } from '@/utils/cloud-provider'
import { formatDateTime } from '@/utils/date-time'
import { relativeTime } from '@/utils/relative-time'
import { runningKey, runningParams, summaryTone } from '@/views/dashboard/sync-summary'
import { provideAssetsScopeState } from './scope'
import {
  allChangesLink, familyGrid, familyListLink, installedProviders, kpis, overviewFamilies, overviewProviders,
  regionBreakdown, REGION_GLOBAL, REGION_OTHER, type OverviewFamily,
} from './overview/model'

const props = withDefaults(defineProps<{ installed?: Record<OverviewFamily, Provider[]> }>(), { installed: () => installedProviders })

const OVERVIEW_PATH = '/assets/overview'
const RESOURCE = 'assets:resource:read'
const SYNC = 'assets:sync:read'
const detailRoute: Record<ChangeFamily, string> = {
  instance: 'assets.instances.detail', vpc: 'assets.vpcs.detail', subnet: 'assets.subnets.detail',
  firewall: 'assets.firewalls.detail', database: 'assets.databases.detail',
}

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const api = inject<AssetsOverviewApi>('assetsOverviewApi')!
const canRead = computed(() => auth.permissions.includes(RESOURCE))
const { scope, status } = provideAssetsScopeState(() => canRead.value)

// The sync card and the Run links need both codes; the server applies the
// same gate, and the client hides them at once when a code is revoked.
const canReadSync = computed(() => canRead.value && auth.permissions.includes(SYNC))
const identity = computed(() => `${auth.user?.id ?? ''}|${auth.permissions.join('|')}`)

// Provider: a single valid value in ?provider=, otherwise every provider.
function readProvider(query: LocationQuery): Provider | undefined {
  const raw = query.provider
  return typeof raw === 'string' && (overviewProviders as string[]).includes(raw) ? raw as Provider : undefined
}
const provider = computed(() => readProvider(route.query))
const providerChoices = computed(() => [
  { value: '', label: t('assets.overview.provider_all') },
  ...overviewProviders.map(value => ({ value, label: providerLabel(value) })),
])
function withProvider(query: LocationQuery, value: Provider | undefined): LocationQuery {
  const next: LocationQuery = { ...query }
  delete next.provider
  if (value) next.provider = value
  return next
}
function setProvider(value: unknown) {
  const next = (overviewProviders as unknown[]).includes(value) ? value as Provider : undefined
  if (next === provider.value) return
  void router.replace({ path: route.path, query: withProvider(route.query, next), hash: route.hash })
}
// An invalid or empty provider is removed by replace; the request is sent
// without it.
watch(() => route.query.provider, raw => {
  if (route.path !== OVERVIEW_PATH || raw === undefined || provider.value) return
  void router.replace({ path: route.path, query: withProvider(route.query, undefined), hash: route.hash })
}, { immediate: true })

// Scope states. The owner exposes a summary only for the identity it was
// fetched for, so an identity change reads as pending at once.
const scopeFailed = computed(() => status.failed.value)
const scopePending = computed(() => !scope.value && !scopeFailed.value)
const noScope = computed(() => scope.value?.has_read_grant === false)

// One overview result per request key: identity, permission set, scope
// generation (each fetched summary is a new object) and provider.
const result = shallowRef<AssetsOverview | null>(null)
const failed = ref(false)
let generation = 0
let alive = true

async function load() {
  const token = ++generation
  const current = () => alive && token === generation
  const params = provider.value ? { provider: provider.value } : {}
  try {
    const data = await api.get(params)
    if (current()) result.value = data
  } catch {
    if (current()) failed.value = true
  }
}

watch([identity, scope, provider, canRead], (next, prev) => {
  // Any change clears the summary and the result at once and drops every
  // earlier response.
  generation++
  result.value = null
  failed.value = false
  if (!canRead.value) return
  // A provider change re-reads the scope too, so a data-policy change
  // without an RBAC change is picked up; the overview follows the summary.
  // The initial delivery (an empty previous array) is not a transition.
  if (prev && prev.length > 0 && next[2] !== prev[2]) {
    status.refresh()
    return
  }
  if (!scope.value?.has_read_grant) return
  void load()
}, { immediate: true })
onBeforeUnmount(() => { alive = false; generation++ })

// A failed overview retries through the scope, then the overview follows.
function retry() {
  if (!canRead.value) return
  failed.value = false
  status.refresh()
}

const columns = computed<Provider[]>(() => (provider.value ? [provider.value] : overviewProviders))

function ago(iso: string): string {
  return relativeTime(iso, app.locale)
}

const view = computed(() => {
  const data = result.value
  if (!data || !canRead.value) return null
  const showSync = canReadSync.value
  const counts = data.counts ?? []
  let sync: { accounts: number; tone: { tone: string; text: string; progress: string } | null } | null = null
  if (showSync && data.sync) {
    const summary = data.sync.summary
    let tone = null
    if (summary) {
      const toned = summaryTone(summary, ago)
      const text = toned.count === undefined ? t(toned.key, toned.params ?? {}) : t(toned.key, toned.params ?? {}, toned.count)
      const progress = toned.tone !== 'running' && summary.running > 0 ? t(runningKey(summary), runningParams(summary)) : ''
      tone = { tone: toned.tone, text, progress }
    }
    sync = { accounts: data.sync.whole_account_accounts, tone }
  }
  return {
    kpis: kpis(data, showSync),
    grid: familyGrid(counts, scope.value?.families ?? null, columns.value, props.installed),
    regions: regionBreakdown(counts),
    sync,
    items: data.recent_changes.items,
    recordingEnabled: data.history.recording_enabled,
    allChanges: allChangesLink(data, provider.value),
    gaps: data.tag_gaps ?? [],
  }
})

function cellLive(family: OverviewFamily, p: Provider): number {
  const cell = view.value?.grid[family][p]
  return cell?.state === 'count' ? cell.live : 0
}
function cellLink(family: OverviewFamily, p: Provider) {
  return familyListLink(family, p)
}
function formatCount(value: number): string {
  return value.toLocaleString(app.locale)
}
function familyLabel(family: ChangeFamily): string {
  return t(`assets.changes.family.${family}`)
}
function kindLabel(kind: ChangeKind): string {
  return t(`assets.changes.kind.${kind}`)
}
function capabilityLabel(capability: TagCapability): string {
  return capability === 'not_collected' ? t('assets.overview.tag_gaps.capability.not_collected') : t('assets.overview.tag_gaps.capability.not_applicable')
}
function regionLabel(region: string): string {
  if (region === REGION_GLOBAL) return t('assets.overview.region_global')
  if (region === REGION_OTHER) return t('assets.overview.region_other')
  return region
}
function runLink(sync: ChangeSyncRef) {
  return `/assets/sync/runs?round_id=${sync.round_id}&focus_run=${sync.run_id}`
}
</script>

<style scoped lang="scss">
.assets-overview { display: flex; flex-direction: column; gap: 16px; }
.overview-toolbar { display: flex; justify-content: flex-end; }
.overview-provider { width: 180px; }
.overview-pending { display: flex; justify-content: center; padding: 48px 0; }
.overview-tiles { display: flex; flex-direction: column; gap: 16px; }
.overview-kpis { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 16px; }
.overview-kpi {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 16px;
  background: var(--ant-color-bg-container);
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: var(--ant-border-radius);
}
.overview-kpi__label { color: var(--ant-color-text-secondary); }
.overview-kpi__value { color: var(--ant-color-text); font-size: 24px; font-weight: 600; }
.overview-row { display: grid; grid-template-columns: minmax(0, 2fr) minmax(0, 1fr); gap: 16px; }
.overview-table { width: 100%; border-collapse: collapse; }
.overview-table th,
.overview-table td { padding: 8px; text-align: left; border-bottom: 1px solid var(--ant-color-border-secondary); }
.overview-table thead th { color: var(--ant-color-text-secondary); font-weight: 500; }
.overview-cell--outside_scope,
.overview-cell--not_collected,
.overview-cell--unknown { color: var(--ant-color-text-tertiary); }
.overview-regions { margin: 0; padding: 0; list-style: none; }
.overview-regions li { display: flex; justify-content: space-between; padding: 6px 0; border-bottom: 1px solid var(--ant-color-border-secondary); }
.overview-regions__live { color: var(--ant-color-text); font-variant-numeric: tabular-nums; }
.overview-muted { margin-left: 8px; color: var(--ant-color-text-secondary); }
.overview-empty,
.overview-recording { color: var(--ant-color-text-secondary); }
.overview-sync__tone { display: flex; gap: 8px; align-items: center; margin: 0 0 8px; color: var(--ant-color-text); }
.overview-sync__progress,
.overview-sync__denominator { color: var(--ant-color-text-secondary); }
.overview-sync__denominator { margin: 0; }
.status-dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; background: var(--ant-color-text-disabled); }
.overview-sync__tone--success .status-dot { background: var(--ant-color-success); }
.overview-sync__tone--failed .status-dot { background: var(--ant-color-error); }
.overview-sync__tone--running .status-dot { background: var(--ant-color-primary); }
.overview-sync__tone--partial .status-dot { background: var(--ant-color-warning); }
.overview-sync__tone--unknown .status-dot { background: var(--ant-color-text-quaternary); }
@media (max-width: 960px) {
  .overview-row { grid-template-columns: minmax(0, 1fr); }
}
</style>
