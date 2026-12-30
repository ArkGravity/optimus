<template>
  <a-config-provider :locale="antd" :theme="themeConfig">
    <AppTheme>
      <component :is="layout">
        <router-view />
      </component>
    </AppTheme>
  </a-config-provider>
</template>

<script setup lang="ts">
import { computed, watch, type Component } from 'vue'
import { useRoute } from 'vue-router'
import { useAppStore } from '@/stores/app'
import { useI18n } from '@/hooks/useI18n'
import { antdLocale, applyDayjsLocale } from '@/locales'
import DefaultLayout from '@/layouts/DefaultLayout.vue'
import BlankLayout from '@/layouts/BlankLayout.vue'
import AppTheme from '@/components/AppTheme.vue'
import { appTheme } from '@/theme/brand'

const app = useAppStore()
const route = useRoute()
const { locale } = useI18n()

const antd = computed(() => antdLocale(app.locale))
const themeConfig = computed(() => appTheme(app.resolvedTheme))

const layout = computed<Component>(() =>
  route.meta?.layout === 'blank' ? BlankLayout : DefaultLayout
)

watch(
  () => app.locale,
  l => {
    locale.value = l
    applyDayjsLocale(l)
  },
  { immediate: true }
)
</script>
