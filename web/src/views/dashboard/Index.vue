<template>
  <div class="overview">
    <header class="overview-head">
      <h1 class="overview-title">{{ greeting }}</h1>
      <p v-if="syncSummary" class="overview-sub" :class="`overview-sub--${syncSummary.tone}`">
        <span class="status-dot" aria-hidden="true" />
        {{ syncSummary.text }}
        <span v-if="syncSummary.progress" class="overview-progress">{{ syncSummary.progress }}</span>
      </p>
    </header>

    <section v-if="mapLanes.length" class="map" aria-labelledby="map-title">
      <div class="map-intro">
        <h2 id="map-title" class="section-title">{{ $t('dashboard.map.title') }}</h2>
        <p class="section-desc">{{ $t('dashboard.map.desc') }}</p>
      </div>

      <div class="map-row map-row--head" aria-hidden="true">
        <span />
        <span v-for="column in columnKeys" :key="column" class="map-column">{{ $t(`dashboard.map.columns.${column}`) }}</span>
      </div>

      <div v-for="lane in mapLanes" :key="lane.key" class="map-row" role="group" :aria-label="$t(`dashboard.map.lanes.${lane.key}`)">
        <div class="lane-label">
          <component :is="laneIcons[lane.key]" class="lane-icon" />
          {{ $t(`dashboard.map.lanes.${lane.key}`) }}
        </div>
        <div
          v-for="(column, index) in lane.columns"
          :key="index"
          class="map-cell"
          :class="{
            'map-cell--linked': index > 0 && column.length && lane.columns[index - 1]?.length,
            'map-cell--live': index > 0 && columnLive(lane.columns, index - 1, counts),
          }"
        >
          <router-link
            v-for="key in column"
            :key="key"
            class="node"
            :class="`node--${nodeState(lane.columns, index, key, counts, families)}`"
            :to="nodes[key].route"
          >
            <component :is="nodeIcons[key]" class="node-icon" />
            <span class="node-text">
              <span class="node-label">{{ $t(`dashboard.nodes.${key}.label`) }}</span>
              <span v-if="nodeState(lane.columns, index, key, counts, families) === 'next'" class="node-hint node-hint--next">
                <PlusOutlined /> {{ $t(`dashboard.nodes.${key}.action`) }}
              </span>
              <span v-else-if="nodeState(lane.columns, index, key, counts, families) === 'waiting'" class="node-hint">
                {{ $t('dashboard.map.waiting') }}
              </span>
              <span v-else-if="nodeState(lane.columns, index, key, counts, families) === 'out_of_scope'" class="node-hint">
                {{ $t('dashboard.map.out_of_scope') }}
              </span>
            </span>
            <span
              class="node-count"
              :title="counts[key] === null ? $t('dashboard.unavailable') : undefined"
            >{{ formatCount(counts[key]) }}</span>
          </router-link>
        </div>
      </div>
    </section>

    <div v-if="showRuns || showActivity" class="feeds">
      <section v-if="showRuns" class="feed" aria-labelledby="runs-title">
        <header class="feed-head">
          <h2 id="runs-title" class="section-title">{{ $t('dashboard.feeds.runs.title') }}</h2>
          <router-link class="feed-more" to="/assets/sync/runs">{{ $t('dashboard.feeds.view_all') }}</router-link>
        </header>
        <p v-if="runs === null" class="feed-empty">{{ $t('dashboard.unavailable') }}</p>
        <p v-else-if="runs && !runs.length" class="feed-empty">{{ $t('dashboard.feeds.runs.empty') }}</p>
        <ul v-else-if="runs" class="feed-list">
          <li v-for="run in runs" :key="run.id" class="feed-row">
            <!-- The dot only repeats the state named in text next to the time. -->
            <span class="status-dot" :class="`status-dot--${run.state}`" aria-hidden="true" />
            <span class="feed-main">
              <span class="feed-primary">{{ run.cloud_account_name || `#${run.cloud_account_id}` }}</span>
              <span class="feed-secondary">
                {{ $t(`assets.sync.resource_types.${run.resource_type}`) }}<template v-if="run.location || run.region">, {{ run.location || run.region }}</template>
              </span>
            </span>
            <span class="feed-end">
              <span class="feed-state" :class="`feed-state--${run.state}`">{{ $t(`assets.sync.run_state.${run.state}`) }}</span>
              <time class="feed-time" :datetime="run.started_at" :title="absolute(run.started_at)">{{ ago(run.started_at) }}</time>
            </span>
          </li>
        </ul>
      </section>

      <section v-if="showActivity" class="feed" aria-labelledby="activity-title">
        <header class="feed-head">
          <h2 id="activity-title" class="section-title">{{ $t('dashboard.feeds.activity.title') }}</h2>
          <router-link class="feed-more" to="/system/audit-logs">{{ $t('dashboard.feeds.view_all') }}</router-link>
        </header>
        <p v-if="activity === null" class="feed-empty">{{ $t('dashboard.unavailable') }}</p>
        <p v-else-if="activity && !activity.length" class="feed-empty">{{ $t('dashboard.feeds.activity.empty') }}</p>
        <ul v-else-if="activity" class="feed-list">
          <li v-for="entry in activity" :key="entry.id" class="feed-row">
            <span class="feed-main">
              <span class="feed-primary">{{ entry.action }}</span>
              <span class="feed-secondary">
                {{ entry.user_id ? $t('dashboard.feeds.activity.user', { id: entry.user_id }) : $t('dashboard.feeds.activity.system') }}<template v-if="entry.target_type">, {{ entry.target_type }}<template v-if="entry.target_id"> {{ entry.target_id }}</template></template>
              </span>
            </span>
            <time class="feed-time" :datetime="entry.created_at" :title="absolute(entry.created_at)">{{ ago(entry.created_at) }}</time>
          </li>
        </ul>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref, type Component } from 'vue'
import {
  AppstoreOutlined, CloudOutlined, CloudServerOutlined, ClusterOutlined, ContainerOutlined, DatabaseOutlined,
  DeploymentUnitOutlined, DesktopOutlined, FileProtectOutlined, KeyOutlined, PlusOutlined, SafetyCertificateOutlined,
} from '@ant-design/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useI18n } from '@/hooks/useI18n'
import { relativeTime } from '@/utils/relative-time'
import type { AssetsScopeApi } from '@/api/assets/scope'
import type { AssetsSyncApi } from '@/api/assets/sync'
import type { AuditApi } from '@/api/audit'
import type { AuditLogEntry } from '@/types/api'
import type { SyncRoundSummary, SyncRunSummary } from '@/types/assets'
import {
  columnLive, loadCounts, nodes, nodeState, visibleLanes,
  type Counts, type EstateApis, type LaneKey, type NodeKey,
} from './estate'
import { runningKey, runningParams, summaryTone } from './sync-summary'
import { formatDateTime } from '@/utils/date-time'
import { canOpenSection } from '@/utils/section-access'
import { syncRunsSection } from '@/views/assets/sections'

const FEED_SIZE = 6

const auth = useAuthStore()
const app = useAppStore()
const { t } = useI18n()
const apis: EstateApis = {
  cloudKeyApi: inject('cloudKeyApi')!,
  kubeconfigApi: inject('kubeconfigApi')!,
  sshKeyApi: inject('sshKeyApi')!,
  assetsAccountApi: inject('assetsAccountApi')!,
  assetsResourceApi: inject('assetsResourceApi')!,
  clusterApi: inject('clusterApi')!,
  dockerHostApi: inject('dockerHostApi')!,
  appsApplicationApi: inject('appsApplicationApi')!,
}
const syncApi = inject<AssetsSyncApi>('assetsSyncApi')!
const scopeApi = inject<AssetsScopeApi>('assetsScopeApi')!
const auditApi = inject<AuditApi>('auditApi')!

const columnKeys = ['credentials', 'connections', 'resources'] as const
const laneIcons: Record<LaneKey, Component> = {
  cloud: CloudOutlined,
  kubernetes: DeploymentUnitOutlined,
  docker: ContainerOutlined,
}
const nodeIcons: Record<NodeKey, Component> = {
  cloud_key: KeyOutlined,
  cloud_account: CloudServerOutlined,
  instance: DesktopOutlined,
  database: DatabaseOutlined,
  kubeconfig: FileProtectOutlined,
  cluster: ClusterOutlined,
  application: AppstoreOutlined,
  ssh_key: SafetyCertificateOutlined,
  docker_host: ContainerOutlined,
}

const counts = ref<Counts>({})
// undefined = loading; null = the request failed.
const runs = ref<SyncRunSummary[] | null>()
const roundSummary = ref<SyncRoundSummary | null>()
const activity = ref<AuditLogEntry[] | null>()
// The caller's asset data-scope families; null while unknown (not needed,
// loading or failed), which keeps the default hints.
const families = ref<string[] | null>(null)

// The page title greets the signed-in user; the header already names the page.
const greeting = computed(() => {
  const hour = new Date().getHours()
  const part = hour >= 5 && hour < 12 ? 'morning' : hour >= 12 && hour < 18 ? 'afternoon' : 'evening'
  const name = auth.user?.display_name || auth.user?.username || ''
  return t(`dashboard.greeting.${part}`, { name })
})

const mapLanes = computed(() => visibleLanes(auth.permissions))
// Same gate as the sync runs section: the list needs sync and resource read.
const showRuns = computed(() => canOpenSection(syncRunsSection, auth.permissions))
const showActivity = computed(() => auth.permissions.includes('system:audit:read'))

// One sentence about inventory freshness from the scoped round summary; the
// raw feed never decides it. Running progress is shown next to, never
// instead of, a terminal tone that outranks it.
const syncSummary = computed(() => {
  if (!showRuns.value || !roundSummary.value) return null
  const summary = roundSummary.value
  const { tone, key, params, count } = summaryTone(summary, ago)
  const progress = tone !== 'running' && summary.running > 0
    ? t(runningKey(summary), runningParams(summary))
    : ''
  const text = count === undefined ? t(key, params ?? {}) : t(key, params ?? {}, count)
  return { tone, text, progress }
})

function formatCount(value: number | null | undefined): string {
  return typeof value === 'number' ? value.toLocaleString(app.locale) : '–'
}
function ago(iso: string): string {
  return relativeTime(iso, app.locale)
}
function absolute(iso: string): string {
  return formatDateTime(iso, iso, {}, app.locale)
}

async function loadRuns() {
  try {
    runs.value = (await syncApi.listRuns({ page: 1, size: FEED_SIZE })).items
  } catch {
    runs.value = null
  }
}
async function loadRoundSummary() {
  try {
    roundSummary.value = await syncApi.getRoundSummary()
  } catch {
    roundSummary.value = null
  }
}
async function loadScope() {
  try {
    families.value = (await scopeApi.get()).families
  } catch {
    families.value = null
  }
}
async function loadActivity() {
  try {
    activity.value = (await auditApi.list({ page: 1, page_size: FEED_SIZE })).items
  } catch {
    activity.value = null
  }
}

onMounted(() => {
  const keys = mapLanes.value.flatMap(lane => lane.columns.flat())
  void loadCounts(keys, apis).then(result => { counts.value = result })
  if (keys.some(key => nodes[key].family)) void loadScope()
  if (showRuns.value) {
    void loadRuns()
    void loadRoundSummary()
  }
  if (showActivity.value) void loadActivity()
})
</script>

<style scoped lang="scss">
.overview {
  --map-gap: 44px;
  display: flex;
  flex-direction: column;
  gap: 20px;
  max-width: 1280px;
  margin: 0 auto;
}

.overview-head {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px 20px;
}
.overview-title {
  margin: 0;
  font-size: 24px;
  font-weight: 650;
  line-height: 1.25;
  color: var(--ant-color-text);
}
.overview-sub {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  color: var(--ant-color-text-secondary);
}
.overview-sub--success .status-dot { background: var(--ant-color-success); }
.overview-sub--failed .status-dot { background: var(--ant-color-error); }
.overview-sub--running .status-dot { background: var(--ant-color-primary); }
.overview-sub--partial .status-dot { background: var(--ant-color-warning); }
.overview-sub--unknown .status-dot { background: var(--ant-color-text-quaternary); }
.overview-sub--idle .status-dot { background: var(--ant-color-text-disabled); }

.status-dot {
  flex-shrink: 0;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--ant-color-text-disabled);
}
.status-dot--success { background: var(--ant-color-success); }
.status-dot--failed { background: var(--ant-color-error); }
.status-dot--running { background: var(--ant-color-primary); }
.status-dot--interrupted { background: var(--ant-color-warning); }
.overview-progress {
  color: var(--ant-color-text-tertiary);
  font-size: 13px;
}

.section-title {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--ant-color-text);
}
.section-desc {
  margin: 4px 0 0;
  color: var(--ant-color-text-secondary);
}

// The map: one row per dependency chain, connectors drawn in the column gap.
.map {
  padding: 20px 24px 8px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 10px;
  background-color: var(--ant-color-bg-container);
  // A faint survey grid behind the map.
  background-image:
    linear-gradient(var(--ant-color-fill-quaternary) 1px, transparent 1px),
    linear-gradient(90deg, var(--ant-color-fill-quaternary) 1px, transparent 1px);
  background-size: 24px 24px;
}
.map-intro {
  margin-bottom: 16px;
}
.map-row {
  display: grid;
  grid-template-columns: 170px repeat(3, minmax(0, 1fr));
  column-gap: var(--map-gap);
  align-items: center;
  padding: 16px 0;
  border-top: 1px solid var(--ant-color-border-secondary);
}
.map-row--head {
  padding: 0 0 8px;
  border-top: 0;
}
.map-column {
  color: var(--ant-color-text-tertiary);
  font-size: 13px;
}
.lane-label {
  display: flex;
  align-items: center;
  gap: 10px;
  font-weight: 600;
  color: var(--ant-color-text);
}
.lane-icon {
  font-size: 18px;
  color: var(--ant-color-primary);
}

.map-cell {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
// Connector from the previous column: dashed until that column has records.
.map-cell--linked::before {
  content: '';
  position: absolute;
  top: 50%;
  right: 100%;
  width: var(--map-gap);
  border-top: 2px dashed var(--ant-color-border);
}
.map-cell--linked.map-cell--live::before {
  border-top-style: solid;
  border-color: var(--ant-color-primary);
}

.node {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 56px;
  padding: 10px 14px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 8px;
  background: var(--ant-color-bg-container);
  color: var(--ant-color-text);
  transition: border-color 0.15s;

  &:hover {
    border-color: var(--ant-color-primary);
    color: var(--ant-color-text);
  }
  &:focus-visible {
    outline: 2px solid var(--ant-color-primary);
    outline-offset: 2px;
  }
}
.node-icon {
  flex-shrink: 0;
  font-size: 18px;
  color: var(--ant-color-text-tertiary);
}
.node-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  line-height: 1.35;
}
.node-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.node-hint {
  overflow: hidden;
  font-size: 12px;
  color: var(--ant-color-text-tertiary);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.node-hint--next {
  color: var(--ant-color-primary-text);
}
.node-count {
  flex-shrink: 0;
  font-size: 20px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
}

.node--active .node-icon { color: var(--ant-color-primary); }
.node--next {
  border-style: dashed;
  border-color: var(--ant-color-primary);
  background: var(--ant-color-primary-bg);
  .node-count { color: var(--ant-color-text-tertiary); }
}
.node--waiting {
  border-style: dashed;
  background: transparent;
  color: var(--ant-color-text-secondary);
  .node-count { color: var(--ant-color-text-disabled); }
}
.node--unknown .node-count { color: var(--ant-color-text-disabled); }
.node--out_of_scope {
  background: transparent;
  color: var(--ant-color-text-secondary);
  .node-count { color: var(--ant-color-text-disabled); }
}

// Recent sync runs and audit activity.
.feeds {
  display: grid;
  align-items: start;
  grid-template-columns: repeat(auto-fit, minmax(360px, 1fr));
  gap: 20px;
}
.feed {
  padding: 16px 20px 8px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 10px;
  background: var(--ant-color-bg-container);
}
.feed-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  margin-bottom: 4px;
}
.feed-more {
  font-size: 13px;
}
.feed-empty {
  margin: 12px 0 16px;
  color: var(--ant-color-text-tertiary);
}
.feed-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.feed-row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 48px;
  padding: 8px 0;

  & + & {
    border-top: 1px solid var(--ant-color-border-secondary);
  }
}
.feed-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  line-height: 1.4;
}
.feed-primary,
.feed-secondary {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.feed-primary {
  color: var(--ant-color-text);
}
.feed-secondary {
  font-size: 12px;
  color: var(--ant-color-text-tertiary);
}
.feed-end {
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  align-items: flex-end;
  line-height: 1.4;
}
.feed-state {
  font-size: 12px;
  color: var(--ant-color-text-secondary);
  white-space: nowrap;
}
.feed-state--failed { color: var(--ant-color-error); }
.feed-time {
  flex-shrink: 0;
  font-size: 12px;
  color: var(--ant-color-text-tertiary);
  white-space: nowrap;
}

// Narrow screens: each chain stacks vertically with vertical connectors.
@media (max-width: 900px) {
  .overview { --map-gap: 20px; }
  .map { padding-inline: 16px; }
  .map-row--head { display: none; }
  .map-row {
    grid-template-columns: minmax(0, 1fr);
    row-gap: var(--map-gap);
  }
  .map-cell:empty { display: none; }
  .map-cell--linked::before {
    top: auto;
    right: auto;
    bottom: 100%;
    left: 27px;
    width: 0;
    height: var(--map-gap);
    border-top: 0;
    border-left: 2px dashed var(--ant-color-border);
  }
  .map-cell--linked.map-cell--live::before {
    border-left-style: solid;
    border-color: var(--ant-color-primary);
  }
  .feeds { grid-template-columns: minmax(0, 1fr); }
}

@media (prefers-reduced-motion: reduce) {
  .node { transition: none; }
}
</style>
