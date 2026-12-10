<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import AppCard from '../../src/components/AppCard.vue'
import UiIcon from '../../src/components/UiIcon.vue'
import { getCardVisualStyle } from '../../src/utils/cardColors'
import type { AppView } from '../../src/types'

const props = defineProps<{ app: AppView; variant: string }>()
const emit = defineEmits<{
  (event: 'start' | 'stop' | 'restart'): void
  (event: 'feedback', message: string): void
}>()
const stopped = computed(() => props.app.status === 'stopped')
const visualStyle = computed(() => getCardVisualStyle(props.app.cardColor, stopped.value))
const menuOpen = ref(false)
const menuTrigger = ref<HTMLButtonElement | null>(null)
const menuPanel = ref<HTMLElement | null>(null)

async function toggleMenu() {
  menuOpen.value = !menuOpen.value
  if (menuOpen.value) {
    await nextTick()
    menuPanel.value?.querySelector('button')?.focus()
  }
}
function closeMenu(restoreFocus = false) {
  menuOpen.value = false
  if (restoreFocus) menuTrigger.value?.focus()
}
function onMenuFocusOut(event: FocusEvent) {
  if (!(event.currentTarget as HTMLElement).contains(event.relatedTarget as Node)) closeMenu()
}
function feedback(action: string) {
  emit('feedback', `演示：${action}，未操作真实项目。`)
}
</script>

<template>
  <div class="preview-card" :class="{ 'is-stopped': stopped }" :style="visualStyle">
    <AppCard
      :app="app" :groups="[]"
      @start="emit('start')" @stop="emit('stop')" @restart="emit('restart')"
      @log="feedback('查看记录')" @open-dir="feedback('打开项目文件夹')"
      @open-url="feedback('打开页面')" @release="feedback('打开发布面板')"
      @rename="feedback('修改项目名称')" @delete="feedback('移除项目')"
      @set-color="feedback('设置卡片颜色')" @move-group="feedback('移动分组')"
    />

    <div v-if="stopped" :class="['stopped-body', variant]" @keydown.esc.stop.prevent="closeMenu(true)">
      <button class="launch-button press-feedback" @click="closeMenu(); emit('start')">
        <span class="launch-symbol"><UiIcon :name="variant === 'stage' ? 'arrow-right' : 'play'" :size="26" /></span>
        <span class="launch-label">启动项目</span>
        <UiIcon v-if="variant === 'wide'" class="launch-arrow" name="arrow-right" :size="16" />
      </button>
      <div class="idle-tools">
        <button class="tool folder-tool press-feedback" aria-label="打开项目文件夹" title="打开项目文件夹" @click="feedback('打开项目文件夹')"><UiIcon name="folder" :size="18" /><span>项目文件夹</span></button>
        <button class="tool log-tool press-feedback" aria-label="查看记录" title="查看记录" @click="feedback('查看记录')"><UiIcon name="log" :size="18" /><span>查看记录</span></button>
        <button class="tool publish-tool press-feedback" aria-label="发布" title="发布" @click="feedback('打开发布面板')"><UiIcon name="upload" :size="17" /><span>发布</span></button>
        <div class="more-wrap" @focusout="onMenuFocusOut">
          <button ref="menuTrigger" class="tool more-tool press-feedback" aria-label="更多操作" title="更多操作" :aria-expanded="menuOpen" :aria-controls="app.id + '-preview-menu'" @click="toggleMenu"><UiIcon name="more-vertical" :size="18" /><span>更多</span></button>
          <div v-if="menuOpen" :id="app.id + '-preview-menu'" ref="menuPanel" class="idle-menu">
            <button @click="feedback('复制项目路径'); closeMenu(true)"><UiIcon name="copy" />复制项目路径</button>
            <button @click="feedback('打开项目设置'); closeMenu(true)"><UiIcon name="settings" />项目设置</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.preview-card {
  position: relative;
  height: 251px;
  min-width: 0;
  color: var(--card-fg, var(--text));
  --idle-tint: color-mix(in srgb, var(--card-fg, var(--text)) 5%, transparent);
  --idle-hover: color-mix(in srgb, var(--card-fg, var(--text)) 10%, transparent);
  --idle-accent: var(--card-action-bg, #2f68cb);
  --idle-accent-text: var(--card-action-fg, #fff);
}
.preview-card :deep(.card) { height: 100%; }
.preview-card.is-stopped :deep(.meta),
.preview-card.is-stopped :deep(.actions) { display: none; }
/* Preserve the production header and shell; only the stopped body is replaced. */
.stopped-body {
  position: absolute;
  inset: 78px 18px 10px;
  display: grid;
  grid-template-rows: minmax(0, 1fr) 32px;
  gap: 8px;
}
.stopped-body button {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: inherit;
  background: transparent;
  border: 1px solid transparent;
  transition: none;
}
.stopped-body button:focus-visible {
  outline: 2px solid var(--card-fg, #93bfff);
  outline-offset: 3px;
}
.launch-button { padding: 0; min-width: 0; }
.launch-label { font-size: 15px; font-weight: 550; }
.launch-symbol { display: inline-flex; align-items: center; justify-content: center; }
.launch-symbol .ui-icon { transform: translateX(1px); }
.idle-tools { display: flex; align-items: center; gap: 5px; min-width: 0; }
.tool { min-width: 32px; min-height: 32px; padding: 5px; border-radius: 6px; }
.tool span { display: none; }
.tool.publish-tool { margin-left: auto; padding: 5px 9px 5px 7px; }
.publish-tool span { display: inline; font-size: 12px; }
.more-wrap { position: relative; }
.idle-tools .tool { color: var(--card-muted, var(--text-dim)); }
.idle-menu {
  position: absolute;
  bottom: 39px;
  right: 0;
  width: 170px;
  z-index: 5;
  padding: 6px;
  background: var(--bg-elev);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 8px;
  box-shadow: 0 8px 24px #0003;
  max-height: 220px;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.idle-menu button { width: 100%; justify-content: flex-start; padding: 9px; font-size: 12px; }

/* A quiet outline gives the launch control presence without a solid block. */
.orb .launch-button {
  flex-direction: column;
  justify-self: center;
  align-self: center;
  gap: 10px;
  padding: 3px 20px;
}
.orb .launch-symbol {
  width: 58px;
  height: 58px;
  border: 1px solid var(--card-border, #3b424e);
  border-radius: 50%;
  background: var(--idle-tint);
  box-shadow: inset 0 1px 0 #ffffff06;
}
.orb .launch-symbol .ui-icon { width: 19px; height: 19px; fill: currentColor; }
.orb .launch-label { font-size: 12px; color: var(--card-muted, var(--text-dim)); font-weight: 400; }

/* The small play key anchors a horizontal, readable command. */
.wide .launch-button {
  width: min(100%, 280px);
  height: 54px;
  align-self: center;
  justify-self: center;
  justify-content: flex-start;
  gap: 12px;
  padding: 8px 14px 8px 9px;
  border: 1px solid var(--card-border, #343a45);
  border-radius: 10px;
  background: var(--idle-tint);
}
.wide .launch-symbol {
  width: 34px;
  height: 34px;
  border-radius: 5px;
  background: var(--card-fg, #e4e9f0);
  color: var(--card-bg, #14171d);
}
.wide .launch-symbol .ui-icon { width: 15px; height: 15px; fill: currentColor; }
.wide .launch-label { font-size: 14px; font-weight: 500; }
.wide .launch-arrow { margin-left: auto; color: var(--card-muted, var(--text-dim)); }

/* Three parallel shortcuts; only launch receives a filled key. */
.split {
  grid-template-columns: repeat(3, minmax(0, 1fr));
  grid-template-rows: minmax(0, 1fr) 32px;
  gap: 6px;
}
.split .idle-tools { display: contents; }
.split .launch-button { grid-column: 1; grid-row: 1; }
.split .folder-tool { grid-column: 2; grid-row: 1; }
.split .log-tool { grid-column: 3; grid-row: 1; }
.split .launch-button, .split .folder-tool, .split .log-tool {
  flex-direction: column;
  align-self: center;
  gap: 12px;
  padding: 8px 0;
}
.split .launch-symbol {
  width: 42px;
  height: 42px;
  border-radius: 12px;
  background: var(--card-fg, #e4e9f0);
  color: var(--card-bg, #14171d);
}
.split .launch-symbol .ui-icon { width: 17px; height: 17px; fill: currentColor; }
.split .folder-tool > .ui-icon, .split .log-tool > .ui-icon { height: 42px; width: 23px; }
.split .launch-label, .split .tool span { display: inline; font-size: 12px; font-weight: 400; }
.split .publish-tool { grid-column: 1 / 3; grid-row: 2; margin: 0; justify-self: start; }
.split .more-wrap { grid-column: 3; grid-row: 2; justify-self: end; }
.split .more-tool span { display: none; }

/* Typography itself is the affordance; no inset box is needed. */
.stage .launch-button {
  align-self: center;
  justify-content: space-between;
  padding: 16px 20px;
  margin: 0 4px;
  border-radius: 6px;
}
.stage .launch-label { font-size: 25px; font-weight: 400; letter-spacing: 1px; order: -1; }
.stage .launch-symbol { color: var(--card-muted, var(--text-dim)); }
.stage .launch-symbol .ui-icon { width: 27px; height: 27px; stroke-width: 1.4px; }

/* A single bottom dock leaves the project identity visually dominant. */
.tray {
  inset: auto 18px 19px;
  height: 58px;
  grid-template-columns: 108px minmax(0, 1fr);
  grid-template-rows: 1fr;
  align-items: center;
  gap: 12px;
  border-top: 1px solid var(--card-border, var(--border));
  padding-top: 14px;
}
.tray .launch-button {
  height: 38px;
  padding: 0 9px;
  gap: 8px;
  border: 1px solid var(--card-border, #414955);
  border-radius: 7px;
  background: var(--idle-tint);
}
.tray .launch-label { font-size: 13px; font-weight: 500; }
.tray .launch-symbol .ui-icon { width: 14px; height: 14px; }
.tray .idle-tools { justify-content: flex-end; gap: 2px; }
.tray .publish-tool { margin: 0; padding: 5px; }
.tray .publish-tool span { display: none; }

/* A distinct launch key with the useful folder action adjacent. */
.rail {
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  grid-template-rows: minmax(0, 1fr) 32px;
  gap: 6px 18px;
}
.rail .idle-tools { display: contents; }
.rail .launch-button {
  grid-column: 1;
  grid-row: 1;
  flex-direction: column;
  justify-self: center;
  align-self: center;
  width: 104px;
  height: 85px;
  gap: 10px;
  border-radius: 15px;
  border: 1px solid var(--card-border, #373e49);
  background: var(--idle-tint);
}
.rail .launch-symbol .ui-icon { width: 22px; height: 22px; }
.rail .launch-label { font-size: 12px; font-weight: 400; }
.rail .folder-tool {
  grid-column: 2;
  grid-row: 1;
  align-self: center;
  justify-self: center;
  flex-direction: column;
  width: 104px;
  height: 85px;
  gap: 13px;
}
.rail .folder-tool .ui-icon { width: 25px; height: 25px; }
.rail .folder-tool span { display: inline; font-size: 12px; }
.rail .log-tool { grid-column: 1; grid-row: 2; justify-self: start; }
.rail .publish-tool { grid-column: 2; grid-row: 2; margin: 0 34px 0 0; justify-self: end; }
.rail .more-wrap { grid-column: 2; grid-row: 2; justify-self: end; }

@media (hover: hover) and (pointer: fine) {
  .stopped-body .tool:hover, .idle-menu button:hover { background: var(--idle-hover); border-color: transparent; }
  .orb .launch-button:hover { background: transparent; border-color: transparent; }
  .orb .launch-button:hover .launch-symbol { border-color: var(--card-muted, #a8b5c8); background: var(--idle-hover); }
  .wide .launch-button:hover, .rail .launch-button:hover, .tray .launch-button:hover { background: var(--idle-hover); border-color: var(--card-muted, #a8b5c8); }
  .split .launch-button:hover, .stage .launch-button:hover { background: var(--idle-tint); border-color: transparent; }
}
/* Pointer feedback only; keyboard actions and reduced-motion remain immediate. */
@media (prefers-reduced-motion: no-preference) {
  .press-feedback:not(:focus-visible) { transition: transform 150ms ease-out; }
  .press-feedback:not(:disabled):not(:focus-visible):active { transform: scale(.96); }
}
@media (prefers-reduced-motion: reduce) {
  .preview-card :deep(.status-dot), .preview-card :deep(.startup-wake) { animation: none; }
}
@media (hover: none) {
  .stopped-body button:hover { background: transparent; border-color: transparent; }
  .stopped-body.wide .launch-button:hover,
  .stopped-body.tray .launch-button:hover,
  .stopped-body.rail .launch-button:hover { background: var(--idle-tint); border-color: var(--card-border, #343a45); }
}
@media (max-width: 480px) {
  .stopped-body { left: 14px; right: 14px; }
  .tray { gap: 7px; grid-template-columns: 105px minmax(0, 1fr); }
}
</style>
