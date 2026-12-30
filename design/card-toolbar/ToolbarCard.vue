<script setup lang="ts">
import { computed } from 'vue'
import UiIcon from '@/components/UiIcon.vue'
import ProjectLogo from '@/components/ProjectLogo.vue'

const props = defineProps<{
  project: 'runDock' | 'localPlay'
  variant: 'primary' | 'plain' | 'framed'
  publish?: 'outline' | 'tint' | 'solid'
  links: { name: string; icon: string }[]
  managed: boolean
  compact: boolean
}>()
const emit = defineEmits<{ preview: [action: string] }>()
const running = computed(() => props.project === 'runDock')
const menuId = computed(() => `tools-${props.publish ?? props.variant}-${props.project}`)
const services = [
  { port: 17656, label: 'http://127.0.0.1:17656/' },
  { port: 17655, label: '无网页入口' },
]
</script>

<template>
  <article :aria-label="project" :class="[variant, running ? 'running' : 'idle', { compact, managed }]">
    <template v-if="!compact">
      <div class="grip" aria-hidden="true"><UiIcon name="more-vertical" :size="16" /></div>
      <template v-if="running">
        <div class="title">
          <ProjectLogo src="/design/project-icons/assets/rundock.png" />
          <h3>{{ project }}</h3>
          <span class="state">运行中</span>
        </div>
        <div class="services">
          <div v-for="service in services" :key="service.port" class="address">
            <UiIcon name="help" :size="15" />
            <span>{{ service.label }}</span>
            <code>:{{ service.port }}</code>
          </div>
        </div>
        <div class="notice">
          <UiIcon :name="managed ? 'check-circle' : 'server'" :size="15" />
          {{ managed ? '项目由 RunDock 管理，可以停止或重启。' : '项目正在运行，当前仅监测。点击“重启”查看接管方案。' }}
        </div>
      </template>
      <template v-else>
        <div class="title"><code>v1.2.29</code><span class="state">已停止</span></div>
        <div class="stage">
          <ProjectLogo src="/design/project-icons/assets/localplay.png" variant="stage" />
          <h3>{{ project }}</h3>
        </div>
        <div class="pills" aria-label="链接" role="group">
          <button v-for="link in links" :key="link.name" @click="emit('preview', link.name)">
            <UiIcon :name="link.icon" :size="13" />{{ link.name }}
          </button>
        </div>
      </template>
    </template>
    <footer :class="{ 'with-publish': publish }" :style="{ '--count': links.length + (publish ? 2 : 3) }">
      <div class="actions">
        <button v-if="running && managed" @click="emit('preview', '停止')">停止</button>
        <button v-if="running" @click="emit('preview', '重启')">重启</button>
        <button v-else @click="emit('preview', '启动')">启动</button>
      </div>
      <div v-if="running" class="links" role="group" aria-label="链接">
        <button v-for="link in links" :key="link.name" :aria-label="link.name" @click="emit('preview', link.name)">
          <UiIcon :name="link.icon" :size="17" />
        </button>
      </div>
      <div class="tools" role="group" aria-label="项目工具">
        <button aria-label="打开项目文件夹" @click="emit('preview', '打开项目文件夹')">
          <UiIcon name="folder" :size="17" />
        </button>
        <button v-if="publish" class="publish" :class="publish" @click="emit('preview', '发布')">发布</button>
        <button v-else aria-label="发布" @click="emit('preview', '发布')">
          <UiIcon name="upload" :size="17" />
        </button>
        <button :popovertarget="menuId" aria-label="更多操作"><UiIcon name="more-vertical" :size="17" /></button>
      </div>
    </footer>
    <div :id="menuId" popover class="more-menu">
      <button :popovertarget="menuId" popovertargetaction="hide" @click="emit('preview', '查看日志')">
        <UiIcon name="log" :size="15" />查看日志
      </button>
    </div>
  </article>
</template>

<style scoped>
article {
  --line: rgb(255 255 255 / 15%);
  --card-panel: rgb(0 0 0 / 15%);
  container-type: inline-size;
  position: relative;
  display: flex;
  flex-direction: column;
  min-width: 0;
  height: 258px;
  padding: 26px 16px 14px;
  color: #f1f5fb;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: #1e293b;
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 6%);
}
.idle { background: radial-gradient(88% 68% at 50% 16%, #303744, transparent 72%), #11141b; }
.grip { position: absolute; inset: 4px 0 auto; display: flex; justify-content: center; color: #98a4b7; }
.grip svg { transform: rotate(90deg); }
.title, .state, .address, .notice, .pills, footer, footer > div, article button { display: flex; align-items: center; }
.title { gap: 10px; }
h3 { margin: 0; font-size: 16px; line-height: 22px; font-weight: 600; }
.title code { font-size: 12px; color: var(--text-dim); }
.state { margin-left: auto; gap: 9px; color: #c7d1df; font-size: 12px; }
.state::before { content: ''; width: 8px; height: 8px; border: 1px solid currentColor; border-radius: 50%; box-sizing: border-box; }
.running .state::before { background: var(--green); border-color: var(--green); }
.services { display: grid; gap: 6px; padding: 9px 11px; background: var(--card-panel); border: 1px solid rgb(255 255 255 / 8%); border-radius: 10px; margin-top: 14px; }
.address { gap: 9px; font: 12px/18px 'Cascadia Code', Consolas, monospace; }
.address svg { opacity: 0.5; }
.address span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.address span::before { content: ''; display: inline-block; vertical-align: 2px; background: #ffe18c; width: 5px; height: 5px; margin-right: 7px; border-radius: 50%; }
.address code { margin-left: auto; color: #d2dbe8; }
.notice { flex: 1; gap: 8px; color: #cbd5e1; font-size: 12px; line-height: 1.5; }
.stage { flex: 1; display: flex; align-items: center; justify-content: center; flex-direction: column; gap: 8px; padding-bottom: 10px; }
.pills { justify-content: center; gap: 5px; margin: 0 0 15px; }
article button {
  position: relative;
  justify-content: center;
  padding: 0;
  background: transparent;
  color: inherit;
  border: 1px solid transparent;
  border-radius: 8px;
  transition: background-color 120ms ease-out, color 120ms ease-out;
  -webkit-tap-highlight-color: transparent;
}
.pills button { font-size: 12px; gap: 5px; padding: 5px 8px; border-radius: 16px; background: rgb(255 255 255 / 6%); border-color: var(--line); white-space: nowrap; }
footer {
  /* Use the same icon width for both rows, including the overflow button. */
  --reserved: 66px;
  --gap: 3px;
  --separation: 7px;
  --publish-width: 0px;
  --free: calc(100cqi - var(--reserved) - var(--publish-width) - 2 * var(--separation) - (var(--count) - 2) * var(--gap));
  --target: clamp(24px, var(--free) / var(--count), 34px);
  margin-top: auto;
  justify-content: flex-end;
}
footer.with-publish { --publish-size: 58px; --publish-width: calc(var(--publish-size) + var(--gap)); }
.tools .publish { width: var(--publish-size); height: 34px; font-size: 13px; font-weight: 600; white-space: nowrap; }
.publish.outline { color: #99c4ff; border-color: #609af6; }
.publish.tint { color: #aacfff; background: rgb(80 143 255 / 22%); }
.publish.solid { color: white; background: #3068c9; }
.managed footer { --reserved: 119px; }
.running footer { border-top: 1px solid var(--line); padding-top: 11px; }
footer > div { gap: var(--gap); }
footer button { width: var(--target); height: var(--target); color: #cdd6e2; }
.actions { margin-right: auto; padding-right: 8px; }
.actions button { width: auto; height: 34px; padding-inline: 14px; color: #f8fafc; font-size: 13px; font-weight: 500; white-space: nowrap; }
.managed .actions button { padding-inline: 12px; }
.idle .actions, .idle .actions button { flex: 1; }
.links { margin-right: var(--separation); padding-right: var(--separation); position: relative; }
.links::after { content: ''; position: absolute; right: 0; width: 1px; height: 20px; background: rgb(255 255 255 / 20%); }
.links button { color: #f0f5ff; }
.primary .actions button, .framed footer button { background: rgb(255 255 255 / 5%); border-color: rgb(255 255 255 / 17%); }
.idle:not(.plain) .actions button { background: rgb(255 255 255 / 10%); }
.idle.plain .actions button { flex: none; }
.compact { height: 74px; padding-block: 0; justify-content: center; }
.compact footer { border: 0; padding: 0; margin: 0; }
footer button[aria-label]::after {
  content: attr(aria-label);
  position: absolute;
  bottom: calc(100% + 7px);
  z-index: 2;
  width: max-content;
  white-space: nowrap;
  font-size: 12px;
  line-height: 1.5;
  color: #f5f7fa;
  background: #0b0d10;
  border: 1px solid var(--border);
  border-radius: 6px;
  box-shadow: var(--shadow);
  padding: 4px 8px;
  opacity: 0;
  visibility: hidden;
  pointer-events: none;
  transition: opacity 100ms ease-out;
}
.tools button:last-child::after { right: 0; }
.more-menu {
  padding: 5px;
  color: var(--text);
  background: var(--bg-elev);
  border: 1px solid var(--border);
  border-radius: 9px;
  box-shadow: var(--shadow);
}
@supports (position-area: top span-left) {
  .more-menu {
    inset: auto;
    position-area: top span-left;
    position-try-fallbacks: flip-block;
    justify-self: end;
    margin: 0 0 6px;
  }
}
.more-menu button { gap: 9px; justify-content: flex-start; width: 144px; padding: 8px; border-radius: 5px; }
article:has(.more-menu:popover-open) .tools button[popovertarget]::after { display: none; }
footer button[aria-label]:focus-visible::after { opacity: 1; visibility: visible; }
@media (hover: hover) and (pointer: fine) {
  article button:enabled:hover { background: rgb(255 255 255 / 13%); color: #fff; }
  .publish.outline:enabled:hover { background: rgb(80 143 255 / 14%); }
  .publish.tint:enabled:hover { background: rgb(80 143 255 / 34%); }
  .publish.solid:enabled:hover { background: #346fda; }
  footer button[aria-label]:hover::after { opacity: 1; visibility: visible; }
}
@media (prefers-reduced-motion: no-preference) {
  article button { transition-property: background-color, color, transform; transition-duration: 120ms, 120ms, 150ms; }
  article button:active:not(:focus-visible) { transform: scale(0.96); }
}
@container (max-width: 382px) {
  footer { --gap: 2px; --separation: 6px; }
  .managed footer { --reserved: 110px; }
  .managed .actions button { padding-inline: 10px; }
}
@container (max-width: 348px) {
  footer.with-publish { --publish-size: 46px; }
  .managed footer { --reserved: 85px; }
  .managed .actions button { padding-inline: 5px; }
  .actions { padding-right: 4px; }
  .pills button { padding-inline: 5px; gap: 3px; }
}
@container (max-width: 307px) {
  footer.with-publish { --publish-size: 40px; }
  footer, .managed footer { --reserved: 75px; --gap: 1px; --separation: 4px; }
  .actions button, .managed .actions button { padding-inline: 3px; }
  .pills { gap: 3px; }
  .pills button { font-size: 11px; }
}
@container (max-width: 280px) {
  .managed .actions button { padding-inline: 2px; font-size: 12px; }
  .actions { padding-right: 3px; }
}
@media (max-height: 780px) and (min-width: 1011px) {
  article:not(.compact) { height: 244px; }
}
@media (max-width: 350px) {
  article { padding-inline: 10px; }
}
</style>
