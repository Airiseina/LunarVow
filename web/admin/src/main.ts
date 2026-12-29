import { createApp } from 'vue'
import { createPinia } from 'pinia'
import {
  Alert, Button, Collapse, CollapsePanel, Dialog, Drawer, Input, Popconfirm,
  Select, Switch, TabPanel, Tabs, Tag,
} from 'tdesign-vue-next'
import 'tdesign-vue-next/es/style/index.css'
import './style.css'
import App from './App.vue'
import { router } from './router'

const app = createApp(App).use(createPinia()).use(router)
app.component('t-alert', Alert)
app.component('t-button', Button)
app.component('t-collapse', Collapse)
app.component('t-collapse-panel', CollapsePanel)
app.component('t-dialog', Dialog)
app.component('t-drawer', Drawer)
app.component('t-input', Input)
app.component('t-popconfirm', Popconfirm)
app.component('t-select', Select)
app.component('t-switch', Switch)
app.component('t-tabs', Tabs)
app.component('t-tab-panel', TabPanel)
app.component('t-tag', Tag)
app.mount('#app')
