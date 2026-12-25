<template>
  <div class="app-sidebar" :class="{ 'app-sidebar--collapsed': collapsed }">
    <div class="brand">
      <img src="/optimus-logo.svg" alt="Optimus" width="28" height="28" />
      <span v-if="!collapsed" class="brand-name">Optimus</span>
      <button
        v-if="!collapsed"
        type="button"
        class="sidebar-toggle"
        :aria-label="$t('common.collapse_sidebar')"
        :title="$t('common.collapse_sidebar')"
        aria-expanded="true"
        @click="$emit('toggle')"
      >
        <MenuFoldOutlined />
      </button>
    </div>
    <a-config-provider :theme="menuTheme">
      <a-menu
        class="sidebar-menu"
        :selected-keys="[currentKey]"
        :open-keys="openKeys"
        mode="inline"
        theme="dark"
        :items="items"
        @click="onClick"
        @open-change="onOpenChange"
      >
        <template #expandIcon="{ isOpen }">
          <DownOutlined v-if="isOpen" class="submenu-chevron" />
          <RightOutlined v-else class="submenu-chevron" />
        </template>
      </a-menu>
    </a-config-provider>
    <div class="sidebar-footer">
      <button
        v-if="collapsed"
        type="button"
        class="sidebar-toggle sidebar-toggle--expand"
        :aria-label="$t('common.expand_sidebar')"
        :title="$t('common.expand_sidebar')"
        aria-expanded="false"
        @click="$emit('toggle')"
      >
        <MenuUnfoldOutlined />
      </button>
      <!-- Opens beside the sidebar, bottom-aligned with the card, sliding in from the left edge. -->
      <a-dropdown
        :trigger="['click']"
        placement="topLeft"
        :align="accountMenuAlign"
        transition-name="account-slide"
        overlay-class-name="account-dropdown"
      >
        <button type="button" class="user-card" :title="userName" :aria-label="$t('common.account_menu')">
          <a-avatar :size="32" :src="auth.user?.avatar_url || undefined" class="user-avatar">
            {{ userInitial }}
          </a-avatar>
          <span v-if="!collapsed" class="user-meta">
            <span class="user-name">{{ userName }}</span>
            <span v-if="auth.user?.email" class="user-email">{{ auth.user.email }}</span>
          </span>
          <SettingOutlined v-if="!collapsed" class="user-settings" />
        </button>
        <template #overlay>
          <a-menu class="account-menu" :selectable="false" @click="onUserMenuClick">
            <a-menu-item key="profile">
              <template #icon><UserOutlined /></template>
              {{ $t('common.profile') }}
            </a-menu-item>
            <a-menu-divider />
            <a-sub-menu key="theme" popup-class-name="account-submenu" :title="$t('common.theme')">
              <template #icon><component :is="themeIcons[app.theme]" /></template>
              <a-menu-item v-for="option in themeOptions" :key="`theme:${option}`">
                <template #icon><component :is="themeIcons[option]" /></template>
                <span class="choice">
                  {{ $t(`common.theme_${option}`) }}
                  <CheckOutlined v-if="app.theme === option" class="choice-check" :aria-label="$t('common.selected')" />
                </span>
              </a-menu-item>
            </a-sub-menu>
            <a-sub-menu key="language" popup-class-name="account-submenu" :title="$t('common.language')">
              <template #icon><TranslationOutlined /></template>
              <a-menu-item v-for="option in localeOptions" :key="`locale:${option.value}`">
                <span class="choice" :lang="option.value">
                  {{ option.label }}
                  <CheckOutlined v-if="app.locale === option.value" class="choice-check" :aria-label="$t('common.selected')" />
                </span>
              </a-menu-item>
            </a-sub-menu>
            <a-menu-divider />
            <a-menu-item key="logout">
              <template #icon><LogoutOutlined /></template>
              {{ $t('common.logout') }}
            </a-menu-item>
          </a-menu>
        </template>
      </a-dropdown>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, h, ref, watch } from 'vue'
import {
  CheckOutlined, DownOutlined, LogoutOutlined, MenuFoldOutlined, MenuUnfoldOutlined, RightOutlined, SettingOutlined,
  TranslationOutlined, UserOutlined,
} from '@ant-design/icons-vue'
import { useRouter } from 'vue-router'
import { useMenuStore } from '@/stores/menu'
import { useAppStore, type ThemePreference } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { dockerPermissions, kubernetesPermissions } from '@/views/containers/sections'
import { useI18n } from '@/hooks/useI18n'
import { menuSectionGroups, sectionGroups } from '@/hooks/useSectionNav'
import { anySectionOpen } from '@/utils/section-access'
import { menuTrail, useActiveMenu } from '@/hooks/useActiveMenu'
import { sidebarMenuTheme } from '@/theme/brand'
import { menuIcon } from './layout/menuIcons'
import { themeIcons } from './layout/themeIcons'
import type { SupportedLocale } from '@/locales'
import type { MeMenuNode } from '@/types/api'
import type { ItemType } from 'ant-design-vue'

defineProps<{ collapsed: boolean }>()
defineEmits<{ toggle: [] }>()
const app = useAppStore()
const auth = useAuthStore()
const menu = useMenuStore()
const router = useRouter()
const { t } = useI18n()
const { currentKey } = useActiveMenu()

// The sidebar is always a dark surface; its menu colors come from a nested
// theme so dropdown menus elsewhere keep regular surface colors.
const menuTheme = computed(() => sidebarMenuTheme(app.resolvedTheme))

function buildItems(nodes: MeMenuNode[], depth = 0): ItemType[] {
  return nodes.flatMap(n => {
    if (n.code === 'containers.kubernetes' && !kubernetesPermissions.some(permission => auth.permissions.includes(permission))) return []
    if (n.code === 'containers.docker' && !dockerPermissions.some(permission => auth.permissions.includes(permission))) return []
    const sectionGroup = menuSectionGroups[n.code]
    if (sectionGroup && !anySectionOpen(sectionGroups[sectionGroup].sections, auth.permissions)) return []
    if (n.component && n.permission_code && !auth.permissions.includes(n.permission_code)) return []
    const icon = depth === 0 ? menuIcon(n.icon) : undefined
    const base = { key: n.code, label: t(n.name), title: t(n.name), ...(icon ? { icon: () => h(icon) } : {}) }
    if (n.children?.length) {
      const children = buildItems(n.children, depth + 1)
      if (!children.length && !n.component) return []
      return [{ ...base, children } as ItemType]
    }
    return [base as ItemType]
  })
}

const items = computed(() => buildItems(menu.tree))

const openKeys = ref<string[]>([])
watch(currentKey, key => {
  const ancestors = (menuTrail(menu.tree, key) ?? []).slice(0, -1).map(node => node.code)
  openKeys.value = [...new Set([...openKeys.value, ...ancestors])]
}, { immediate: true })

const userName = computed(() => auth.user?.display_name || auth.user?.username || 'user')
const userInitial = computed(() => userName.value.charAt(0).toUpperCase())

function onClick({ key }: { key: string }) {
  const node = findNode(menu.tree, key)
  if (node?.path) router.push(node.path)
}

function onOpenChange(keys: (string | number)[]) {
  openKeys.value = keys.map(k => String(k))
}

// Popup bottom-left meets the card's bottom-right, clear of the sidebar edge.
const accountMenuAlign = { points: ['bl', 'br'], offset: [16, 0] }

const themeOptions: ThemePreference[] = ['light', 'dark', 'system']
// Languages are listed by their own names so they stay recognizable either way.
const localeOptions: { value: SupportedLocale; label: string }[] = [
  { value: 'en-US', label: 'English' },
  { value: 'zh-CN', label: '简体中文' },
]

function onUserMenuClick({ key }: { key: string | number }) {
  const [kind, value] = String(key).split(':')
  if (kind === 'theme') app.setTheme(value as ThemePreference)
  if (kind === 'locale') app.setLocale(value as SupportedLocale)
  if (key === 'profile') router.push('/profile')
  if (key === 'logout') {
    auth.reset()
    menu.reset()
    router.push('/login')
  }
}

function findNode(ns: MeMenuNode[], code: string): MeMenuNode | undefined {
  for (const n of ns) {
    if (n.code === code) return n
    const found = n.children ? findNode(n.children, code) : undefined
    if (found) return found
  }
}
</script>

<style scoped lang="scss">
.app-sidebar {
  position: sticky;
  top: 0;
  height: 100vh;
  height: 100dvh;
  background: var(--sidebar-bg);
  color: var(--sidebar-text);
  display: flex;
  flex-direction: column;
}
.brand {
  height: 56px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 12px 0 20px;
}
.app-sidebar--collapsed .brand {
  justify-content: center;
  padding: 0;
}
.brand-name {
  flex: 1;
  font-size: 17px;
  font-weight: 650;
  letter-spacing: 0.02em;
  color: #fff;
}
.sidebar-menu {
  --scrollbar-thumb: rgba(255, 255, 255, 0.22);
  flex: 1;
  min-height: 0;
  padding-block: 4px;
  overflow-y: auto;
  overflow-x: hidden;
  border-inline-end: 0;
  // The sidebar stays dark even when the rest of the app uses light mode.
  color-scheme: dark;
  scrollbar-width: thin;
  scrollbar-color: var(--scrollbar-thumb) transparent;

  &:hover,
  &:focus-within {
    --scrollbar-thumb: rgba(255, 255, 255, 0.42);
  }

  &::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }
  &::-webkit-scrollbar-track,
  &::-webkit-scrollbar-corner {
    background: transparent;
  }
  &::-webkit-scrollbar-thumb {
    background: var(--scrollbar-thumb);
    border-radius: 6px;
  }
}
.sidebar-footer {
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px;
  border-top: 1px solid var(--sidebar-border);
}
.sidebar-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: rgba(255, 255, 255, 0.65);
  font-size: 16px;
  cursor: pointer;

  &:hover {
    background: rgba(255, 255, 255, 0.08);
    color: #fff;
  }
}
.sidebar-toggle--expand {
  width: 100%;
  height: 36px;
}
.user-card {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-width: 0;
  padding: 8px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: inherit;
  text-align: start;
  cursor: pointer;

  &:hover {
    background: rgba(255, 255, 255, 0.06);
  }
}
.app-sidebar--collapsed .user-card {
  justify-content: center;
}
.user-avatar {
  flex-shrink: 0;
  background: var(--ant-color-primary);
  color: #fff;
  font-weight: 600;
}
.user-meta {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  line-height: 1.3;
}
.user-name {
  color: #fff;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-email {
  color: rgba(255, 255, 255, 0.55);
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-settings {
  flex-shrink: 0;
  color: rgba(255, 255, 255, 0.55);
}
.sidebar-toggle,
.user-card {
  &:focus-visible {
    outline: 2px solid var(--ant-color-primary);
    outline-offset: -2px;
  }
}
.submenu-chevron {
  position: absolute;
  right: 16px;
  top: 50%;
  transform: translateY(-50%);
  font-size: 12px;
}
// Long labels may wrap in the expanded sidebar; the collapsed (icon-only)
// sidebar keeps Ant Design's fixed item height.
.app-sidebar:not(.app-sidebar--collapsed) {
  :deep(.ant-menu-title-content) {
    white-space: normal;
    line-height: 1.5;
  }
  :deep(.ant-menu-item),
  :deep(.ant-menu-submenu-title) {
    height: auto;
    min-height: 40px;
    padding-top: 8px;
    padding-bottom: 8px;
  }
}
</style>

<style lang="scss">
// The account menu and its flyouts are teleported to <body>.
.account-menu,
.account-submenu .ant-dropdown-menu,
.account-submenu .ant-menu {
  min-width: 200px;
}
.account-submenu .ant-menu {
  min-width: 160px;
}
.account-menu .choice,
.account-submenu .choice {
  display: inline-flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  width: 100%;
}
.account-submenu .choice-check {
  color: var(--ant-color-primary);
}
.account-slide-enter-start {
  opacity: 0;
  transform: translateX(-12px);
}
.account-slide-enter.account-slide-enter-active,
.account-slide-leave {
  transition: opacity 0.18s ease-out, transform 0.18s ease-out;
}
.account-slide-leave-active {
  opacity: 0;
  transform: translateX(-12px);
}
@media (prefers-reduced-motion: reduce) {
  .account-slide-enter.account-slide-enter-active,
  .account-slide-leave {
    transition: none;
  }
}
</style>
