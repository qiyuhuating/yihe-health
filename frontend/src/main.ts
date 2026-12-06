import { createApp } from 'vue'
import { ElMessage } from 'element-plus'
import App from './App.vue'
import { applyMapPreferences } from './utils/mapProviders'
import DatabaseNotice from './components/DatabaseNotice.vue'
import { installDesktopKeys } from './desktop'
import router from './router'
import installElement from './element'
import { installHttpSecurity } from './auth'
import { recoverFromChunkError } from './appGuards'
// Element Plus styles are imported per component instead of through
// element-plus/dist/index.css. Each style/css entry pulls in the shared base
// sheet plus that component's own rules, so the entry stylesheet no longer
// carries the styles of the ~60 components this application never renders.
// The four sub-components below ship their own stylesheet and are NOT pulled in
// by their parent's style/css entry, so they are listed explicitly.
import 'element-plus/es/components/alert/style/css'
import 'element-plus/es/components/badge/style/css'
import 'element-plus/es/components/button/style/css'
import 'element-plus/es/components/date-picker/style/css'
import 'element-plus/es/components/dialog/style/css'
import 'element-plus/es/components/dropdown/style/css'
import 'element-plus/es/components/form/style/css'
import 'element-plus/es/components/form-item/style/css'
import 'element-plus/es/components/icon/style/css'
import 'element-plus/es/components/input/style/css'
import 'element-plus/es/components/input-number/style/css'
import 'element-plus/es/components/loading/style/css'
import 'element-plus/es/components/menu/style/css'
import 'element-plus/es/components/message/style/css'
import 'element-plus/es/components/message-box/style/css'
import 'element-plus/es/components/pagination/style/css'
import 'element-plus/es/components/radio/style/css'
import 'element-plus/es/components/radio-button/style/css'
import 'element-plus/es/components/radio-group/style/css'
import 'element-plus/es/components/select/style/css'
import 'element-plus/es/components/switch/style/css'
import 'element-plus/es/components/table/style/css'
import 'element-plus/es/components/table-column/style/css'
import 'element-plus/es/components/tabs/style/css'
import 'element-plus/es/components/tag/style/css'
import 'element-plus/es/components/upload/style/css'
import '@/assets/css/fonts.css'
import '@/assets/css/index.css'
import '@/assets/css/tokens.css'
import '@/assets/css/element-theme.css'
import '@/assets/css/accessibility.css'
import '@/assets/css/commercial.css'

applyMapPreferences()
// Keyboard-driven UI must respond immediately; only pointer input opts into motion.
// The attribute starts undefined, so declare the keyboard default up front and
// ignore bare modifier presses, which never move focus or activate a control.
document.documentElement.dataset.careInput = 'keyboard'
window.addEventListener('pointerdown', () => { document.documentElement.dataset.careInput = 'pointer' }, { capture: true, passive: true })
window.addEventListener('keydown', event => {
  if (['Shift', 'Control', 'Alt', 'Meta'].includes(event.key)) return
  document.documentElement.dataset.careInput = 'keyboard'
}, { capture: true })
const app = createApp(App)
app.component('database-notice', DatabaseNotice)
installElement(app)
installHttpSecurity(router)
// 兜底：组件渲染/生命周期里未捕获的错误不再静默，页面脚本加载失败时自动刷新到新版本。
app.config.errorHandler = (error, _instance, info) => {
  console.error('[app]', info, error)
  if (recoverFromChunkError(error)) return
  ElMessage.error({ message: '页面出现异常，请刷新后重试；若持续出现请联系管理员。', grouping: true })
}
app.use(router)
app.mount('#app')
installDesktopKeys()
