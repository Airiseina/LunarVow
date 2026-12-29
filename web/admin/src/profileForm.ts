export const profileActions = [
  ['set_qq_avatar','更换头像','avatar_enabled','profile'], ['set_self_longnick','更新个签','longnick_enabled','profile'],
  ['set_qq_profile','修改个人资料','qq_profile_enabled','profile'], ['set_diy_online_status','在线状态','online_enabled','profile'],
  ['set_qzone_profile','修改空间资料','qzone_profile_enabled','qzone'], ['send_qzone_msg','发表说说','post_enabled','qzone'],
  ['get_qzone_feeds','逛好友空间','browse_enabled','qzone'], ['like_qzone','点赞说说','like_enabled','qzone'], ['comment_qzone','评论说说','comment_enabled','qzone'],
] as const
export const profileTestActions=[...profileActions,['qzone_interact','AI 自主互动','browse_enabled','qzone']] as const
export function defaultProfileForm() {return {avatar:'',content:'',visibility:64,links:'',images:[] as string[],longNick:'',wording:'',faceID:'14',faceType:'1',nickname:'',sex:0,spaceName:'',description:'',page:1,count:10,uin:'',tid:'',abstime:0,comment:''}}
export type ProfileForm = ReturnType<typeof defaultProfileForm>
export function profileRequest(action: string, form: ProfileForm, mode: 'direct' | 'ai', override: string) {
  const params = override.trim() ? JSON.parse(override) : profileParams(action, form, mode)
  return { action, mode, ...(params ? { params } : {}) }
}

export function profileParams(action:string,f:ProfileForm,mode:'direct'|'ai'='direct'):Record<string,unknown>|undefined {
  if(mode==='ai') {
    if(['like_qzone','comment_qzone','qzone_interact'].includes(action))return {target_uin:f.uin.trim(),tid:f.tid.trim(),abstime:f.abstime}
    if(action!=='send_qzone_msg'&&action!=='set_qq_avatar'&&action!=='get_qzone_feeds')return {}
  }
  const images=[...f.images,...f.links.split(/\s+/).map(v=>v.trim()).filter(Boolean)]
  switch(action){
    case 'set_qq_avatar':return f.avatar ? {file:f.avatar}:undefined
    case 'set_self_longnick':return f.longNick.trim()?{longNick:f.longNick.trim()}:undefined
    case 'send_qzone_msg':return {...(f.content.trim()?{content:f.content.trim()}:{}),ugc_right:Number(f.visibility),target_uins:[],images}
    case 'set_diy_online_status':return f.wording.trim()?{wording:f.wording.trim(),face_id:f.faceID,face_type:f.faceType}:undefined
    case 'set_qq_profile':if(!f.nickname.trim())throw new Error('请填写昵称');return {nickname:f.nickname.trim(),sex:Number(f.sex)}
    case 'set_qzone_profile':return f.spaceName.trim()||f.description.trim()?{...(f.spaceName.trim()?{name:f.spaceName.trim()}:{}),...(f.description.trim()?{description:f.description.trim()}:{})}:undefined
    case 'get_qzone_feeds':return {page_num:Number(f.page),count:Number(f.count)}
    case 'like_qzone':if(!f.uin.trim()||!f.tid.trim())throw new Error('请填写好友 QQ 号和说说 ID');return {target_uin:f.uin.trim(),tid:f.tid.trim(),abstime:f.abstime}
    case 'comment_qzone':if(!f.uin.trim()||!f.tid.trim()||!f.comment.trim())throw new Error('请填写好友 QQ 号、说说 ID 和评论');return {target_uin:f.uin.trim(),tid:f.tid.trim(),content:f.comment.trim(),images}
  }
  if(action==='qzone_interact')throw new Error('自主互动请使用 AI 模式')
  throw new Error('请选择测试动作')
}
export const actionStates:Record<string,{label:string;theme:'success'|'primary'|'default'|'warning'|'danger'}>={done:{label:'已完成',theme:'success'},running:{label:'执行中',theme:'primary'},planned:{label:'等待执行',theme:'default'},skipped:{label:'已跳过',theme:'warning'},failed:{label:'失败',theme:'danger'}}
export function actionReason(code:string=''){return ({frequency_wait:'等待冷却或作息窗口',disabled:'功能尚未开启',circuit_open:'模块已熔断暂停',plugin_disabled:'插件已停用或撤权',chose_silence:'这次没有想分享的内容',no_avatar_candidate:'暂无可用头像候选',avatar_taste_low:'候选头像未达到审美门槛',vision_unavailable:'视觉模型暂不可用',vision_invalid_json:'视觉模型未返回有效评分 JSON',material_changed:'引用的公开记忆已变更',ineligible_friend:'对方不是当前高分好友',feed_plan_failed:'动态计划保存失败',invalid_feeds:'空间返回结构无法识别或动态读取失败',no_friend_feed:'暂未看到可用的高分好友动态',decision_failed:'模型决策失败',invalid_decision:'模型返回了无效的动作或参数',interrupted:'执行中断，请查看日志'} as Record<string,string>)[code] || (code.startsWith('napcat_risk')?'NapCat 返回风控或登录异常':code.startsWith('napcat_')?'NapCat 接口失败':code||'—')}
