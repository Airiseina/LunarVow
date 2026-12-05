<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
const feeds=ref<any[]>([]),config=ref<any>({}),error=ref(''),busy=ref(false)
async function load(){try{const v=await api('/api/admin/life-feeds');feeds.value=v.feeds;config.value=v.config;error.value=''}catch(e:any){error.value=e.message}}
async function save(){try{await api('/api/admin/life-feeds/config',{method:'PUT',body:JSON.stringify(config.value)});MessagePlugin.success('配置已保存')}catch(e:any){MessagePlugin.error(e.message)}}
async function action(id:number,kind:string){busy.value=true;try{await post(`/api/admin/life-feeds/${id}/${kind}`,{});await load();MessagePlugin.success('操作已完成')}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
onMounted(load)
</script>
<template><div class="page-heading"><div><h1>星奈见闻</h1><p>插件采集公开素材，云端结合人设消化为感受和记忆。</p></div><t-button variant="outline" @click="load">刷新</t-button></div><p v-if="error" class="error">{{ error }}</p>
<section class="card"><h2>见闻配置</h2><form class="toolbar" @submit.prevent="save"><label><input v-model="config.enabled" type="checkbox" />启用见闻</label><label>记忆晋升分数<input v-model.number="config.promote_threshold" type="number" min="1" max="10" required /></label><label>每小时总结上限<input v-model.number="config.hourly_summary_limit" type="number" min="1" required /></label><label>原文保留天数<input v-model.number="config.raw_retention_days" type="number" min="1" required /></label><t-button type="submit">保存</t-button></form></section>
<section v-if="!feeds.length" class="card muted">暂无见闻，授权插件 life_feed 后即可上报。</section>
<section v-for="f in feeds" :key="f.id" class="card"><h2>{{ f.title || '未命名见闻' }}</h2><p>{{ f.state }} · {{ f.plugin_id || f.origin }} · 兴趣 {{ f.interest_score ?? '待总结' }} · {{ f.tags?.join('、') }}</p><p>{{ f.summary }}</p><p>{{ f.impression }}</p><details><summary>查看详情</summary><a v-if="f.url" :href="f.url" target="_blank" rel="noopener">来源链接</a><pre>{{ f.text }}</pre><pre>{{ JSON.stringify(f.meta,null,2) }}</pre><p>尝试 {{ f.attempts }} 次 · 记忆 #{{ f.promoted_memory_id || '未晋升' }}</p></details><div class="toolbar"><t-button :disabled="busy || f.state==='summarizing'" @click="action(f.id,'retry')">重新总结</t-button><t-button :disabled="busy || f.state==='summarizing'" variant="outline" @click="action(f.id,'discard')">丢弃</t-button><t-button :disabled="busy || !f.summary || !!f.promoted_library_at" variant="outline" @click="action(f.id,'promote')">{{ f.promoted_library_at ? '已晋升知识库' : '晋升到知识库' }}</t-button></div></section></template>
<style scoped>pre{white-space:pre-wrap;overflow-wrap:anywhere}label{display:flex;gap:8px;align-items:center}</style>
