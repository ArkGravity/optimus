<template>
  <div class="dashboard">
    <section class="hero" aria-labelledby="dashboard-title">
      <div class="hero-copy">
        <h1 id="dashboard-title" class="hero-title">Optimus</h1>
        <p class="hero-tagline">{{ $t('dashboard.hero.tagline') }}</p>
        <p class="hero-body">{{ $t('dashboard.hero.body') }}</p>
        <div class="hero-actions">
          <a class="hero-button hero-button--solid" :href="DOCS_URL" target="_blank" rel="noopener noreferrer">
            <ReadOutlined /> {{ $t('dashboard.hero.docs') }}
          </a>
          <a class="hero-button" :href="PROJECT_URL" target="_blank" rel="noopener noreferrer">
            <GithubOutlined /> GitHub
          </a>
        </div>
      </div>

      <nav v-if="estate.length" class="estate" :aria-label="$t('dashboard.estate.title')">
        <h2 class="estate-title">{{ $t('dashboard.estate.title') }}</h2>
        <router-link v-for="key in estate" :key="key" class="estate-row" :to="probes[key].route">
          <component :is="estateIcons[key]" class="estate-icon" />
          <span class="estate-label">{{ $t(`dashboard.estate.${key}`) }}</span>
          <span
            class="estate-count"
            :title="counts[key] === null ? $t('dashboard.unavailable') : undefined"
          >{{ formatCount(counts[key]) }}</span>
        </router-link>
      </nav>
    </section>

    <section v-if="groups.length" class="setup" aria-labelledby="setup-title">
      <header class="setup-head">
        <div>
          <h2 id="setup-title" class="setup-title">{{ $t('dashboard.setup.title') }}</h2>
          <p class="setup-desc">{{ $t('dashboard.setup.desc') }}</p>
        </div>
        <span class="setup-progress">
          {{ overall.done === overall.total
            ? $t('dashboard.setup.all_done')
            : $t('dashboard.setup.progress', { done: overall.done, total: overall.total }) }}
        </span>
      </header>
      <div
        class="setup-bar"
        role="progressbar"
        :aria-valuenow="overall.done"
        aria-valuemin="0"
        :aria-valuemax="overall.total"
        :aria-label="$t('dashboard.setup.title')"
      >
        <span class="setup-bar-fill" :style="{ width: `${overall.total ? (overall.done / overall.total) * 100 : 0}%` }" />
      </div>

      <div class="setup-groups">
        <div v-for="group in groups" :key="group.key" class="setup-group">
          <h3 class="group-title">
            <component :is="groupIcons[group.key]" class="group-icon" />
            {{ $t(`dashboard.groups.${group.key}`) }}
          </h3>
          <ol class="steps">
            <li v-for="(key, index) in group.steps" :key="key" class="step" :class="{ 'step--done': isDone(counts, key) }">
              <router-link class="step-link" :to="probes[key].route">
                <span class="step-marker" aria-hidden="true">
                  <CheckOutlined v-if="isDone(counts, key)" />
                  <template v-else>{{ index + 1 }}</template>
                </span>
                <span class="step-text">
                  <span class="step-title">{{ $t(`dashboard.steps.${key}.title`) }}</span>
                  <span class="step-desc">{{ $t(`dashboard.steps.${key}.desc`) }}</span>
                </span>
                <span class="u-visually-hidden">
                  {{ isDone(counts, key) ? $t('dashboard.setup.step_done') : $t('dashboard.setup.step_todo') }}
                </span>
                <RightOutlined v-if="!isDone(counts, key)" class="step-go" />
              </router-link>
            </li>
          </ol>
        </div>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, inject, onMounted, ref, type Component } from 'vue'
import {
  AppstoreOutlined, CheckOutlined, CloudServerOutlined, ClusterOutlined, ContainerOutlined,
  DeploymentUnitOutlined, GithubOutlined, ReadOutlined, RightOutlined,
} from '@ant-design/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { DOCS_URL, PROJECT_URL } from '@/theme/brand'
import {
  checklistGroups, estateKeys, isDone, loadCounts, probes, progress, visibleProbes,
  type Counts, type DashboardApis, type ProbeKey,
} from './checklist'

const auth = useAuthStore()
const apis: DashboardApis = {
  cloudKeyApi: inject('cloudKeyApi')!,
  kubeconfigApi: inject('kubeconfigApi')!,
  sshKeyApi: inject('sshKeyApi')!,
  assetsAccountApi: inject('assetsAccountApi')!,
  assetsSyncApi: inject('assetsSyncApi')!,
  clusterApi: inject('clusterApi')!,
  dockerHostApi: inject('dockerHostApi')!,
  appsApplicationApi: inject('appsApplicationApi')!,
}

const counts = ref<Counts>({})

// Steps and estate rows the current user may read; others are hidden.
const groups = computed(() => checklistGroups
  .map(group => ({ key: group.key, steps: visibleProbes(group.steps, auth.permissions) }))
  .filter(group => group.steps.length))
const estate = computed(() => visibleProbes(estateKeys, auth.permissions))
const overall = computed(() => progress(groups.value.flatMap(group => group.steps), counts.value))

const estateIcons: Partial<Record<ProbeKey, Component>> = {
  cloud_account: CloudServerOutlined,
  cluster: ClusterOutlined,
  docker_host: ContainerOutlined,
  application: AppstoreOutlined,
}
const groupIcons: Record<string, Component> = {
  inventory: CloudServerOutlined,
  kubernetes: DeploymentUnitOutlined,
  docker: ContainerOutlined,
}

function formatCount(value: number | null | undefined): string {
  return typeof value === 'number' ? value.toLocaleString() : '–'
}

onMounted(async () => {
  const keys = [...new Set([...groups.value.flatMap(group => group.steps), ...estate.value])]
  counts.value = await loadCounts(keys, apis)
})
</script>

<style scoped lang="scss">
.dashboard {
  display: flex;
  flex-direction: column;
  gap: 20px;
  max-width: 1280px;
  margin: 0 auto;
  padding: 24px;
}

// Brand surface: forest ink deepening into jade, identical in both themes.
.hero {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(260px, 340px);
  gap: 32px;
  align-items: center;
  padding: 40px 44px;
  overflow: hidden;
  border-radius: 14px;
  color: #fff;
  background:
    radial-gradient(circle at 1px 1px, rgba(255, 255, 255, 0.07) 1px, transparent 0) 0 0 / 18px 18px,
    linear-gradient(125deg, #0f241d 0%, #0b4a38 48%, #0b8763 100%);
}
.hero-title {
  margin: 0;
  color: #fff;
  font-size: 40px;
  font-weight: 700;
  line-height: 1.1;
  letter-spacing: -0.01em;
}
.hero-tagline {
  margin: 8px 0 0;
  color: #c9f2df;
  font-size: 22px;
  font-weight: 600;
  line-height: 1.3;
}
.hero-body {
  max-width: 60ch;
  margin: 16px 0 0;
  color: rgba(255, 255, 255, 0.78);
  font-size: 15px;
  line-height: 1.65;
}
.hero-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 28px;
}
.hero-button {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: 40px;
  padding: 0 18px;
  border: 1px solid rgba(255, 255, 255, 0.28);
  border-radius: 8px;
  color: #fff;
  font-weight: 600;

  &:hover {
    background: rgba(255, 255, 255, 0.1);
    color: #fff;
  }
}
.hero-button--solid {
  border-color: #fff;
  background: #fff;
  color: #0b4a38;

  &:hover {
    background: #e7f8f0;
    color: #0b4a38;
  }
}
.hero-button,
.estate-row,
.step-link {
  &:focus-visible {
    outline: 2px solid #7be0b6;
    outline-offset: 2px;
  }
}

.estate {
  display: flex;
  flex-direction: column;
  padding: 16px;
  border: 1px solid rgba(255, 255, 255, 0.14);
  border-radius: 12px;
  background: rgba(4, 20, 15, 0.38);
  backdrop-filter: blur(4px);
}
.estate-title {
  margin: 0 8px 8px;
  color: rgba(255, 255, 255, 0.6);
  font-size: 13px;
  font-weight: 500;
}
.estate-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 8px;
  border-radius: 8px;
  color: #fff;

  &:hover {
    background: rgba(255, 255, 255, 0.08);
    color: #fff;
  }
  & + & {
    border-top: 1px solid rgba(255, 255, 255, 0.08);
  }
}
.estate-icon {
  color: #7be0b6;
  font-size: 16px;
}
.estate-label {
  flex: 1;
}
.estate-count {
  font-size: 20px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
}

.setup {
  padding: 24px 28px 28px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 14px;
  background: var(--ant-color-bg-container);
}
.setup-head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  justify-content: space-between;
  gap: 8px 24px;
}
.setup-title {
  margin: 0;
  font-size: 20px;
  font-weight: 650;
}
.setup-desc {
  margin: 4px 0 0;
  color: var(--ant-color-text-secondary);
}
.setup-progress {
  color: var(--ant-color-primary-text);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.setup-bar {
  height: 4px;
  margin: 16px 0 24px;
  overflow: hidden;
  border-radius: 2px;
  background: var(--ant-color-fill-tertiary);
}
.setup-bar-fill {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--ant-color-primary);
  transition: width 0.4s ease;
}
.setup-groups {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 16px;
}
.setup-group {
  padding: 18px 16px 12px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 10px;
}
.group-title {
  display: flex;
  align-items: center;
  gap: 10px;
  margin: 0 8px 12px;
  font-size: 15px;
  font-weight: 600;
}
.group-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 7px;
  background: var(--ant-color-primary-bg);
  color: var(--ant-color-primary-text);
}
.steps {
  margin: 0;
  padding: 0;
  list-style: none;
}
.step {
  position: relative;

  // Connector between consecutive markers.
  &:not(:last-child)::after {
    content: '';
    position: absolute;
    top: 38px;
    bottom: -6px;
    left: 19px;
    width: 1px;
    background: var(--ant-color-border-secondary);
  }
}
.step-link {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 10px 8px;
  border-radius: 8px;
  color: inherit;

  &:hover {
    background: var(--ant-color-fill-quaternary);
    color: inherit;

    .step-go {
      color: var(--ant-color-primary);
    }
  }
}
.step-marker {
  position: relative;
  z-index: 1;
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  margin-top: 1px;
  border: 1px solid var(--ant-color-border);
  border-radius: 50%;
  background: var(--ant-color-bg-container);
  color: var(--ant-color-text-secondary);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.step--done .step-marker {
  border-color: var(--ant-color-primary);
  background: var(--ant-color-primary);
  color: #fff;
}
.step-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.step-title {
  font-weight: 600;
}
.step--done .step-title {
  color: var(--ant-color-text-tertiary);
}
.step-desc {
  color: var(--ant-color-text-secondary);
  font-size: 13px;
  line-height: 1.5;
}
.step-go {
  align-self: center;
  color: var(--ant-color-text-tertiary);
  font-size: 12px;
}

@media (max-width: 900px) {
  .dashboard {
    padding: 16px;
  }
  .hero {
    grid-template-columns: 1fr;
    padding: 28px 24px;
  }
  .hero-title {
    font-size: 32px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .setup-bar-fill {
    transition: none;
  }
}
</style>
