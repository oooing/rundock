<script setup lang="ts">
import { ref } from 'vue'
import ContentCard, { type ContentKind } from './ContentCard.vue'
import { states, type State } from '../card-status/data'

const state = ref<State>('stopped')
const surface = ref('#ffe3e5')
const selected = ref<ContentKind | null>(null)
const feedback = ref('可以切换状态、底色，或点卡片中的“启动”体验。')
const variants: { kind: ContentKind; name: string; description: string; source: string }[] = [
  { kind: 'description', name: '用途简介', description: '先说明它能做什么，适合项目较多时辨认。', source: '用户填写；不根据项目名猜测用途。' },
  { kind: 'note', name: '工作备注', description: '留一句自己的使用约定，像一张工作便签。', source: '用户填写；需增加备注保存功能。' },
  { kind: 'links', name: '常用入口', description: '把常用页面直接摆出来，运行后可访问。', source: '入口须手动配置；不猜测首页或后台。' },
  { kind: 'activity', name: '近期动态', description: '两条最近操作，看到刚刚发生了什么。', source: '从真实运行记录提取；需接入记录摘要。' },
  { kind: 'version', name: '版本摘要', description: '当前版本配两句更新内容，适合长期使用。', source: '需项目提供版本与更新说明；缺失时不推测。' },
  { kind: 'summary', name: '业务概览', description: '显示项目里的关键信息，不只是进程状态。', source: '需项目主动提供业务数据，当前尚未接入。' },
]
function select(kind: ContentKind, name: string) {
  selected.value = selected.value === kind ? null : kind
  feedback.value = selected.value ? `已标记“${name}”，仅用于比较，尚未应用到正式卡片。` : '已取消标记。'
}
</script>

<template>
  <main class="gallery">
    <header class="page-heading"><div><a href="/">返回 RunDock</a><h1>卡片中间，换六种内容。</h1></div><p>全部卡片等高，保留你选定的状态点。<br />内容均为演示数据，操作不会影响真实项目。</p></header>
    <div class="toolbar">
      <div class="state-switch" aria-label="预览状态"><button v-for="item in states" :key="item.value" :aria-pressed="state === item.value" @click="state = item.value">{{ item.label }}</button></div>
      <label>底色 <select v-model="surface" aria-label="卡片底色"><option value="#ffe3e5">粉色</option><option value="#191e27">深色</option><option value="#fff4c5">浅黄色</option></select></label>
    </div>
    <div class="comparison">
      <section v-for="item in variants" :key="item.kind" class="option" :class="{ selected: selected === item.kind }" :aria-labelledby="`title-${item.kind}`">
        <div class="option-heading"><h2 :id="`title-${item.kind}`">{{ item.name }}</h2><button :aria-pressed="selected === item.kind" @click="select(item.kind, item.name)">{{ selected === item.kind ? '已选中' : '选这款' }}</button></div>
        <p class="description">{{ item.description }}</p>
        <ContentCard :kind="item.kind" :state="state" :surface="surface" @feedback="feedback = $event" />
        <p class="source">{{ item.source }}</p>
      </section>
    </div>
    <p class="feedback" role="status">{{ feedback }}</p>
  </main>
</template>

<style>
* { box-sizing: border-box; }
body { margin: 0; background: #101216; color: #eef0f4; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'Microsoft YaHei', sans-serif; -webkit-font-smoothing: antialiased; }
button, select { font: inherit; }
button { cursor: pointer; }
button:disabled { cursor: not-allowed; opacity: .45; }
button:focus-visible, a:focus-visible, select:focus-visible { outline: 2px solid #85b6ff; outline-offset: 3px; }
.gallery { width: min(1320px, 100%); margin: 0 auto; padding: 32px 28px 24px; }
.page-heading { display: flex; align-items: end; justify-content: space-between; gap: 20px; }
.page-heading a { font-size: 11px; text-decoration: none; color: #9eabc0; }
.page-heading a:hover { text-decoration: underline; }
.page-heading h1 { font-size: 26px; line-height: 1.4; margin: 10px 0 0; font-weight: 600; letter-spacing: -.5px; }
.page-heading p { margin: 0; font-size: 11px; line-height: 1.9; color: #9eabc0; }
.toolbar { margin: 22px 0 23px; padding: 11px 0; border-top: 1px solid #2a3039; border-bottom: 1px solid #2a3039; display: flex; align-items: center; justify-content: space-between; gap: 16px; }
.state-switch { display: flex; flex-wrap: wrap; gap: 5px; }
.state-switch button { padding: 7px 11px; border: 1px solid transparent; border-radius: 5px; background: transparent; color: #a6b2c3; font-size: 12px; }
.state-switch button[aria-pressed='true'] { background: #273142; border-color: #3c4b60; color: #f2f5fa; }
.toolbar label { font-size: 11px; color: #a6b2c3; white-space: nowrap; }
.toolbar select { margin-left: 7px; border: 1px solid #303946; border-radius: 5px; padding: 5px 6px; background: #1c222c; color: #dce5f2; font-size: 11px; }
.comparison { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); column-gap: 24px; row-gap: 24px; }
.option { min-width: 0; }
.option-heading { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 28px; }
.option-heading h2 { font-size: 16px; line-height: 1.5; margin: 0; font-weight: 600; }
.option-heading button { font-size: 11px; padding: 4px 8px; border: 1px solid transparent; background: transparent; color: #9eabc0; border-radius: 5px; }
.option-heading button:hover { background: #202734; color: #e4ecf8; }
.option-heading button[aria-pressed='true'] { border-color: #5277aa; background: #21324a; color: #b5d3ff; }
.description { font-size: 11px; line-height: 1.7; color: #a6b2c3; margin: 3px 0 13px; }
.source { margin: 11px 0 0; font-size: 10px; line-height: 1.7; color: #929fb1; }
.feedback { margin: 22px 0 0; padding-top: 14px; border-top: 1px solid #2a3039; color: #a6b2c3; font-size: 12px; line-height: 1.7; min-height: 36px; }
@media (max-width: 1050px) { .comparison { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 700px) { .gallery { padding: 24px 16px; } .page-heading { align-items: start; flex-direction: column; gap: 10px; } .page-heading h1 { font-size: 23px; } .comparison { grid-template-columns: minmax(0, 1fr); row-gap: 26px; } .toolbar { align-items: start; flex-wrap: wrap; } .toolbar label { margin-left: auto; } }
</style>
