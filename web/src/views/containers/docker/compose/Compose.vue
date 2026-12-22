<template>
  <div class="compose-page">
    <Apps />
  </div>
</template>

<script setup lang="ts">
import Apps from './Apps.vue'
</script>

<style scoped lang="scss">
.compose-page { display: flex; flex-direction: column; gap: 12px; }
</style>
