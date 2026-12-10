<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import UiIcon from '../../src/components/UiIcon.vue'
import DemoGrip from '../project-icons/DemoGrip.vue'
import BrandLabel from '../card-status/BrandLabel.vue'
import { getCardVisualStyle } from '../../src/utils/cardColors'
import { type State } from '../card-status/data'

export type ContentKind = 'description' | 'note' | 'links' | 'activity' | 'version' | 'summary'
const props = defineProps<{ kind: ContentKind; state: State; surface: string }>()
const emit = defineEmits<{ (event: 'feedback', text: string): void }>()
const current = ref<State>(props.state)
const more = ref(false)
const busy = computed(() => ['starting', 'stopping'].includes(current.value))
const style = computed(() => getCardVisualStyle(props.surface))
const recentEvents = computed(() => current.value === 'running'
  ? [{ time: '14:32', text: '服务已就绪', icon: 'check' }, { time: '14:31', text: '手动启动', icon: 'play' }]
  : [{ time: '14:26', text: '手动停止', icon: 'square' }, { time: '14:05', text: '导出运行记录', icon: 'log' }])
let transition: ReturnType<typeof setTimeout> | undefined

function clearTransition() {
  if (transition) clearTimeout(transition)
  transition = undefined
}
watch(() => props.state, state => { clearTransition(); current.value = state; more.value = false })
onBeforeUnmount(clearTransition)

function preview(action: string) {
  more.value = false
  emit('feedback', `演示：${action}。未操作真实项目。`)
}
function start() {
  clearTransition()
  current.value = 'starting'
  transition = setTimeout(() => {
    current.value = 'running'
    transition = undefined
    emit('feedback', '演示启动完成，地址仅用于展示。未启动真实项目。')
  }, 1200)
  emit('feedback', '演示启动中，稍后显示服务地址。未启动真实项目。')
}
function stop() {
  clearTransition()
  current.value = 'stopping'
  transition = setTimeout(() => {
    current.value = 'stopped'
    transition = undefined
    emit('feedback', '演示停止完成。未停止真实项目。')
  }, 900)
  emit('feedback', '演示停止中。未停止真实项目。')
}
</script>

<template>
  <article class="content-card" :class="[`state-${current}`, `content-${kind}`]" :style="style" :aria-label="`collector · ${kind}`" @keydown.esc="more = false">
    <DemoGrip @click="preview('拖动项目')" />
    <header class="card-head">
      <UiIcon class="project-icon" name="grid" :size="22" />
      <h3>collector</h3>
      <BrandLabel variant="apple-solid" :state="current" />
    </header>

    <div class="content-area">
      <button v-if="current === 'running'" class="service-line" @click="preview('打开示例地址')"><UiIcon name="globe" :size="14" /><span>http://127.0.0.1:17680</span><UiIcon name="external-link" :size="12" /></button>
      <div v-else-if="busy" class="busy-line" role="status"><span class="busy-mark"></span>{{ current === 'starting' ? '等待服务就绪…' : '等待进程退出…' }}</div>

      <div v-if="current === 'failed'" class="failure-content">
        <UiIcon name="alert-circle" :size="20" />
        <div><strong>端口 17680 被占用</strong><p>本次启动未完成</p><button @click="preview('查看失败原因')">查看错误记录 <UiIcon name="arrow-right" :size="13" /></button></div>
      </div>
      <template v-else>
        <div v-if="kind === 'description'" class="description-content">
          <p>把收藏的内容，<br /><strong>整理成自己的资料库。</strong></p>
          <span>分类整理<span aria-hidden="true"> / </span>全文检索<span aria-hidden="true"> / </span>导出</span>
        </div>

        <div v-else-if="kind === 'note'" class="note-content">
          <div class="note-heading"><UiIcon name="edit" :size="14" /><span>我的备注</span></div>
          <p>只归档已确认的收藏内容。<br />导出时保留原图与来源链接。</p>
        </div>

        <div v-else-if="kind === 'links'" class="links-content">
          <button :disabled="current !== 'running'" @click="preview('打开手动配置的资料库入口')"><UiIcon name="folder" :size="20" /><span>资料库<small>浏览与检索收藏</small></span><UiIcon name="external-link" :size="13" /></button>
          <button :disabled="current !== 'running'" @click="preview('打开手动配置的同步设置入口')"><UiIcon name="settings" :size="20" /><span>同步设置<small>账户与同步范围</small></span><UiIcon name="external-link" :size="13" /></button>
          <span v-if="current === 'stopped'" class="link-hint">启动后可访问</span>
        </div>

        <div v-else-if="kind === 'activity'" class="activity-content">
          <div v-for="event in recentEvents" :key="event.time" class="event-row"><time>{{ event.time }}</time><span class="event-icon"><UiIcon :name="event.icon" :size="13" /></span><span>{{ event.text }}</span></div>
          <button class="text-action" @click="preview('查看全部运行记录')">全部记录 <UiIcon name="arrow-right" :size="12" /></button>
        </div>

        <div v-else-if="kind === 'version'" class="version-content">
          <div class="version-heading"><strong>v1.4.2</strong><span>10 月 12 日更新</span></div>
          <p>新增收藏分组<br />支持批量导出原图</p>
          <button class="text-action" @click="preview('查看项目提供的更新说明')">更新说明 <UiIcon name="arrow-right" :size="12" /></button>
        </div>

        <div v-else class="summary-content">
          <div class="summary-values"><div><strong>1,280</strong><span>已归档</span></div><div><strong>24</strong><span>待整理</span></div></div>
          <span class="summary-caption">{{ current === 'running' ? '项目数据 · 14:32 更新' : '上次同步数据 · 14:26' }}</span>
        </div>
      </template>
    </div>

    <footer class="card-footer">
      <div class="run-actions">
        <template v-if="current === 'running'"><button @click="stop"><UiIcon name="square" :size="14" />停止</button><button @click="start"><UiIcon name="refresh" :size="14" />重启</button></template>
        <button v-else :disabled="busy" @click="start"><UiIcon :name="current === 'failed' ? 'refresh' : 'play'" :size="14" />{{ busy ? '等待结果' : current === 'failed' ? '重新启动' : '启动' }}</button>
        <button class="release" :disabled="busy" @click="preview('发布')"><UiIcon name="upload" :size="14" />发布</button>
      </div>
      <div class="utility-actions">
        <button aria-label="查看记录" @click="preview('查看记录')"><UiIcon name="log" /></button>
        <button aria-label="打开页面" :disabled="current !== 'running'" @click="preview('打开页面')"><UiIcon name="external-link" /></button>
        <button aria-label="打开文件夹" @click="preview('打开文件夹')"><UiIcon name="folder" /></button>
        <div class="more-wrap"><button aria-label="更多操作" :aria-expanded="more" @click="more = !more"><UiIcon name="more-vertical" /></button><div v-if="more" class="more-menu"><button @click="preview('运行详情')">运行详情</button><button @click="preview('编辑项目')">编辑项目</button><button @click="more = false">收起菜单</button></div></div>
      </div>
    </footer>
  </article>
</template>

<style scoped>
.content-card { --state: var(--card-running-text); display: flex; flex-direction: column; position: relative; height: 308px; padding: 27px 20px 12px; border: 1px solid var(--card-border); border-radius: 12px; background: var(--card-bg); color: var(--card-fg); min-width: 0; }
.state-stopped { --state: var(--card-muted); }
.state-starting, .state-stopping { --state: var(--card-status-amber); }
.state-failed { --state: var(--card-status-red); border-color: var(--state); }
.content-card :deep(.grip) { position: absolute; top: 3px; left: calc(50% - 14px); width: 28px; height: 20px; padding: 0; border: 0; background: transparent; color: var(--card-muted); }
.card-head { display: grid; grid-template-columns: 28px minmax(0, 1fr) auto; align-items: center; gap: 10px; min-height: 42px; }
.project-icon { color: var(--card-muted); }
.card-head h3 { font-size: 16px; font-weight: 600; margin: 0; }
.card-head :deep(.brand-status) { color: var(--state); }
.content-area { display: flex; flex-direction: column; justify-content: center; flex: 1; gap: 8px; min-height: 0; margin: 10px 0 14px; }
.state-running .content-area, .state-starting .content-area, .state-stopping .content-area { justify-content: flex-start; }
.content-area > :last-child { min-width: 0; }
.service-line, .busy-line { display: flex; align-items: center; gap: 8px; min-height: 22px; flex-shrink: 0; padding: 0; font-size: 11px; color: var(--card-muted); }
.service-line { width: 100%; border: 0; background: transparent; text-align: left; }
.service-line span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.service-line > :last-child { margin-left: auto; }
.busy-mark { width: 7px; height: 7px; border-radius: 50%; background: var(--card-status-amber); }
.description-content p { font-size: 18px; line-height: 1.65; margin: 0 0 10px; letter-spacing: -.25px; }
.description-content strong { font-weight: 600; }
.description-content > span { color: var(--card-muted); font-size: 11px; }
.description-content > span > span { margin: 0 6px; opacity: .5; }
.note-content { border-left: 2px solid var(--card-border); padding: 2px 0 2px 14px; }
.note-heading { display: flex; align-items: center; gap: 6px; font-size: 11px; color: var(--card-muted); }
.note-content p { font-size: 13px; line-height: 1.9; margin: 8px 0 0; }
.links-content { display: flex; flex-direction: column; gap: 4px; }
.links-content > button { display: flex; align-items: center; gap: 12px; width: 100%; border: 0; padding: 3px 0; text-align: left; color: var(--card-fg); background: transparent; }
.links-content > button > span { flex: 1; font-size: 13px; line-height: 1.5; }
.links-content small { display: block; font-size: 11px; font-weight: 400; color: var(--card-muted); }
.links-content > button:disabled { opacity: .6; }
.link-hint { font-size: 10px; color: var(--card-muted); margin: 3px 0 0 32px; }
.activity-content { display: flex; flex-direction: column; gap: 15px; }
.event-row { display: grid; grid-template-columns: 36px 20px 1fr; align-items: center; gap: 10px; font-size: 12px; }
.event-row time { color: var(--card-muted); font-size: 11px; font-variant-numeric: tabular-nums; }
.event-icon { position: relative; display: grid; place-items: center; color: var(--card-muted); }
.event-row:first-child .event-icon::after { content: ''; position: absolute; top: 18px; left: 9px; height: 14px; width: 1px; background: var(--card-border); }
.text-action { display: inline-flex; align-items: center; gap: 5px; padding: 0; border: 0; background: transparent; color: var(--card-muted); font-size: 11px; width: fit-content; }
.activity-content .text-action { margin-left: 66px; }
.version-content { display: flex; flex-direction: column; align-items: flex-start; }
.version-heading { display: flex; align-items: baseline; gap: 14px; }
.version-heading strong { font-size: 25px; line-height: 1.1; font-weight: 550; letter-spacing: -.8px; }
.version-heading span { font-size: 10px; color: var(--card-muted); }
.version-content p { font-size: 12px; line-height: 1.65; margin: 5px 0; }
.summary-values { display: grid; grid-template-columns: 1fr 1fr; margin-bottom: 12px; }
.summary-values > div { display: flex; flex-direction: column; gap: 5px; }
.summary-values > div + div { padding-left: 22px; border-left: 1px solid var(--card-border); }
.summary-values strong { font-size: 34px; line-height: 1.1; font-weight: 500; letter-spacing: -1px; font-variant-numeric: tabular-nums; }
.summary-values span { font-size: 11px; color: var(--card-muted); }
.summary-caption { color: var(--card-muted); font-size: 10px; }
.failure-content { display: flex; align-items: flex-start; gap: 12px; color: var(--state); }
.failure-content > svg { margin-top: 2px; }
.failure-content strong { font-size: 14px; font-weight: 600; }
.failure-content p { margin: 7px 0 12px; font-size: 12px; color: var(--card-muted); }
.failure-content button { display: flex; align-items: center; gap: 6px; padding: 0; border: 0; background: transparent; color: var(--state); font-size: 12px; }
.card-footer { flex-shrink: 0; border-top: 1px solid var(--card-border); padding-top: 11px; }
.run-actions, .utility-actions { display: flex; align-items: center; gap: 7px; }
.run-actions button { display: inline-flex; align-items: center; gap: 6px; padding: 6px 9px; min-height: 31px; border: 1px solid var(--card-muted); border-radius: 7px; font-size: 12px; background: transparent; color: var(--card-fg); }
.run-actions .release { margin-left: auto; border-color: transparent; color: var(--card-muted); }
.utility-actions { margin-top: 9px; gap: 4px; }
.utility-actions button { display: grid; place-items: center; padding: 5px; width: 29px; height: 27px; border: 0; border-radius: 5px; background: transparent; color: var(--card-muted); }
.more-wrap { margin-left: auto; position: relative; }
.more-menu { position: absolute; right: 0; bottom: 34px; z-index: 5; padding: 6px; width: 145px; border: 1px solid var(--card-border); border-radius: 8px; background: var(--card-bg); box-shadow: 0 8px 24px #0003; }
.more-menu button { display: block; width: 100%; height: auto; text-align: left; padding: 8px; font-size: 12px; }
.content-card button:focus-visible { outline: 2px solid var(--card-fg); outline-offset: 3px; }
@media (hover: hover) { .content-card button:hover:not(:disabled) { background: var(--card-panel); } .text-action:hover { text-decoration: underline; } }
@media (max-width: 370px) { .content-card { padding-inline: 15px; } .card-head { gap: 7px; } .description-content p { font-size: 16px; } .summary-values strong { font-size: 29px; } }
</style>
