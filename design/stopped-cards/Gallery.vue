<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import StoppedCard from './StoppedCard.vue'
import type { AppView, AppStatus } from '../../src/types'

const designs = [
  { id: 'orb', name: '轻圆环', description: '保留一个安静的启动焦点。' },
  { id: 'wide', name: '启动横条', description: '图标、动作与方向，收进一条细窄入口。' },
  { id: 'split', name: '并列快捷键', description: '启动、文件夹、记录，三个入口并排。' },
  { id: 'stage', name: '纯文字入口', description: '用文字与箭头表达操作，不加大色块。' },
  { id: 'tray', name: '底部操作坞', description: '所有操作靠下，给项目名称留出呼吸感。' },
  { id: 'rail', name: '双入口', description: '启动与文件夹并列，主次由轮廓区分。' },
]
const statuses = ref<Record<string, AppStatus>>(Object.fromEntries(designs.map(item => [item.id, 'stopped'])))
const surface = ref('')
const projectName = ref('collector')
const feedback = ref('')
const timers = new Map<string, ReturnType<typeof setTimeout>>()
let feedbackTimer: ReturnType<typeof setTimeout> | undefined

const apps = computed(() => Object.fromEntries(designs.map(design => {
  const status = statuses.value[design.id]
  const app: AppView = {
    id: `stopped-preview-${design.id}`, name: projectName.value, status,
    entryScript: 'D:\\Projects\\collector\\start.bat', cwd: 'D:\\Projects\\collector',
    adapterType: 'batch', cmd: 'cmd', args: [], env: {}, tags: [], portHints: [],
    healthUrl: '', scriptHash: '', confirmed: true, createdAt: '', lastStartedAt: null,
    lastUrl: '', runId: '', pid: 0, sortOrder: 0, cardColor: surface.value,
    services: status === 'running' ? [{
      id: 'preview-web', port: 17680, role: 'frontend', url: 'http://127.0.0.1:17680',
      appId: `stopped-preview-${design.id}`, appRunId: '', lastChecked: '', detectedAt: '', roleSource: 'auto',
      webUrl: 'http://127.0.0.1:17680', webState: 'available', health: 'healthy',
    }] : [],
  }
  return [design.id, app]
})))

function simulate(id: string, operation: 'start' | 'stop') {
  if (statuses.value[id] === 'starting' || statuses.value[id] === 'stopping') return
  clearTimeout(timers.get(id))
  statuses.value[id] = operation === 'start' ? 'starting' : 'stopping'
  timers.set(id, setTimeout(() => {
    statuses.value[id] = operation === 'start' ? 'running' : 'stopped'
    timers.delete(id)
  }, 1000))
}
function reset(status: 'stopped' | 'running') {
  timers.forEach(clearTimeout)
  timers.clear()
  for (const design of designs) statuses.value[design.id] = status
}
function showFeedback(message: string) {
  feedback.value = message
  clearTimeout(feedbackTimer)
  feedbackTimer = setTimeout(() => { feedback.value = '' }, 3000)
}
onBeforeUnmount(() => { timers.forEach(clearTimeout); clearTimeout(feedbackTimer) })
</script>

<template>
  <main class="stopped-gallery">
    <header class="gallery-heading">
      <div><a href="/">返回 RunDock</a><h1>停止态，再简化一轮。</h1></div>
      <p>保留当前卡片头部与尺寸，只改变停止态的下半部分。<br />示例数据；点击启动不会操作真实项目。</p>
    </header>
    <div class="gallery-controls">
      <div class="state-controls"><button @click="reset('stopped')">全部恢复已停止</button><button @click="reset('running')">对照当前运行态</button></div>
      <div class="appearance-controls">
        <label>底色 <select v-model="surface" aria-label="卡片底色"><option value="">当前默认</option><option value="#ffe3e5">粉色</option><option value="#064e3b">绿色</option></select></label>
        <label>项目 <select v-model="projectName" aria-label="项目名称"><option>collector</option><option>VirtualPhotography</option><option>oooing 博客（安装版验收）</option></select></label>
      </div>
    </div>
    <div class="stopped-comparison">
      <section v-for="design in designs" :key="design.id" :aria-labelledby="design.id + '-title'">
        <h2 :id="design.id + '-title'">{{ design.name }}</h2>
        <p class="design-description">{{ design.description }}</p>
        <StoppedCard :app="apps[design.id]" :variant="design.id" @start="simulate(design.id, 'start')" @restart="simulate(design.id, 'start')" @stop="simulate(design.id, 'stop')" @feedback="showFeedback" />
      </section>
    </div>
    <p class="gallery-footnote">点击任一卡片的启动按钮，查看它如何回到当前运行态；停止后回到对应设计。</p>
    <div v-if="feedback" class="preview-feedback" role="status">{{ feedback }}</div>
  </main>
</template>

<style scoped>
.stopped-gallery { max-width: 1440px; padding: 28px 30px; margin: 0 auto; }
.gallery-heading { display: flex; justify-content: space-between; align-items: center; gap: 24px; }
.gallery-heading a { color: var(--text-dim); font-size: 12px; text-decoration: none; }
.gallery-heading h1 { margin: 10px 0 20px; font-size: 26px; font-weight: 600; }
.gallery-heading p { color: var(--text-dim); font-size: 12px; line-height: 1.8; margin: 0; }
.gallery-controls { display: flex; justify-content: space-between; gap: 16px; padding: 13px 0; border-block: 1px solid var(--border); margin: 0 0 25px; }
.state-controls, .appearance-controls { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.state-controls button { font-size: 12px; background: var(--bg-elev); }
.appearance-controls { gap: 16px; }
.appearance-controls label { font-size: 12px; color: var(--text-dim); display: flex; align-items: center; gap: 7px; }
.appearance-controls select { max-width: 190px; background: var(--bg-elev); color: var(--text); border: 1px solid var(--border); border-radius: 5px; padding: 6px; }
.stopped-comparison { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 28px 22px; }
.stopped-comparison section { min-width: 0; }
.stopped-comparison h2 { font-size: 16px; margin: 0 0 6px; font-weight: 600; }
.design-description { font-size: 12px; color: var(--text-dim); margin: 0 0 14px; line-height: 1.6; min-height: 20px; }
.gallery-footnote { color: var(--text-dim); font-size: 12px; line-height: 1.8; margin: 22px 0 0; }
.preview-feedback { position: fixed; z-index: 20; bottom: 22px; left: 50%; transform: translateX(-50%); padding: 12px 18px; background: var(--bg-elev-2); color: var(--text); border: 1px solid var(--border); border-radius: 8px; box-shadow: var(--shadow); max-width: 90vw; font-size: 13px; }
@media (max-width: 1100px) {
  .stopped-comparison { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .gallery-controls { align-items: start; flex-direction: column; }
}
@media (max-width: 700px) {
  .stopped-gallery { padding: 22px 16px; }
  .gallery-heading { align-items: start; flex-direction: column; gap: 0; }
  .gallery-heading h1 { font-size: 23px; margin-bottom: 10px; }
  .gallery-heading p { margin-bottom: 18px; }
  .stopped-comparison { grid-template-columns: minmax(0, 1fr); }
}
</style>
