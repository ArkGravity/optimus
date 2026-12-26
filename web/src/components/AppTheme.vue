<template>
  <slot />
</template>

<script setup lang="ts">
import { watchEffect } from 'vue'
import { theme } from 'ant-design-vue'
import { useAppStore } from '@/stores/app'

const { token } = theme.useToken()
const app = useAppStore()

// Bridge Ant Design's computed tokens to custom styles and teleported content.
watchEffect(() => {
  const root = document.documentElement
  // Every `--ant-*` variable used by a component or stylesheet must be listed
  // here; AppTheme.test.ts checks the sources against this map.
  const tokens = {
    'color-bg-layout': token.value.colorBgLayout,
    'color-bg-container': token.value.colorBgContainer,
    'color-border': token.value.colorBorder,
    'color-border-secondary': token.value.colorBorderSecondary,
    'color-fill-tertiary': token.value.colorFillTertiary,
    'color-fill-quaternary': token.value.colorFillQuaternary,
    'color-text': token.value.colorText,
    'color-text-secondary': token.value.colorTextSecondary,
    'color-text-tertiary': token.value.colorTextTertiary,
    'color-text-quaternary': token.value.colorTextQuaternary,
    'color-text-disabled': token.value.colorTextDisabled,
    'color-text-placeholder': token.value.colorTextPlaceholder,
    'color-text-light-solid': token.value.colorTextLightSolid,
    'color-error': token.value.colorError,
    'color-primary': token.value.colorPrimary,
    'color-primary-bg': token.value.colorPrimaryBg,
    'color-primary-text': token.value.colorPrimaryText,
    'color-success': token.value.colorSuccess,
    'color-warning': token.value.colorWarning,
    'border-radius': `${token.value.borderRadius}px`
  }
  for (const [name, value] of Object.entries(tokens)) {
    root.style.setProperty(`--ant-${name}`, value)
  }
  root.style.colorScheme = app.resolvedTheme
  root.lang = app.locale
})
</script>

<style lang="scss">
body {
  background: var(--ant-color-bg-layout);
  color: var(--ant-color-text);
}
</style>
