<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { ArrowRight, MoonStar } from 'lucide-vue-next'
import ThemeButton from '../components/ThemeButton.vue'
import { useSession } from '../session'
const username = ref('admin'), password = ref(''), error = ref(''), busy = ref(false)
const router = useRouter(), session = useSession()
async function submit() { busy.value = true; error.value = ''; try { await session.login(username.value, password.value); password.value = ''; router.replace('/dashboard') } catch (e: any) { error.value = e.message } finally { busy.value = false } }
</script>
<template><div class="login-page"><ThemeButton class="login-theme" /><div class="login-decoration"><MoonStar :size="40" /><h1>熟悉的日常，<br>从这里开始。</h1><p>LunarVow · 你的 QQ 数字好友</p><div class="orbit"></div></div><form class="login-card" @submit.prevent="submit"><div class="brand-mark">L</div><p class="eyebrow">WELCOME BACK</p><h2>登录管理空间</h2><p class="muted">查看聊天、记忆与生活的运行状态。</p><label>用户名<t-input v-model="username" autocomplete="username" placeholder="管理员用户名" /></label><label>密码<t-input v-model="password" type="password" autocomplete="current-password" placeholder="输入管理密码" /></label><p v-if="error" role="alert" class="error">{{ error }}</p><t-button type="submit" block :loading="busy">进入面板 <ArrowRight :size="16" /></t-button><small class="muted">仅供管理员使用</small></form></div></template>
