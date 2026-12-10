<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import UiIcon from '../../src/components/UiIcon.vue'

type State = 'running' | 'starting' | 'stopping' | 'stopped' | 'failed'
const states: { id: State; label: string }[] = [
  { id: 'running', label: '运行中' }, { id: 'starting', label: '启动中' },
  { id: 'stopping', label: '停止中' }, { id: 'stopped', label: '已停止' },
  { id: 'failed', label: '失败' },
]
const designs = [
  { id: 'native', name: '轻量工具卡', detail: '信息靠拢，浅色底；操作集中在一条工具栏。' },
  { id: 'rail', name: '侧边操作栏', detail: '左边看项目，右边做操作；纵向排列减少横向拥挤。' },
  { id: 'launcher', name: '桌面启动器', detail: '图标与名称居中，启动操作最突出。' },
  { id: 'terminal', name: '终端面板', detail: '地址与状态像控制台输出，强调服务本身。' },
  { id: 'folder', name: '文件标签卡', detail: '用文件标签区分项目，底部像常用文件工具栏。' },
  { id: 'split', name: '分区控制台', detail: '深色项目区配浅色操作区，状态和控制分开。' },
]
const state = ref<State>('running')
const project = ref('collector')
const openMenu = ref<string | null>(null)
const notice = ref('')
const dialog = ref('')
let transitionTimer: ReturnType<typeof setTimeout> | undefined
let noticeTimer: ReturnType<typeof setTimeout> | undefined
const busy = computed(() => state.value === 'starting' || state.value === 'stopping')
const stateLabel = computed(() => states.find(item => item.id === state.value)!.label)
const mainLabel = computed(() => state.value === 'running' ? '重启' : state.value === 'failed' ? '重新启动' : busy.value ? stateLabel.value : '启动')
const mainIcon = computed(() => state.value === 'running' || state.value === 'failed' || busy.value ? 'refresh' : 'play')

function setState(value: State) {
  clearTimeout(transitionTimer)
  state.value = value
  openMenu.value = null
}
function simulate(action: 'start' | 'stop') {
  setState(action === 'stop' ? 'stopping' : 'starting')
  transitionTimer = setTimeout(() => { state.value = action === 'stop' ? 'stopped' : 'running' }, 1300)
}
function showNotice(text: string) {
  notice.value = text
  clearTimeout(noticeTimer)
  noticeTimer = setTimeout(() => { notice.value = '' }, 3000)
}
onBeforeUnmount(() => { clearTimeout(transitionTimer); clearTimeout(noticeTimer) })
</script>

<template>
  <main>
    <header class="page-head">
      <div><a class="back" href="/">返回 RunDock</a><h1>同一个项目，六种布局。</h1></div>
      <p>独立设计预览 · 使用示例数据<br />按钮仅演示，不操作真实项目。</p>
    </header>
    <div class="preview-controls">
      <div class="state-options" aria-label="预览状态">
        <button v-for="item in states" :key="item.id" :aria-pressed="state === item.id" @click="setState(item.id)">{{ item.label }}</button>
      </div>
      <label>项目名称 <select v-model="project"><option>collector</option><option>VirtualPhotography</option><option>oooing 博客（安装版验收）</option></select></label>
    </div>

    <div class="gallery">
      <section v-for="design in designs" :key="design.id" class="design">
        <div class="design-title"><h2>{{ design.name }}</h2><p>{{ design.detail }}</p></div>
        <article :class="['project-card', design.id, state]" :aria-label="design.name + '：' + project">
          <div class="identity"><div class="project-icon"><UiIcon name="grid" :size="24" /></div><h3 :title="project">{{ project }}</h3></div>
          <div class="project-status" role="status"><span v-if="state === 'failed'" class="state-symbol">×</span><span v-else :class="['state-dot', { spinning: busy }]" /><span>{{ stateLabel }}</span></div>

          <div class="service-content">
            <button v-if="state === 'running'" class="address" @click="showNotice('这是服务地址预览，不会打开真实服务。')"><UiIcon name="globe" /><span>127.0.0.1:17680</span><UiIcon name="external-link" :size="14" /></button>
            <button v-else-if="state === 'failed'" class="error-detail" @click="dialog = '示例错误记录：服务启动未完成。正式卡片会显示真实进程返回的错误。'"><UiIcon name="alert-circle" /><span>启动未完成，查看记录</span><UiIcon name="arrow-right" :size="16" /></button>
            <p v-else-if="busy" class="pending-copy">{{ state === 'starting' ? '正在等待服务就绪…' : '正在等待进程退出…' }}</p>
          </div>

          <div class="primary-actions">
            <button class="primary" :disabled="busy" @click="simulate('start')"><UiIcon :name="mainIcon" :size="16" />{{ mainLabel }}</button>
            <button v-if="state === 'running'" class="stop" aria-label="停止" title="停止" @click="simulate('stop')"><UiIcon name="square" :size="14" /><span>停止</span></button>
          </div>
          <div class="utility-actions">
            <button class="icon-button" aria-label="打开项目文件夹" title="打开项目文件夹" @click="showNotice('演示：打开项目文件夹')"><UiIcon name="folder" :size="18" /></button>
            <button class="icon-button" aria-label="查看记录" title="查看记录" @click="dialog = '示例运行记录：此预览没有连接真实项目，也不会读取或更改项目数据。'"><UiIcon name="log" :size="18" /></button>
            <button class="icon-button" aria-label="打开页面" title="打开页面" :disabled="state !== 'running'" @click="showNotice('演示：打开项目页面')"><UiIcon name="external-link" :size="18" /></button>
            <button class="publish" aria-label="发布" title="发布" @click="showNotice('演示：打开发布面板')"><UiIcon name="upload" :size="16" /><span>发布</span></button>
            <button class="icon-button more" aria-label="更多操作" title="更多操作" :aria-expanded="openMenu === design.id" @click="openMenu = openMenu === design.id ? null : design.id"><UiIcon name="more-vertical" :size="18" /></button>
          </div>
          <div v-if="openMenu === design.id" class="menu"><button @click="showNotice('演示：复制项目路径'); openMenu = null"><UiIcon name="copy" />复制项目路径</button><button @click="showNotice('演示：打开项目设置'); openMenu = null"><UiIcon name="settings" />项目设置</button></div>
        </article>
      </section>
    </div>
    <p class="preview-note">六版卡片统一高度。切换“已停止”，可比较没有服务地址时的留白；点击启动或停止，可查看过渡状态。</p>
    <div v-if="notice" class="toast" role="status">{{ notice }}</div>
    <div v-if="dialog" class="dialog-backdrop" @click.self="dialog = ''"><section role="dialog" aria-modal="true" aria-label="示例记录" class="dialog"><h2>示例记录</h2><p>{{ dialog }}</p><button autofocus @click="dialog = ''">关闭</button></section></div>
  </main>
</template>

<style>
:root {
  font-family:"Segoe UI","Microsoft YaHei UI",sans-serif;
  color:#e9edf5;
  background:#101319;
  font-synthesis:none;
  font-size:14px;
}

* {
  box-sizing:border-box;
}

body {
  margin:0;
}

button,a,select {
  -webkit-tap-highlight-color:transparent;
}

button,select {
  font:inherit;
}

button {
  cursor:pointer;
}

button:disabled {
  cursor:default;
  opacity:.4;
}

button:focus-visible,a:focus-visible,select:focus-visible {
  outline:3px solid #569dff;
  outline-offset:3px;
}

button {
  display:inline-flex;
  align-items:center;
  justify-content:center;
  gap:7px;
}

a {
  color:inherit;
}

main {
  max-width:1480px;
  padding:28px 36px 32px;
  margin:0 auto;
}

.page-head {
  display:flex;
  align-items:center;
  justify-content:space-between;
  gap:24px;
}

.back {
  font-size:12px;
  text-decoration:none;
  color:#aebbd1;
}

h1 {
  font-size:27px;
  font-weight:650;
  letter-spacing:-.5px;
  margin:10px 0 20px;
}

.page-head p {
  color:#8f9db2;
  font-size:12px;
  line-height:1.8;
  margin:0;
}

.preview-controls {
  display:flex;
  align-items:center;
  justify-content:space-between;
  gap:16px;
  padding:13px 0;
  border-block:1px solid #2c3440;
  margin-bottom:26px;
}

.state-options {
  display:flex;
  gap:4px;
  flex-wrap:wrap;
}

.state-options button {
  border:0;
  border-radius:6px;
  background:transparent;
  color:#aebbd1;
  padding:8px 13px;
}

.state-options button[aria-pressed=true] {
  color:white;
  background:#354258;
}

.preview-controls label {
  display:flex;
  gap:10px;
  align-items:center;
  color:#9faec4;
  font-size:12px;
}

select {
  background:#1d2531;
  color:#e2e9f4;
  border:1px solid #3a4558;
  border-radius:5px;
  padding:7px;
  max-width:220px;
}

.gallery {
  display:grid;
  grid-template-columns:repeat(3,minmax(0,1fr));
  gap:28px 24px;
}

.design-title {
  height:57px;
}

h2 {
  font-size:17px;
  margin:0 0 7px;
  font-weight:600;
}

.design-title p {
  font-size:12px;
  color:#9aa8bd;
  line-height:1.5;
  margin:0;
}

.project-card {
  --ink:#233347;
  --muted:#637082;
  --line:#d9e0e7;
  --accent:#285bd0;
  color:var(--ink);
  position:relative;
  height:246px;
  display:grid;
  grid-template-columns:1fr auto;
  grid-template-rows:42px 1fr 38px 36px;
  grid-template-areas:"identity status" "content content" "primary primary" "utility utility";
  gap:10px;
  padding:20px;
  isolation:isolate;
}

.identity {
  grid-area:identity;
  display:flex;
  gap:12px;
  align-items:center;
  min-width:0;
}

.project-icon {
  display:flex;
  align-items:center;
  justify-content:center;
  flex-shrink:0;
  width:36px;
  height:36px;
}

.identity h3 {
  font-size:17px;
  line-height:1.4;
  font-weight:650;
  overflow:hidden;
  text-overflow:ellipsis;
  white-space:nowrap;
  margin:0;
  min-width:0;
}

.project-status {
  grid-area:status;
  display:flex;
  align-items:center;
  justify-content:flex-end;
  gap:7px;
  font-size:12px;
  white-space:nowrap;
  color:var(--muted);
}

.state-dot {
  width:7px;
  height:7px;
  border:1px solid currentColor;
  border-radius:50%;
  display:inline-block;
}

.running .project-status {
  color:#15764e;
}

.running .state-dot {
  background:currentColor;
  border:0;
}

.failed .project-status,.failed .error-detail {
  color:#b82c3b;
}

.starting .project-status,.stopping .project-status {
  color:#926000;
}

.state-symbol {
  font-size:19px;
  line-height:10px;
}

.state-dot.spinning {
  width:12px;
  height:12px;
  border-width:1.5px;
  border-right-color:transparent;
  animation:spin 1.1s linear infinite;
}

.service-content {
  grid-area:content;
  display:flex;
  align-items:center;
  min-width:0;
}

.address,.error-detail {
  border:0;
  background:transparent;
  color:var(--ink);
  padding:8px 0;
  text-align:left;
  width:100%;
  justify-content:flex-start;
  min-width:0;
}

.address span {
  font-family:Consolas,monospace;
  font-size:13px;
  white-space:nowrap;
}

.address .ui-icon:last-child,.error-detail .ui-icon:last-child {
  margin-left:auto;
}

.pending-copy {
  font-size:12px;
  color:var(--muted);
  margin:0;
}

.error-detail span {
  font-size:12px;
}

.primary-actions {
  grid-area:primary;
  display:flex;
  align-items:center;
  gap:8px;
}

.primary,.stop {
  height:34px;
  border:1px solid var(--line);
  border-radius:6px;
  padding:0 12px;
  background:transparent;
  color:var(--ink);
  white-space:nowrap;
}

.primary {
  background:var(--accent);
  border-color:var(--accent);
  color:white;
}

.utility-actions {
  grid-area:utility;
  display:flex;
  align-items:center;
  gap:4px;
  border-top:1px solid var(--line);
  padding-top:8px;
}

.icon-button {
  width:30px;
  height:30px;
  border:0;
  background:transparent;
  color:var(--muted);
  border-radius:5px;
  flex-shrink:0;
}

.icon-button:hover:not(:disabled) {
  background:color-mix(in srgb,var(--ink) 9%,transparent);
}

.publish {
  margin-left:auto;
  height:30px;
  border:0;
  background:transparent;
  color:var(--muted);
  font-size:12px;
  padding:0 5px;
}

.menu {
  position:absolute;
  z-index:3;
  right:14px;
  bottom:49px;
  background:#fff;
  color:#253143;
  border:1px solid #cbd3df;
  box-shadow:0 8px 30px #0003;
  border-radius:9px;
  padding:6px;
}

.menu button {
  display:flex;
  justify-content:flex-start;
  border:0;
  background:transparent;
  color:inherit;
  padding:9px 12px;
  width:100%;
  font-size:13px;
}

.menu button:hover {
  background:#eef2f8;
}

.preview-note {
  font-size:12px;
  color:#94a3b9;
  margin:24px 0 0;
  line-height:1.8;
}

.toast {
  position:fixed;
  bottom:22px;
  left:50%;
  transform:translateX(-50%);
  background:#e9eff7;
  color:#202d40;
  padding:13px 20px;
  border-radius:8px;
  box-shadow:0 5px 25px #0005;
  z-index:10;
  max-width:90vw;
}

.dialog-backdrop {
  position:fixed;
  inset:0;
  display:grid;
  place-items:center;
  background:#0009;
  z-index:20;
  padding:20px;
}

.dialog {
  background:#242e3d;
  border:1px solid #45546b;
  border-radius:12px;
  max-width:420px;
  padding:24px;
}

.dialog p {
  line-height:1.8;
  color:#c0cede;
}

.dialog button {
  margin-left:auto;
  border:1px solid #64738b;
  border-radius:6px;
  background:#35445c;
  color:white;
  padding:8px 18px;
}

/* Quiet desktop utility: a shared baseline for all controls. */
.native {
  background:#f5f7fa;
  border-radius:13px;
  border:1px solid #fff8;
  grid-template-rows:44px 1fr 42px;
  grid-template-columns:1fr auto;
  grid-template-areas:"identity status" "content content" "utility primary";
  gap:16px;
}

.native .project-icon {
  background:#e5ebf7;
  border-radius:10px;
  color:#315fba;
}

.native .utility-actions {
  border:0;
  padding:0;
  gap:1px;
}

.native .publish {
  margin-left:0;
}

.native .primary-actions {
  justify-content:flex-end;
  gap:5px;
}

.native .primary,.native .stop {
  padding:0 9px;
}

.native .stop span {
  display:none;
}

.native .address {
  background:#e9eef5;
  border-radius:8px;
  padding:12px;
}

.native .service-content {
  align-items:flex-start;
  padding-top:8px;
}

/* The right rail holds every action;
project information has its own field. */
.rail {
  --ink:#e3edf4;
  --muted:#a9beca;
  --line:#415a69;
  --accent:#dcebf2;
  background:#233d4c;
  border:1px solid #527083;
  border-radius:4px;
  grid-template-columns:minmax(0,1fr) 82px;
  grid-template-rows:40px 22px 1fr 38px;
  grid-template-areas:"identity primary" "status primary" "content utility" "content utility";
  gap:8px 20px;
  padding:21px 15px 18px 21px;
}

.rail:after {
  content:"";
  position:absolute;
  right:107px;
  top:0;
  bottom:0;
  border-left:1px solid #ffffff20;
  z-index:-1;
}

.rail .identity {
  gap:8px;
}

.rail .identity h3 {
  font-size:16px;
}

.rail .project-status {
  justify-content:flex-start;
  margin-left:44px;
}

.rail .primary-actions {
  flex-direction:column;
  align-items:stretch;
  gap:5px;
}

.rail .primary,.rail .stop {
  font-size:12px;
  padding:0 5px;
  height:32px;
  flex-shrink:0;
}

.rail .primary {
  color:#173848;
}

.rail .primary .ui-icon {
  display:none;
}

.rail .utility-actions {
  border:0;
  display:grid;
  grid-template-columns:1fr 1fr;
  align-content:end;
  justify-items:center;
  gap:4px;
  padding:0;
}

.rail .publish {
  margin:0;
  grid-column:1/-1;
  grid-row:2;
  width:100%;
}

.rail .more {
  grid-column:2;
  grid-row:3;
}

.rail .address {
  flex-wrap:wrap;
  gap:8px;
  align-self:flex-start;
  padding-top:17px;
}

.rail .address .ui-icon:last-child {
  display:none;
}

.rail .address span {
  font-size:12px;
}

.rail .running,.rail.running .project-status {
  color:#76e0b2;
}

.rail.failed .project-status,.rail.failed .error-detail {
  color:#ffacb2;
}

.rail.starting .project-status,.rail.stopping .project-status {
  color:#f4cf83;
}

/* Desktop launcher: the project icon is the focal point, not blank metadata. */
.launcher {
  --ink:#292043;
  --muted:#706185;
  --line:#d9cee8;
  --accent:#65449b;
  background:#eee7f5;
  border-radius:22px;
  grid-template-columns:1fr;
  grid-template-rows:20px 58px 30px 34px 32px;
  grid-template-areas:"status" "identity" "content" "primary" "utility";
  gap:6px;
  padding:13px 20px;
}

.launcher .project-status {
  justify-content:center;
  font-size:11px;
}

.launcher .identity {
  flex-direction:column;
  gap:3px;
  justify-content:center;
}

.launcher .project-icon {
  height:28px;
  width:28px;
  color:#7952ad;
}

.launcher .identity h3 {
  font-size:18px;
  max-width:100%;
  text-align:center;
}

.launcher .service-content {
  justify-content:center;
}

.launcher .address {
  width:auto;
  gap:9px;
  justify-content:center;
}

.launcher .address .ui-icon {
  display:none;
}

.launcher .address span {
  font-family:inherit;
  font-size:12px;
  color:var(--muted);
}

.launcher .primary-actions {
  justify-content:center;
}

.launcher .primary {
  border-radius:18px;
  min-width:100px;
}

.launcher .stop {
  border-radius:18px;
}

.launcher .utility-actions {
  border:0;
  padding:0;
}

.launcher .error-detail {
  justify-content:center;
}

.launcher .error-detail .ui-icon:last-child {
  margin-left:0;
}

/* Terminal: use only real states and addresses, never fabricated telemetry. */
.terminal {
  --ink:#d1dfeb;
  --muted:#8fa8bb;
  --line:#344858;
  --accent:#3b617c;
  background:#17242e;
  border:1px solid #486275;
  border-radius:0;
  grid-template-rows:39px 1fr 34px 31px;
  gap:12px;
  padding:14px 18px;
}

.terminal .identity {
  gap:9px;
}

.terminal .identity h3 {
  font-family:Consolas,"Microsoft YaHei UI",monospace;
  font-size:16px;
  font-weight:500;
}

.terminal .project-icon {
  width:24px;
  height:24px;
}

.terminal .project-icon .ui-icon {
  width:18px;
  height:18px;
}

.terminal .identity,.terminal .project-status {
  border-bottom:1px solid var(--line);
  padding-bottom:10px;
}

.terminal .address span {
  font-size:14px;
  color:#a3d5e9;
}

.terminal .address:before {
  content:">";
  font:16px Consolas;
  color:#8fa8bb;
}

.terminal .address>.ui-icon:first-child {
  display:none;
}

.terminal .primary,.terminal .stop {
  border-radius:0;
}

.terminal .primary {
  background:transparent;
  border-color:#7c9fb8;
}

.terminal .running,.terminal.running .project-status {
  color:#8ee0b6;
}

.terminal.failed .project-status,.terminal.failed .error-detail {
  color:#ff9ca9;
}

.terminal.starting .project-status,.terminal.stopping .project-status {
  color:#f2ce83;
}

/* File-tab silhouette relates directly to a local project. */
.folder {
  --ink:#3e3a33;
  --muted:#746e62;
  --line:#d4c9b5;
  --accent:#625843;
  background:#e9e1d1;
  border-radius:0 13px 13px 13px;
  border:1px solid #d4c9b5;
  grid-template-rows:42px 1fr 34px 32px;
  gap:10px;
  padding:17px 20px;
}

.folder:before {
  content:"";
  position:absolute;
  left:-1px;
  top:-8px;
  width:42%;
  height:9px;
  background:#e9e1d1;
  border:1px solid #d4c9b5;
  border-bottom:0;
  border-radius:7px 9px 0 0;
}

.folder .project-icon {
  background:#f8f3e9;
  border:1px solid #d4c9b5;
  border-radius:4px;
  color:#7b6d50;
}

.folder .primary-actions {
  justify-content:flex-end;
}

.folder .primary {
  background:transparent;
  color:var(--ink);
  border-color:#a69a83;
}

.folder .address {
  border-block:1px solid #cfc3ae;
  padding:12px 0;
}

.folder .utility-actions {
  border-top:0;
  padding:0;
}

.folder .service-content {
  align-items:center;
}

.folder .project-status {
  font-size:11px;
}

/* Two material zones: identity above, all controls in a light tray below. */
.split {
  --ink:#f3f3ff;
  --muted:#c3cae7;
  --line:#414f86;
  --accent:#364b8d;
  background:#2c3970;
  border:1px solid #52639c;
  border-radius:11px;
  grid-template-rows:40px 1fr 36px 32px;
  grid-template-areas:"identity status" "content content" "primary primary" "utility utility";
  padding:19px 20px 10px;
  gap:10px;
  overflow:visible;
}

.split:before {
  content:"";
  position:absolute;
  bottom:0;
  left:0;
  right:0;
  height:96px;
  background:#e6eaf4;
  border-radius:0 0 10px 10px;
  z-index:-1;
}

.split .identity h3 {
  font-size:19px;
}

.split .project-icon {
  color:#e5eaff;
}

.split .primary-actions {
  justify-content:space-between;
  padding-top:5px;
}

.split .primary {
  min-width:100px;
}

.split .stop {
  color:#364466;
  border-color:#a4b0c9;
}

.split .utility-actions {
  border:0;
  padding-top:0;
  --muted:#586784;
}

.split .service-content {
  align-items:flex-start;
  padding-top:3px;
  padding-bottom:9px;
}

.split .address span {
  color:#e3e8ff;
}

.split.running .project-status {
  color:#a0e6c6;
}

.split.failed .project-status,.split.failed .error-detail {
  color:#ffb8c0;
}

.split.starting .project-status,.split.stopping .project-status {
  color:#ffe09b;
}

@keyframes spin {
  to {
    transform:rotate(360deg);
  }
}

@media(prefers-reduced-motion:reduce) {
  .state-dot.spinning {
    animation:none;
  }
}

@media(min-width:1151px) and (max-width:1350px) {
  main {
    padding-inline:24px;
  }
  .gallery {
    gap:26px 18px;
  }
  .project-card {
    padding-inline:15px;
  }
  .native .publish span {
    display:none;
  }
  .native .identity h3 {
    font-size:15px;
  }
  .rail {
    grid-template-columns:minmax(0,1fr) 70px;
    column-gap:12px;
  }
  .rail:after {
    right:94px;
  }
  .rail .identity h3 {
    font-size:14px;
  }
}

@media(max-width:1150px) {
  .gallery {
    grid-template-columns:repeat(2,minmax(0,1fr));
  }
  main {
    max-width:1000px;
    padding:25px;
  }
  .preview-controls {
    align-items:flex-start;
    flex-direction:column;
  }
  .page-head p {
    max-width:220px;
  }
  .rail .address span {
    font-size:13px;
  }
}

@media(max-width:650px) {
  main {
    padding:20px 16px;
  }
  .page-head {
    display:block;
  }
  .page-head p {
    margin-bottom:15px;
    max-width:none;
  }
  h1 {
    font-size:24px;
    margin-bottom:12px;
  }
  .gallery {
    grid-template-columns:minmax(0,1fr);
    gap:26px;
  }
  .design-title {
    height:auto;
    margin-bottom:15px;
  }
  .project-card {
    height:246px;
  }
  .state-options button {
    padding:8px 11px;
  }
  .preview-controls label {
    flex-wrap:wrap;
  }
  .native .publish span {
    display:none;
  }
  .native .primary {
    padding-inline:9px;
  }
}
</style>
