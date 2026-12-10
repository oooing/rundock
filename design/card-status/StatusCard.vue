<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import UiIcon from '../../src/components/UiIcon.vue'
import DemoGrip from '../project-icons/DemoGrip.vue'
import { getCardVisualStyle } from '../../src/utils/cardColors'
import StateGlyph from './StateGlyph.vue'
import { brandLabelVariants, states, type State, type Variant } from './data'

const props = defineProps<{ variant: Variant; state: State; surface: string; showText: boolean; still: boolean }>()
const emit = defineEmits<{ (e: 'feedback', text: string): void }>()
const currentState = ref<State>(props.state)
const status = computed(() => states.find(item => item.value === currentState.value)?.label || '')
const busy = computed(() => currentState.value === 'starting' || currentState.value === 'stopping')
const attachedStatus = computed(() => ['dock-dot', 'presence-corner', 'apple-neutral', 'fusion-compact'].includes(props.variant))
const brandLabel = computed(() => brandLabelVariants.includes(props.variant))
const titleStatus = computed(() => props.variant === 'meta-quiet' || props.variant === 'fusion-split')
const showStatusText = computed(() => {
  if (brandLabel.value) return attachedStatus.value
  return props.variant !== 'status-label' && (props.showText || currentState.value !== 'running')
})
const style = computed(() => getCardVisualStyle(props.surface === 'dark' ? '#191e27' : props.surface === 'cream' ? '#fff4c5' : '#ffe3e5'))
const more = ref(false)
const copyLabel = ref('')
const startupPath = 'D:\\Projects\\collector\\scripts\\start.ps1'
let timer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => { if (timer) clearTimeout(timer) })

function restart() {
  if (busy.value) return
  more.value = false
  emit('feedback', '正在演示状态变化，不会操作真实项目。')
  if (currentState.value === 'running') {
    currentState.value = 'stopping'
    timer = setTimeout(startDemo, 1000)
  } else startDemo()
}
function startDemo() {
  currentState.value = 'starting'
  timer = setTimeout(() => {
    currentState.value = 'running'
    emit('feedback', '演示完成：已切换为运行状态。')
  }, 1300)
}
function preview(action: string) {
  emit('feedback', `“${action}”仅作演示，不会操作真实项目。`)
}
async function copyPath() {
  try { await navigator.clipboard.writeText(startupPath); copyLabel.value = '已复制示例路径' }
  catch { copyLabel.value = '未能复制，请手动选择路径' }
}
</script>

<template>
  <article class="status-card" :class="[`state-${currentState}`, `variant-${variant}`, { 'brand-label-card': brandLabel }]" :style="style" :aria-label="`collector，${status}`" @keydown.esc="more = false">
    <DemoGrip @click="preview('拖动项目')" />
    <header class="card-heading">
      <div class="project-mark"><StateGlyph v-if="attachedStatus" :variant="variant" :state="currentState" :still="still" /><UiIcon v-else name="grid" :size="22" /></div>
      <div class="project-name">
        <h3>collector</h3>
        <StateGlyph v-if="titleStatus" class="title-status" :variant="variant" :state="currentState" :still="still" />
        <span v-else-if="showStatusText" class="state-name" role="status">{{ status }}</span>
      </div>
      <StateGlyph v-if="!attachedStatus && !titleStatus" :variant="variant" :state="currentState" :still="still" />
    </header>

    <div class="card-main">
      <template v-if="currentState === 'running'">
        <button class="info-row service" aria-label="打开示例页面 http://127.0.0.1:17680" @click="preview('打开页面')"><UiIcon name="globe" :size="16" /><span>http://127.0.0.1:17680</span><UiIcon name="external-link" :size="13" /></button>
        <p class="info-row observed"><UiIcon name="server" :size="16" /><span>仅监测运行，重启时可选择接管。</span></p>
      </template>
      <div v-else-if="busy" class="info-row state-message"><UiIcon name="refresh" :size="16" /><span>{{ currentState === 'starting' ? '正在启动，等待服务就绪' : '正在停止，等待进程退出' }}</span></div>
      <div v-else-if="currentState === 'stopped'" class="info-row state-message"><UiIcon name="square" :size="16" /><span>启动后显示可用地址</span></div>
      <button v-else class="info-row failure-note" @click="preview('查看错误记录')"><UiIcon name="alert-circle" :size="16" /><span>启动未完成，查看错误记录</span><UiIcon name="arrow-right" :size="14" /></button>
    </div>

    <footer class="card-footer">
      <div class="primary-actions">
        <button class="run-button" :disabled="busy" @click="restart"><UiIcon :name="currentState === 'stopped' ? 'play' : 'refresh'" :size="14" />{{ busy ? '等待结果' : currentState === 'running' ? '重启' : currentState === 'failed' ? '重新启动' : '启动' }}</button>
        <button class="release-button" :disabled="busy" @click="preview('发布')"><UiIcon name="upload" :size="14" />发布</button>
      </div>
      <div class="utility-actions">
        <button aria-label="查看记录" @click="preview('查看记录')"><UiIcon name="log" /></button>
        <button aria-label="打开页面" :disabled="currentState !== 'running'" @click="preview('打开页面')"><UiIcon name="external-link" /></button>
        <button aria-label="打开文件夹" @click="preview('打开文件夹')"><UiIcon name="folder" /></button>
        <div class="more-wrap">
          <button aria-label="更多操作" :aria-expanded="more" @click="more = !more; copyLabel = ''"><UiIcon name="more-vertical" /></button>
          <div v-if="more" class="more-menu">
            <div class="path-row"><span>启动文件</span><button :title="startupPath" aria-label="复制示例路径" @click="copyPath">{{ startupPath }}</button></div>
            <p v-if="copyLabel" class="copy-feedback" role="status">{{ copyLabel }}</p>
            <button @click="preview('运行详情')"><UiIcon name="server" :size="15" />运行详情</button>
            <button @click="preview('改名')"><UiIcon name="edit" :size="15" />改名</button>
            <button @click="more = false">收起菜单</button>
          </div>
        </div>
      </div>
    </footer>
  </article>
</template>

<style scoped>
.status-card { position: relative; display: flex; flex-direction: column; min-width: 0; min-height: 300px; padding: 28px 18px 12px; border-radius: 12px; border: 1px solid var(--card-border); background: var(--card-bg); color: var(--card-fg); --state: var(--card-running-text, #22784d); }
.state-starting, .state-stopping { --state: var(--card-status-amber, #956119); }
.state-stopped { --state: var(--card-muted); }
.state-failed { --state: var(--card-status-red, #b33036); border-color: var(--state); }
.status-card :deep(.grip) { position: absolute; top: 3px; left: calc(50% - 14px); width: 28px; height: 22px; padding: 0; border: 0; background: transparent; color: var(--card-muted); }
.card-heading { display: grid; grid-template-columns: 36px minmax(0, 1fr) 46px; align-items: center; gap: 12px; height: 48px; flex-shrink: 0; }
.variant-status-label .card-heading { grid-template-columns: 36px minmax(0, 1fr) 86px; }
.brand-label-card .card-heading { grid-template-columns: 36px minmax(0, 1fr) auto; }
.brand-label-card .state-name { color: var(--card-muted); }
.brand-label-card.state-failed .state-name { color: var(--state); }
.brand-label-card .title-status { display: flex; justify-content: flex-start; height: 20px; margin-top: 3px; }
.project-mark { width: 36px; height: 36px; display: grid; place-items: center; color: var(--card-muted); }
.project-name { min-width: 0; }
h3 { margin: 0; font-weight: 600; font-size: 16px; letter-spacing: -.2px; }
.state-name { display: block; margin-top: 4px; font-size: 11px; color: var(--state); }
.card-main { display: flex; flex-direction: column; justify-content: center; min-height: 88px; margin: 13px 0; }
.status-card button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; color: inherit; }
.status-card .info-row { display: grid; grid-template-columns: 36px minmax(0, 1fr) 16px; align-items: center; column-gap: 12px; width: 100%; min-width: 0; min-height: 35px; margin: 0; padding: 7px 0; border: 0; border-radius: 5px; background: transparent; text-align: left; }
.info-row > :first-child { justify-self: center; color: var(--card-muted); }
.info-row > span { min-width: 0; font-size: 11px; line-height: 1.7; }
.service span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: Consolas, monospace; }
.service > .ui-icon:last-child { opacity: .55; }
.observed, .state-message { color: var(--card-muted); }
.failure-note, .failure-note > :first-child { color: var(--state) !important; }
.card-footer { margin-top: auto; padding-top: 13px; border-top: 1px solid var(--card-border); }
.primary-actions, .utility-actions { display: flex; align-items: center; gap: 8px; }
.primary-actions { margin-bottom: 12px; }
.run-button { min-height: 32px; padding: 6px 11px; border: 1px solid var(--card-muted); border-radius: 7px; background: transparent; font-size: 12px; }
.release-button { margin-left: auto; border: 0; background: transparent; padding: 6px 0 6px 8px; font-size: 12px; color: var(--card-muted) !important; }
.utility-actions { gap: 5px; }
.utility-actions > button, .more-wrap > button { width: 29px; height: 28px; border: 0; padding: 5px; background: transparent; border-radius: 5px; color: var(--card-muted); }
.more-wrap { margin-left: auto; position: relative; }
.more-menu { position: absolute; right: 0; bottom: 35px; z-index: 5; width: 260px; max-width: calc(100vw - 70px); padding: 7px; border: 1px solid var(--card-border); background: var(--card-bg); border-radius: 8px; box-shadow: 0 5px 20px #0002; display: grid; gap: 4px; }
.more-menu > button { justify-content: flex-start; padding: 8px; border: 0; background: transparent; font-size: 12px; }
.path-row { display: grid; grid-template-columns: auto minmax(0, 1fr); align-items: center; gap: 8px; padding: 7px; font-size: 11px; border-bottom: 1px solid var(--card-border); }
.path-row button { display: block; min-width: 0; padding: 0; border: 0; background: transparent; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-align: left; font-size: 11px; }
.copy-feedback { margin: 0 7px; font-size: 11px; }
.status-card :is(button, a, summary):focus-visible { outline-color: var(--card-fg); }
@media (hover: hover) { .status-card button:hover:not(:disabled) { background-color: var(--card-panel); } .service:hover { border-color: var(--card-border); } }
@media (prefers-reduced-motion: reduce) { *, *::before, *::after { animation: none !important; } }
</style>
