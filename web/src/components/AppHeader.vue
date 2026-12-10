<template>
  <div class="app-header">
    <nav class="trail" :aria-label="$t('common.breadcrumb')">
      <template v-for="(item, index) in crumbs" :key="item">
        <span v-if="index > 0" class="trail-sep" aria-hidden="true">/</span>
        <span :class="index === crumbs.length - 1 ? 'trail-current' : 'trail-parent'">{{ item }}</span>
      </template>
    </nav>
    <div class="header-tools">
      <span v-if="version" class="version" :title="$t('common.version')">{{ version }}</span>
      <a class="header-link" :href="DOCS_URL" target="_blank" rel="noopener noreferrer">
        <ReadOutlined />
        <span class="header-link-text">{{ $t('common.docs') }}</span>
      </a>
      <a class="header-link" :href="PROJECT_URL" target="_blank" rel="noopener noreferrer">
        <GithubOutlined />
        <span class="header-link-text">GitHub</span>
      </a>
      <span class="tools-divider" aria-hidden="true" />
      <LangSwitch />
      <ThemeToggle />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { GithubOutlined, ReadOutlined } from '@ant-design/icons-vue'
import { useRoute } from 'vue-router'
import { useI18n } from '@/hooks/useI18n'
import { useActiveMenu } from '@/hooks/useActiveMenu'
import { useAppVersion } from '@/hooks/useAppVersion'
import { DOCS_URL, PROJECT_URL } from '@/theme/brand'
import LangSwitch from './LangSwitch.vue'
import ThemeToggle from './ThemeToggle.vue'

const { t } = useI18n()
const route = useRoute()
const { trail } = useActiveMenu()
const version = useAppVersion()

// Menu group and page names; pages outside the menu fall back to known titles.
const crumbs = computed(() => {
  if (trail.value.length) return trail.value.map(node => t(node.name))
  if (route.path === '/profile') return [t('common.profile')]
  return []
})
</script>

<style scoped lang="scss">
.app-header {
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}
.trail {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  font-size: 15px;
}
.trail-parent {
  color: var(--ant-color-text-tertiary);
  overflow: hidden;
  text-overflow: ellipsis;
}
.trail-sep {
  color: var(--ant-color-text-disabled);
}
.trail-current {
  color: var(--ant-color-text);
  font-weight: 600;
}
.header-tools {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  gap: 4px;
}
.version {
  margin-inline-end: 8px;
  padding: 1px 8px;
  border: 1px solid var(--ant-color-border-secondary);
  border-radius: 10px;
  color: var(--ant-color-text-secondary);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.header-link {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 10px;
  border-radius: 6px;
  color: var(--ant-color-text-secondary);

  &:hover {
    background: var(--ant-color-fill-tertiary);
    color: var(--ant-color-text);
  }
  &:focus-visible {
    outline: 2px solid var(--ant-color-primary);
    outline-offset: 1px;
  }
}
.tools-divider {
  width: 1px;
  height: 16px;
  margin: 0 6px;
  background: var(--ant-color-border-secondary);
}

@media (max-width: 768px) {
  .header-link-text,
  .version,
  .trail-parent,
  .trail-sep {
    display: none;
  }
}
</style>
