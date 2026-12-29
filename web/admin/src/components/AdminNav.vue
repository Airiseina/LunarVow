<script setup lang="ts">
import { computed, ref } from 'vue'
import { Search } from 'lucide-vue-next'
import { navigation } from '../navigation'

const props = defineProps<{ collapsed?: boolean }>()
defineEmits<{ select: [] }>()
const query = ref('')
const groups = computed(() => navigation(props.collapsed ? '' : query.value))
</script>

<template>
  <div class="admin-nav" :class="{ compact: collapsed }">
    <RouterLink to="/dashboard" class="brand" aria-label="LunarVow 运行概览" @click="$emit('select')">
      <span class="brand-mark">L</span>
      <span v-if="!collapsed">LunarVow<small>好友的日常</small></span>
    </RouterLink>
    <label v-if="!collapsed" class="nav-filter">
      <Search :size="15" />
      <input v-model="query" type="search" placeholder="搜索页面" aria-label="按标题或路径搜索页面" />
    </label>
    <nav aria-label="管理导航">
      <section v-for="group in groups" :key="group.label" :aria-label="group.label">
        <h2 v-if="!collapsed" class="nav-label">{{ group.label }}</h2>
        <RouterLink v-for="link in group.links" :key="link.name" :to="link.path"
          :title="link.title" :aria-label="link.title" @click="$emit('select')">
          <component :is="link.icon" :size="17" aria-hidden="true" />
          <span v-if="!collapsed">{{ link.title }}</span>
        </RouterLink>
      </section>
      <p v-if="!groups.length" class="empty">没有匹配的页面</p>
    </nav>
  </div>
</template>
