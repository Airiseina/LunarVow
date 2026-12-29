<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { gatewayAPI, type GatewayPlatform, type BindingData } from '../api'

defineProps<{ platforms: GatewayPlatform[] }>()
const data = ref<BindingData>({ bindings: [], peers: [], friends: [] })
const form = reactive({ gateway_source_id: '', external_user_id: '', qq_actor_id: '', video_forward_target: 'inherit' })
const loading = ref(false)
const status = ref(''), platform = ref(''), error = ref(''), busy = ref(false)
const targets = { inherit: '沿用平台', auto: '当前会话', client: '外部客户端', qq: 'QQ 私聊' }
const states = { approved: '已绑定', rejected: '已驳回', revoked: '已解绑' }
const peers = computed(() => data.value.peers.filter(p => p.source_id === form.gateway_source_id))
const pending = computed(() => data.value.bindings.filter(b => b.status === 'pending'))
const history = computed(() => data.value.bindings.filter(b => b.status !== 'pending' && (!platform.value || platform.value === b.platform) && (!status.value || status.value === b.status)))
async function refresh() {
  loading.value = true
  error.value = ''
  try { data.value = await gatewayAPI.bindings() }
  catch (e: any) { error.value = e.message }
  finally { loading.value = false }
}
async function change(op: string, id = '', target?: string) {
  busy.value = true
  try {
    await gatewayAPI.changeBinding(op, id, id ? { video_forward_target: target } : form)
    if (!id) form.external_user_id = ''
    await refresh()
  } catch (e: any) { error.value = e.message }
  finally { busy.value = false }
}
onMounted(refresh)
</script>
<template>
  <section class="card">
    <div class="card-header"><h2>账号绑定</h2><t-button variant="text" :loading="loading" :disabled="busy || loading" @click="refresh">刷新</t-button></div>
    <p v-if="loading" role="status" class="muted">正在读取绑定记录…</p>
    <p v-else-if="error" class="error">{{ error }}</p>
    <form class="toolbar" @submit.prevent="change('create')">
      <select v-model="form.gateway_source_id" required aria-label="接入平台" @change="form.external_user_id = ''">
        <option value="">选择平台实例</option>
        <option v-for="p in platforms" :key="p.source_id" :value="p.source_id">{{ p.display_name || p.platform }} · {{ p.account_id }}</option>
      </select>
      <input v-model.trim="form.external_user_id" required list="gateway-peers" placeholder="输入或选择外部 UID" />
      <datalist id="gateway-peers"><option v-for="p in peers" :key="p.peer_id" :value="p.peer_id">{{ p.sender_name }}</option></datalist>
      <select v-model="form.qq_actor_id" required aria-label="QQ 好友"><option value="">选择 ≥60 分好友</option>
        <option v-for="f in data.friends" :key="f.actor_id" :value="f.actor_id">{{ f.qq_display_name }} {{ f.actor_id }} · {{ f.score }} 分</option>
      </select>
      <select v-model="form.video_forward_target" aria-label="默认视频转发渠道"><option v-for="(name,key) in targets" :key="key" :value="key">{{ name }}</option></select>
      <t-button type="submit" :disabled="busy || loading">直接绑定</t-button>
    </form>
    <div v-for="section in [{ name:'待审核', rows:pending }, { name:'绑定记录', rows:history }]" :key="section.name">
      <div class="toolbar"><h3>{{ section.name }} · {{ section.rows.length }}</h3>
        <template v-if="section.name==='绑定记录'">
          <select v-model="platform" aria-label="平台筛选"><option value="">全部平台</option><option v-for="p in new Set(platforms.map(p=>p.platform))" :key="p">{{ p }}</option></select>
          <select v-model="status" aria-label="绑定状态"><option value="">全部状态</option><option v-for="(name,key) in states" :key="key" :value="key">{{ name }}</option></select>
        </template>
      </div>
      <p v-if="!section.rows.length && !error && !loading" class="muted">{{ section.name === '待审核' ? '暂无待审核申请' : '暂无匹配的绑定记录' }}</p>
      <div v-for="b in section.rows" :key="b.id" class="toolbar binding">
        <span class="pill">{{ b.platform }} · {{ platforms.find(p=>p.source_id===b.gateway_source_id)?.account_id }}</span>
        <span class="identity">{{ b.external_display_name }} {{ b.external_user_id }} ↔ QQ {{ b.qq_display_name }} {{ b.qq_actor_id }} · {{ b.score }} 分</span>
        <template v-if="b.status==='pending'">
          <t-button :disabled="busy || loading" @click="change('approve',b.id)">通过</t-button>
          <t-button :disabled="busy || loading" variant="outline" @click="change('reject',b.id)">驳回</t-button>
        </template>
        <template v-else>
          <span class="muted">{{ states[b.status] }} · {{ b.reviewed_by }} {{ b.reviewed_at && new Date(b.reviewed_at).toLocaleString() }}</span>
          <template v-if="b.status==='approved'">
            <select :value="b.video_forward_target" aria-label="视频转发渠道" :disabled="busy || loading" @change="change('settings',b.id,($event.target as HTMLSelectElement).value)">
              <option v-for="(name,key) in targets" :key="key" :value="key">{{ name }}</option>
            </select>
            <t-button :disabled="busy || loading" theme="danger" variant="text" @click="change('revoke',b.id)">解绑</t-button>
          </template>
        </template>
      </div>
    </div>
  </section>
</template>
<style scoped>
.binding { padding: 10px 0; border-top: 1px solid var(--td-component-stroke); overflow-wrap: anywhere }
.identity { flex: 1 1 220px; min-width: 0; }
.binding .pill, .binding .muted { max-width: min(100%, 260px); }
.toolbar h3 { margin: 0; }
.toolbar { flex-wrap: wrap; }
form.toolbar { padding-block: 0 18px; border-bottom: 1px solid var(--border); }
</style>
