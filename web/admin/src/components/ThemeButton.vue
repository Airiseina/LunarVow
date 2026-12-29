<script setup lang="ts">
import { Moon, Sun } from 'lucide-vue-next'
import { dark } from '../theme'
</script>
<template>
  <button type="button" class="icon-button" :aria-label="dark ? '切换浅色' : '切换深色'" @click="dark = !dark">
    <Sun v-if="dark" :size="18" /><Moon v-else :size="18" />
  </button>
</template>
