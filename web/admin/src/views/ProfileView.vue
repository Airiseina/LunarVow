<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
const config=ref<Record<string,any>>({}),breakers=ref<any[]>([]),actions=ref<any[]>([]),error=ref(''),busy=ref(false),loaded=ref(false)
const testAction=ref('get_qzone_feeds'),params=ref(''),asset=ref('')
const features=[['avatar_enabled','更换头像'],['longnick_enabled','更新个签'],['online_enabled','自定义在线状态'],['qq_profile_enabled','修改个人资料'],['qzone_profile_enabled','修改空间资料'],['post_enabled','发表说说'],['browse_enabled','逛好友空间'],['like_enabled','点赞'],['comment_enabled','评论']] as const
const limits=[['avatar_hours','头像间隔（小时）',168,8760],['longnick_hours','个签间隔（小时）',72,8760],['online_hours','在线状态间隔（小时）',6,8760],['qq_profile_hours','个人资料间隔（小时）',72,8760],['qzone_profile_hours','空间资料间隔（小时）',336,8760],['post_daily_limit','每日说说上限',1,1],['like_daily_limit','每日点赞上限',1,15],['comment_daily_limit','每日评论上限',1,5],['delay_min_minutes','互动最短延迟（分钟）',5,40],['delay_max_minutes','互动最长延迟（分钟）',5,40],['active_start_hour','开始小时（北京）',0,23],['active_end_hour','结束小时（北京）',0,24]] as const
const nativeActions=[['set_qq_avatar','更换头像'],['set_self_longnick','更新个签'],['set_qq_profile','修改个人资料'],['set_diy_online_status','在线状态'],['set_qzone_profile','空间资料'],['send_qzone_msg','发表说说'],['get_qzone_feeds','拉取好友动态'],['like_qzone','点赞'],['comment_qzone','评论']] as const
async function load(){try{const v=await api('/api/admin/profile');config.value=v.config;breakers.value=v.breakers;actions.value=v.actions;loaded.value=true;error.value=''}catch(e:any){error.value=e.message}}
async function save(){busy.value=true;try{await api('/api/admin/profile/config',{method:'PUT',body:JSON.stringify(config.value)});MessagePlugin.success('配置已生效')}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
async function enable(){for(const [key] of features)config.value[key]=true;await save()}
async function reset(module:string){busy.value=true;try{await post(`/api/admin/profile/breakers/${module}/reset`,{});await load();MessagePlugin.success('已恢复')}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
async function test(){busy.value=true;try{const body:any={action:testAction.value};if(params.value.trim())body.params=JSON.parse(params.value);const v=await post('/api/admin/profile/test',body);await load();MessagePlugin.success(`已安排动作 #${v.action_id}`)}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false}}
async function upload(event:Event){const input=event.target as HTMLInputElement;const file=input.files?.[0];if(!file)return;busy.value=true;try{const form=new FormData();form.append('file',file);const v=await api('/api/admin/profile/assets',{method:'POST',body:form});asset.value=v.file;testAction.value='set_qq_avatar';params.value=JSON.stringify({file:v.file});MessagePlugin.success('头像候选已上传')}catch(e:any){MessagePlugin.error(e.message)}finally{busy.value=false;input.value=''}}
const when=(value:string)=>value ? new Date(value).toLocaleString('zh-CN',{timeZone:'Asia/Shanghai'}):'—'
onMounted(load)
</script>
<template>
  <div class="page-heading"><div><h1>形象与空间</h1><p>慢慢更新自己的形象，看看熟悉朋友的动态。</p></div><t-button variant="outline" @click="load">刷新</t-button></div>
  <p v-if="error" class="error">{{error}}</p>
  <template v-if="loaded">
    <section class="card"><div class="page-heading"><h2>功能与节奏</h2><t-button :disabled="busy" variant="outline" @click="enable">一键开启</t-button></div>
      <form @submit.prevent="save"><div class="feature-grid"><label v-for="[key,label] in features" :key="key"><input v-model="config[key]" type="checkbox" />{{label}}</label></div>
      <div class="limit-grid"><label v-for="[key,label,min,max] in limits" :key="key">{{label}}<input v-model.number="config[key]" type="number" :min="min" :max="max" required /></label></div>
      <p class="muted">修改立即生效。作息支持跨零点。个人资料需要手动提供昵称；头像由视觉模型挑选，7 分以上才会更换。</p><t-button type="submit" :disabled="busy">保存配置</t-button></form>
    </section>
    <div class="breaker-grid"><section v-for="b in breakers" :key="b.module" class="card"><h2>{{b.module==='profile'?'资料与头像':'QQ 空间'}}</h2><p>{{b.state==='open'?'已暂停，等待手动恢复':'运行正常'}} · 连续失败 {{b.consecutive_failures}} 次</p><p v-if="b.reason">{{b.reason}} · {{when(b.opened_at)}}</p><t-button :disabled="busy || b.state!=='open'" variant="outline" @click="reset(b.module)">手动恢复</t-button></section></div>
    <section class="card"><h2>头像素材与手动测试</h2><label>上传头像候选（2 MiB 以内）<input type="file" accept="image/*" :disabled="busy" @change="upload" /></label><p v-if="asset">已上传：{{asset}}</p>
      <form @submit.prevent="test"><label>动作<select v-model="testAction"><option v-for="[value,label] in nativeActions" :key="value" :value="value">{{label}}</option></select></label><label>参数（选填）<textarea v-model="params" rows="4" placeholder='例如：{"longNick":"今天也在收集小小的快乐"}' /></label><p class="muted">留空时根据公开见闻自主决定。测试会进入后台队列，仍遵守已启用功能、作息、频率限制与熔断；每 10 分钟推进一次。</p><t-button type="submit" :disabled="busy">安排测试</t-button></form>
    </section>
    <section class="card"><h2>最近动作</h2><p v-if="!actions.length" class="muted">还没有动作记录。</p><div class="table-scroll"><table v-if="actions.length"><thead><tr><th>动作</th><th>来源</th><th>状态</th><th>安排时间（北京）</th><th>结果</th></tr></thead><tbody><tr v-for="a in actions" :key="a.id"><td><strong>#{{a.id}} {{a.action}}</strong><details><summary>内容</summary><pre>{{a.payload_summary}}</pre><p v-if="a.target_uin">好友 {{a.target_uin}} · {{a.ref_tid}}</p></details></td><td>{{a.plugin_id || a.origin}}</td><td>{{a.state}}</td><td>{{when(a.planned_at)}}</td><td>{{a.error_code || (a.state==='done'?'已完成':'—')}}</td></tr></tbody></table></div></section>
  </template>
</template>
<style scoped>
.feature-grid,.limit-grid,.breaker-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:16px;margin-bottom:20px}.feature-grid label{display:flex;gap:8px;align-items:center}.limit-grid label,form>label{display:flex;flex-direction:column;gap:6px}form>label{margin-bottom:12px}pre{white-space:pre-wrap;overflow-wrap:anywhere}.table-scroll{overflow-x:auto}td{vertical-align:top}
</style>
