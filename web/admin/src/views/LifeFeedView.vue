<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
const feeds=ref<any[]>([]),config=ref<any>({}),error=ref(''),busy=ref(false)
const states:Record<string,{label:string;theme:'default'|'primary'|'success'|'warning'|'danger'}>={pending:{label:'待总结',theme:'default'},summarizing:{label:'总结中',theme:'primary'},ready:{label:'已就绪',theme:'success'},discarded:{label:'已丢弃',theme:'warning'},failed:{label:'失败',theme:'danger'}}
let timer:ReturnType<typeof setTimeout>|undefined,disposed=false
async function load(settings=true){try{const v=await api('/api/admin/life-feeds');if(disposed)return;feeds.value=v.feeds;if(settings)config.value=v.config;error.value=''}catch(e:any){error.value=e.message}}
async function save(){busy.value=true;try{await api('/api/admin/life-feeds/config',{method:'PUT',body:JSON.stringify(config.value)});MessagePlugin.success('配置已保存')}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
function follow(left=5){if(timer)clearTimeout(timer);timer=setTimeout(async()=>{if(disposed)return;await load(false);if(left>1)follow(left-1)},2000)}
async function summarize(){busy.value=true;try{await post('/api/admin/life-feeds/summarize-now',{});MessagePlugin.success('已唤醒见闻总结');await load(false);follow()}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
async function action(id:number,kind:string){busy.value=true;try{await post('/api/admin/life-feeds/'+id+'/'+kind,{});await load(false);if(kind==='retry')follow();MessagePlugin.success(kind==='retry'?'已唤醒重新总结':'操作已完成')}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
onMounted(()=>load())
onBeforeUnmount(()=>{disposed=true;if(timer)clearTimeout(timer)})
</script>
<template>
  <div class="page-heading"><div><p class="kicker">把见闻变成自己的感受</p><h1>星奈见闻</h1><p>插件采集和自主上网带回的片段，在这里慢慢消化。</p></div><div class="toolbar"><t-button variant="outline" @click="load()">刷新</t-button><t-button :loading="busy" @click="summarize">立即总结一次</t-button></div></div>
  <t-alert v-if="error" theme="error" :message="error" class="notice-alert" />
  <section class="card"><div class="section-head"><div><h2>见闻配置</h2><p class="muted">有长期价值的感受会进入星奈自身记忆；知识库仍由你手动精选。</p></div><t-switch v-model="config.enabled" :label="['收集中','已暂停']" /></div>
    <form @submit.prevent="save"><div class="form-grid"><label>记忆晋升分数<input v-model.number="config.promote_threshold" type="number" min="1" max="10" required /></label><label>每小时总结上限<input v-model.number="config.hourly_summary_limit" type="number" min="1" required /></label><label>原文保留天数<input v-model.number="config.raw_retention_days" type="number" min="1" required /></label></div><div class="toolbar form-actions"><t-button type="submit" :loading="busy">保存配置</t-button><small class="muted">修改后保存即可生效</small></div></form>
  </section>
  <section v-if="!feeds.length" class="card empty"><span>✦</span><h2>还没有带回来的见闻</h2><p class="muted">授权插件上报素材，或到「定时与日程」点一次立即上网。</p></section>
  <section v-for="f in feeds" :key="f.id" class="card feed-card">
    <div class="feed-heading"><div><div class="feed-meta"><t-tag :theme="states[f.state]?.theme || 'default'" variant="light">{{states[f.state]?.label || f.state}}</t-tag><t-tag variant="outline">{{f.plugin_id || (f.origin==='surf'?'自主上网':'外部插件')}}</t-tag><small class="muted">#{{f.id}}</small></div><h2>{{f.title || '一条新的见闻'}}</h2></div><div class="interest"><strong>{{f.interest_score ?? '—'}}</strong><small>兴趣分</small></div></div>
    <div v-if="f.tags?.length" class="tags"><span v-for="tag in f.tags" :key="tag" class="pill">{{tag}}</span></div>
    <div v-if="f.summary || f.impression" class="reading-grid"><div><p class="section-label">看到了什么</p><p>{{f.summary || '等待总结'}}</p></div><div class="impression"><p class="section-label">星奈的感受</p><p>{{f.impression || '还没来得及想一想'}}</p></div></div>
    <p v-else class="muted">等待后台结合人设消化这份素材。</p>
    <div class="feed-footer"><details><summary>素材与处理详情</summary><a v-if="f.url" :href="f.url" target="_blank" rel="noopener">打开来源</a><pre>{{f.text}}</pre><pre>{{JSON.stringify(f.meta,null,2)}}</pre><p class="muted">尝试 {{f.attempts}} 次 · {{f.promoted_memory_id?'已沉淀为记忆 #'+f.promoted_memory_id:'尚未晋升长期记忆'}}</p></details><div class="toolbar"><t-button size="small" variant="text" :disabled="busy || f.state==='summarizing'" @click="action(f.id,'retry')">重新总结</t-button><t-button size="small" variant="text" theme="danger" :disabled="busy || f.state==='summarizing'" @click="action(f.id,'discard')">丢弃</t-button><t-button size="small" variant="outline" :disabled="busy || !f.summary || !!f.promoted_library_at" @click="action(f.id,'promote')">{{f.promoted_library_at?'已加入知识库':'精选到知识库'}}</t-button></div></div>
  </section>
</template>
<style scoped>
.kicker{font-size:11px;color:var(--muted);letter-spacing:2px;margin-bottom:8px}.section-head,.feed-heading,.feed-footer{display:flex;justify-content:space-between;align-items:flex-start;gap:20px}.section-head h2{margin-bottom:6px}.form-actions{margin-top:20px}.notice-alert{margin-bottom:20px}.feed-meta{display:flex;gap:8px;align-items:center;margin-bottom:14px}.feed-heading h2{font-size:20px;line-height:1.5}.interest{display:flex;flex-direction:column;align-items:center;min-width:60px;color:var(--muted);background:var(--soft);padding:8px 14px;border-radius:12px}.interest strong{font-size:25px;color:var(--primary);line-height:1.3}.tags{display:flex;flex-wrap:wrap;gap:6px;margin-bottom:20px}.reading-grid{display:grid;grid-template-columns:1fr 1fr;gap:28px;margin:18px 0 24px}.section-label{font-size:11px;color:var(--muted);letter-spacing:1px;margin-bottom:8px}.reading-grid p:last-child{margin-bottom:0;line-height:1.9}.impression{border-left:2px solid var(--border);padding-left:24px}.feed-footer{border-top:1px solid var(--border);padding-top:18px;align-items:center}.feed-footer details{min-width:0;flex:1}.feed-footer .toolbar{flex-shrink:0}.empty{text-align:center;padding:48px}.empty>span{font-size:32px;color:var(--primary)}summary{cursor:pointer;color:var(--muted)}pre{max-width:650px}@media(max-width:760px){.reading-grid{grid-template-columns:1fr;gap:20px}.impression{padding-left:16px}.feed-footer{align-items:flex-start;flex-direction:column}.page-heading{flex-wrap:wrap}}
</style>
