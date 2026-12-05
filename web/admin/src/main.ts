import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { Button, Input, Drawer, Collapse, CollapsePanel, Tag, Switch } from 'tdesign-vue-next'
import 'tdesign-vue-next/es/style/index.css'
import './style.css'
import App from './App.vue'
import { router } from './router'
createApp(App).use(createPinia()).use(router).component('t-button', Button).component('t-input', Input).component('t-drawer', Drawer).component('t-collapse', Collapse).component('t-collapse-panel', CollapsePanel).component('t-tag', Tag).component('t-switch', Switch).mount('#app')
