<template>
  <div ref="root" class="app-header" :class="{ 'is-compact': compaction.compactTools }">
    <!-- In the asset workspaces a single readable section needs no switcher
         and the page name stands in; Kubernetes and Docker keep one tab. -->
    <nav v-if="group && available.length > minTabs" ref="tabsNav" class="section-tabs" :aria-label="t(group.label)">
      <router-link
        v-for="section in available"
        :key="section.key"
        :to="`${group.base}/${section.key}`"
        class="section-tab"
        :class="{ 'is-active': active === section.key }"
        :aria-current="active === section.key ? 'page' : undefined"
      >
        {{ t(section.label) }}
      </router-link>
    </nav>
    <div v-else-if="title" class="page-title">{{ title }}</div>
    <div v-else />
    <div class="header-tools">
      <div v-permission="'assets:resource:read'" class="header-search" role="search" data-testid="header-search">
        <button
          v-if="narrow && !searchOpen"
          type="button"
          class="header-link"
          data-testid="header-search-toggle"
          :aria-label="t('assets.search.header_open')"
          :title="t('assets.search.header_open')"
          @click="openSearch"
        >
          <SearchOutlined />
        </button>
        <label v-else class="header-search-box">
          <SearchOutlined class="header-search-icon" />
          <input
            ref="searchInput"
            v-model="searchText"
            type="search"
            data-testid="header-search-input"
            :placeholder="t('assets.search.header_placeholder')"
            :aria-label="t('assets.search.header_placeholder')"
            @keydown.enter="onSearchEnter"
            @keydown.esc="closeSearch"
            @blur="onSearchBlur"
          >
        </label>
      </div>
      <span v-if="version" class="version" :title="$t('common.version')">{{ version }}</span>
      <a class="header-link" :href="DOCS_URL" target="_blank" rel="noopener noreferrer" :title="$t('common.docs')">
        <ReadOutlined />
        <span class="header-link-text">{{ $t('common.docs') }}</span>
      </a>
      <a
        class="header-link"
        :href="ISSUES_URL"
        target="_blank"
        rel="noopener noreferrer"
        :title="$t('common.report_issue')"
      >
        <GithubOutlined />
        <span class="header-link-text">{{ $t('common.submit_issue') }}</span>
      </a>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { GithubOutlined, ReadOutlined, SearchOutlined } from '@ant-design/icons-vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from '@/hooks/useI18n'
import { useActiveMenu } from '@/hooks/useActiveMenu'
import { useSectionNav } from '@/hooks/useSectionNav'
import { useAppVersion } from '@/hooks/useAppVersion'
import { DOCS_URL, ISSUES_URL } from '@/theme/brand'
import { headerCompaction, revealDelta } from './header-layout'

const { t, locale } = useI18n()
const route = useRoute()
const { trail } = useActiveMenu()
const version = useAppVersion()
const { group, available, active } = useSectionNav()
const minTabs = computed(() => group.value?.key === 'inventory' || group.value?.key === 'sync' ? 1 : 0)
const tabsNav = ref<HTMLElement>()
const router = useRouter()

// Asset search box: Enter opens the inventory search section with the
// trimmed query. Below 768 px it collapses to an icon that expands it.
const NARROW_WIDTH = 768
const searchText = ref('')
const searchOpen = ref(false)
const searchInput = ref<HTMLInputElement>()
const narrowWindow = ref(window.innerWidth < NARROW_WIDTH)
function onResize() { narrowWindow.value = window.innerWidth < NARROW_WIDTH }
window.addEventListener('resize', onResize)
onBeforeUnmount(() => window.removeEventListener('resize', onResize))

// The header's own content width (the sidebar takes the rest) decides how
// far the tools give way, so at least the active section tab stays usable.
const root = ref<HTMLElement>()
const headerWidth = ref<number>()
let observer: ResizeObserver | undefined
onMounted(() => {
  if (typeof ResizeObserver === 'undefined' || !root.value) return
  observer = new ResizeObserver(entries => { headerWidth.value = entries[0]?.contentRect.width })
  observer.observe(root.value)
})
onBeforeUnmount(() => observer?.disconnect())
const compaction = computed(() => headerCompaction(headerWidth.value))
const narrow = computed(() => narrowWindow.value || compaction.value.collapseSearch)

async function openSearch() {
  searchOpen.value = true
  await nextTick()
  searchInput.value?.focus()
}
function closeSearch() {
  searchOpen.value = false
  searchInput.value?.blur()
}
function onSearchBlur() {
  if (!searchText.value.trim()) searchOpen.value = false
}
// Enter that confirms an IME candidate (zh-CN pinyin and the like) belongs
// to the composition, not to the search; keyCode 229 covers older engines.
function onSearchEnter(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  event.preventDefault()
  submitSearch()
}
function submitSearch() {
  const q = searchText.value.trim()
  if (!q) return
  void router.push({ path: '/assets/inventory/search', query: { q } })
}

// On narrow screens the tab row scrolls with a hidden scrollbar, so the
// active tab must stay in view whenever the layout changes: the strip's own
// width (sidebar, window, tools), the labels (language) or the tools
// (compaction, search expansion), and on every section change. The check
// runs once per frame after layout settles and moves only the strip, by the
// minimum delta; manual scrolling triggers nothing, so it is never undone.
let revealFrame: number | undefined
function revealActive() {
  revealFrame = undefined
  const nav = tabsNav.value
  const link = nav?.querySelector<HTMLElement>('.is-active')
  if (!nav || !link) return
  const delta = revealDelta(nav.getBoundingClientRect(), link.getBoundingClientRect())
  if (delta !== 0) nav.scrollLeft += delta
}
function scheduleReveal() {
  if (revealFrame !== undefined) return
  revealFrame = requestAnimationFrame(revealActive)
}
let stripObserver: ResizeObserver | undefined
watch(tabsNav, nav => {
  stripObserver?.disconnect()
  stripObserver = undefined
  if (nav && typeof ResizeObserver !== 'undefined') {
    stripObserver = new ResizeObserver(scheduleReveal)
    stripObserver.observe(nav)
  }
})
watch([active, tabsNav, locale, available, compaction, narrow, searchOpen], async () => {
  await nextTick()
  scheduleReveal()
}, { immediate: true, deep: true })
onBeforeUnmount(() => {
  stripObserver?.disconnect()
  if (revealFrame !== undefined) cancelAnimationFrame(revealFrame)
})

// Pages without sections show their menu entry's name; detail pages resolve
// to the closest menu entry, and pages outside the menu use known titles.
const title = computed(() => {
  const current = trail.value[trail.value.length - 1]
  if (current) return t(current.name)
  if (route.path === '/profile') return t('common.profile')
  return ''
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
.page-title {
  min-width: 0;
  overflow: hidden;
  color: var(--ant-color-text);
  font-size: 15px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}
// Underlined tabs fill the header height; the active underline sits on the
// header's bottom border. Narrow screens scroll the row horizontally.
.section-tabs {
  display: flex;
  align-self: stretch;
  min-width: 0;
  margin-bottom: -1px;
  overflow-x: auto;
  scrollbar-width: none;

  &::-webkit-scrollbar {
    display: none;
  }
}
.section-tab {
  position: relative;
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  padding: 0 14px;
  color: var(--ant-color-text-secondary);
  font-size: 14px;
  white-space: nowrap;
  transition: color 0.2s;

  &::after {
    content: '';
    position: absolute;
    inset-inline: 14px;
    bottom: 0;
    height: 2px;
    border-radius: 2px 2px 0 0;
    background: transparent;
    transition: background-color 0.2s;
  }
  &:hover {
    color: var(--ant-color-text);
  }
  &.is-active {
    color: var(--ant-color-primary);
    font-weight: 600;

    &::after {
      background: var(--ant-color-primary);
    }
  }
  &:focus-visible {
    outline: 2px solid var(--ant-color-primary);
    outline-offset: -4px;
    border-radius: 6px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .section-tab,
  .section-tab::after {
    transition: none;
  }
}
.header-tools {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  gap: 4px;
}
.header-search {
  display: inline-flex;
  align-items: center;
  margin-inline-end: 4px;
}
.header-search-box {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  width: 220px;
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--ant-color-border);
  border-radius: 6px;
  background: var(--ant-color-bg-container);
  cursor: text;
  transition: border-color 0.2s;

  &:hover,
  &:focus-within {
    border-color: var(--ant-color-primary);
  }
  input {
    flex: 1;
    min-width: 0;
    padding: 0;
    border: 0;
    outline: none;
    background: transparent;
    color: var(--ant-color-text);
    font-size: 14px;

    &::placeholder {
      color: var(--ant-color-text-placeholder);
    }
  }
}
.header-search-icon {
  color: var(--ant-color-text-tertiary);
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

.is-compact {
  .header-link-text,
  .version {
    display: none;
  }
}
@media (max-width: 768px) {
  .header-link-text,
  .version {
    display: none;
  }
  .header-search-box {
    width: 160px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .header-search-box {
    transition: none;
  }
}
</style>
