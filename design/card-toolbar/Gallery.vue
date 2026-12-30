<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import UiIcon from '@/components/UiIcon.vue'
import ToolbarCard from './ToolbarCard.vue'

const comparePublish = ref(true)
const publishVariants = [
  { publish: 'outline', title: '蓝色描边', toolbar: 'primary' },
  { publish: 'tint', title: '浅蓝底色', toolbar: 'primary' },
  { publish: 'solid', title: '蓝色实底', toolbar: 'primary' },
] as const
const toolbarVariants = [
  { toolbar: 'primary', title: '仅主按钮带框', publish: undefined },
  { toolbar: 'plain', title: '全部无框', publish: undefined },
  { toolbar: 'framed', title: '全部带框', publish: undefined },
] as const
const variants = computed(() => comparePublish.value ? publishVariants : toolbarVariants)

const customLinks = [
  { name: '生产服', icon: 'globe' },
  { name: '测试服', icon: 'flask' },
  { name: '文档', icon: 'book' },
]
const linkCount = ref(2)
const links = computed(() => [
  ...customLinks.slice(0, linkCount.value),
  { name: 'GitHub 仓库', icon: 'github' },
])
const managed = ref(false)
const compact = ref(false)
const feedback = ref('')
let timer: ReturnType<typeof setTimeout> | undefined

function preview(action: string) {
  clearTimeout(timer)
  feedback.value = '模拟操作 · ' + action
  timer = setTimeout(() => { feedback.value = '' }, 1500)
}
onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <main>
    <header>
      <div class="heading">
        <a href="/"><UiIcon name="arrow-right" :size="15" /> 返回 RunDock</a>
        <h1>卡片操作栏</h1>
      </div>
      <div class="controls">
        <div class="segments" role="group" aria-label="对比内容">
          <button :aria-pressed="comparePublish" @click="comparePublish = true">发布按钮</button>
          <button :aria-pressed="!comparePublish" @click="comparePublish = false">底栏样式</button>
        </div>
        <div class="control">
          自定义链接
          <div class="segments" role="group" aria-label="自定义链接数量">
            <button v-for="count in [0, 1, 2, 3]" :key="count" :aria-pressed="count === linkCount"
              :aria-label="count + ' 个自定义链接'" @click="linkCount = count">{{ count }}</button>
          </div>
        </div>
        <div class="segments" role="group" aria-label="运行中的操作">
          <button :aria-pressed="!managed" @click="managed = false">仅重启</button>
          <button :aria-pressed="managed" @click="managed = true">停止 + 重启</button>
        </div>
        <label><input v-model="compact" type="checkbox" />只看底栏</label>
      </div>
    </header>
    <div class="comparison">
      <section v-for="(variant, index) in variants" :key="variant.title">
        <h2><span>{{ 'ABC'[index] }}</span>{{ variant.title }}</h2>
        <ToolbarCard v-for="project in ['runDock', 'localPlay'] as const" :key="project"
          :project="project" :variant="variant.toolbar" :publish="variant.publish" :links="links" :managed="managed"
          :compact="compact" @preview="preview" />
      </section>
    </div>
    <p>悬停查看图标名称。所有操作仅供预览，不会启动、停止或发布真实项目。</p>
    <div role="status"><span v-if="feedback">{{ feedback }}</span></div>
  </main>
</template>

<style scoped>
main { width: min(100% - 64px, 1320px); margin: 0 auto; padding-block: clamp(24px, 5vh, 60px) 24px; }
header, .controls, .control, .segments, label, h2, a { display: flex; align-items: center; }
header { align-items: flex-end; justify-content: space-between; flex-wrap: wrap; gap: 20px; border-bottom: 1px solid var(--border); padding-bottom: 22px; }
a { display: inline-flex; gap: 6px; color: var(--text-dim); text-decoration: none; font-size: 13px; }
a svg { transform: rotate(180deg); }
h1 { margin: 10px 0 0; font-size: 26px; line-height: 1.25; }
.controls { gap: 20px; flex-wrap: wrap; font-size: 13px; color: var(--text-dim); }
.control { gap: 10px; }
.segments { padding: 3px; background: var(--bg-elev); border-radius: 10px; gap: 2px; }
.segments button { height: 29px; min-width: 31px; padding: 0 10px; color: var(--text-dim); background: transparent; border: 1px solid transparent; border-radius: 7px; transition: background-color 120ms ease-out; }
.segments [aria-pressed=true] { background: #303a4b; border-color: #424e62; color: #fff; }
label { gap: 7px; cursor: pointer; }
input { margin: 0; width: 15px; height: 15px; cursor: pointer; accent-color: var(--accent); }
.comparison { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 20px; margin-top: 26px; }
section { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; }
h2 { margin: 0; gap: 10px; font-size: 16px; font-weight: 600; }
h2 span { color: #8fb7ff; font: 600 16px/1.3 'Segoe UI', sans-serif; }
p { margin: 20px 0 0; font-size: 13px; line-height: 1.6; color: var(--text-faint); }
[role=status] { position: fixed; bottom: 22px; inset-inline: 0; display: flex; justify-content: center; pointer-events: none; }
[role=status] span { background: #252c37; border: 1px solid #424c5a; padding: 10px 16px; border-radius: 9px; box-shadow: var(--shadow); }
@media (hover: hover) and (pointer: fine) {
  a:hover, label:hover { color: var(--text); }
  .segments button[aria-pressed=false]:hover { background: var(--bg-elev-2); color: var(--text); }
}
@media (max-width: 1190px) {
  main { width: calc(100% - 32px); }
  .comparison { gap: 12px; }
}
@media (max-width: 1010px) {
  main { max-width: 540px; }
  .comparison { grid-template-columns: 1fr; gap: 30px; }
  .controls { gap: 12px; }
  section { gap: 12px; }
}
@media (max-height: 780px) and (min-width: 1011px) {
  main { padding: 18px 0 12px; }
  header { padding-bottom: 14px; }
  .comparison { margin-top: 16px; }
  section { gap: 12px; }
  p { margin-top: 12px; }
}
@media (max-width: 350px) {
  main { width: calc(100% - 16px); }
}
</style>
