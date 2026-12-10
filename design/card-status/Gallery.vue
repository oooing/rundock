<script setup lang="ts">
import { ref } from 'vue'
import StatusCard from './StatusCard.vue'
import StateGlyph from './StateGlyph.vue'
import { designs, designReferences, states, type State } from './data'
import { getCardVisualStyle } from '../../src/utils/cardColors'

const state = ref<State>('running')
const surface = ref('pink')
const showText = ref(false)
const still = ref(false)
const resetKey = ref(0)
const feedback = ref('可点击卡片的重启按钮，体验启动到运行的变化。')
const sampleStyle = getCardVisualStyle('#191e27')

function changeState(value: typeof state.value) {
  state.value = value
  resetKey.value++
}
</script>

<template>
  <main class="gallery">
    <header class="page-heading">
      <div><a class="back-link" href="/">返回 RunDock</a><h1>21 款状态设计，放进卡片里比较。</h1></div>
      <p>仅卡片设计预览<br />所有操作均为演示，不控制真实项目。</p>
    </header>

    <section class="preview-controls" aria-label="卡片预览选项">
      <div class="state-switch" role="group" aria-label="统一项目状态">
        <button v-for="item in states" :key="item.value" :aria-pressed="state === item.value" @click="changeState(item.value)">{{ item.label }}</button>
      </div>
      <div class="display-controls">
        <label>底色<select v-model="surface" aria-label="卡片底色"><option value="pink">当前粉色</option><option value="dark">深色</option><option value="cream">浅黄色</option></select></label>
        <label><input v-model="showText" type="checkbox" />显示运行文字</label>
        <label><input v-model="still" type="checkbox" />静态预览</label>
      </div>
    </section>

    <div class="comparison">
      <template v-for="(design, index) in designs" :key="design.id">
      <header v-if="index === 9" id="new-designs" class="appendix-heading">
        <h2>新增六款 · 官方设计参考</h2>
        <p>运行时保持稳定，启停时才显示等待动效。以下为适配 RunDock 的设计演示，来源与改编范围见各卡片下方。</p>
      </header>
      <header v-if="index === 15" id="brand-labels" class="appendix-heading">
        <h2>重新设计 · 六款无底框状态标识</h2>
        <p>参考 Apple、Meta、阿里 Fusion 的圆点与图标标识。点击下方状态，比较运行与异常时的效果。</p>
      </header>
      <section class="option" :class="{ 'new-option': index >= 9 }" :aria-labelledby="`title-${design.id}`">
        <header class="option-heading"><h2 :id="`title-${design.id}`">{{ design.label }}</h2><p>{{ design.note }}</p></header>
        <StatusCard :key="`${design.id}-${resetKey}`" :variant="design.id" :state="state" :surface="surface" :show-text="showText" :still="still" @feedback="feedback = $event" />
        <div class="state-samples" :style="sampleStyle" :aria-label="`${design.label}的五种状态`">
          <button v-for="item in states" :key="item.value" :aria-label="`${design.label}：预览${item.label}`" :aria-pressed="state === item.value" @click="changeState(item.value)"><StateGlyph :variant="design.id" :state="item.value" still /><span>{{ item.label }}</span></button>
        </div>
        <div v-if="designReferences[design.id]" class="design-reference">
          <a :href="designReferences[design.id]?.url" target="_blank" rel="noreferrer">{{ designReferences[design.id]?.title }} ↗</a>
          <p>{{ designReferences[design.id]?.adaptation }}</p>
        </div>
      </section>
      </template>
    </div>
    <p class="feedback" role="status">{{ feedback }}</p>
  </main>
</template>

<style>
* { box-sizing: border-box; }
body { margin: 0; background: #101216; color: #e8ebf0; font-family: 'Segoe UI', 'Microsoft YaHei', sans-serif; font-size: 14px; -webkit-font-smoothing: antialiased; }
button, select, input { font: inherit; }
button, select { cursor: pointer; }
button { transition: background-color 160ms ease, color 160ms ease; }
button:disabled { cursor: default; opacity: .55; }
button:focus-visible, a:focus-visible, summary:focus-visible, select:focus-visible, input:focus-visible { outline: 2px solid #6eabff; outline-offset: 4px; }
.gallery { width: min(1220px, 100%); margin: 0 auto; padding: 54px 30px 40px; }
.page-heading { display: flex; align-items: flex-end; justify-content: space-between; gap: 28px; }
.back-link { color: #a3afc1; font-size: 13px; text-decoration: none; }
.back-link:hover { color: #fff; }
h1 { margin: 14px 0 0; font-size: clamp(22px, 2.4vw, 30px); line-height: 1.4; font-weight: 600; letter-spacing: -.7px; }
.page-heading > p { margin: 0; color: #9aa4b2; font-size: 12px; line-height: 1.9; }
.preview-controls { position: sticky; top: 0; z-index: 10; background: #101216; margin: 28px 0 30px; padding: 16px 0; border-top: 1px solid #2b3038; border-bottom: 1px solid #2b3038; display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 18px; }
.state-switch { display: flex; gap: 4px; }
.state-switch button { padding: 8px 13px; border: 1px solid transparent; border-radius: 6px; color: #a8b1bf; background: transparent; font-size: 13px; }
.state-switch button[aria-pressed='true'] { color: #f0f4fa; background: #2b3443; border-color: #45536a; }
.display-controls { display: flex; align-items: center; gap: 18px; flex-wrap: wrap; color: #acb5c2; font-size: 12px; }
.display-controls label { display: flex; align-items: center; gap: 7px; }
.display-controls input { accent-color: #649cf0; margin: 0; width: 14px; height: 14px; }
.display-controls select { border: 1px solid #343b47; border-radius: 5px; padding: 6px; color: #d9e0ec; background: #1a1e25; }
.comparison { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 32px 25px; }
.option { min-width: 0; }
.option-heading { margin-bottom: 15px; }
h2 { margin: 0 0 9px; font-size: 17px; font-weight: 600; }
.option-heading p { margin: 0; font-size: 12px; color: #9aa4b2; line-height: 1.8; }
.state-samples { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); gap: 3px; margin-top: 12px; padding-bottom: 5px; }
.state-samples button { display: flex; flex-direction: column; align-items: center; min-width: 0; padding: 4px 0 7px; color: #99a4b5; background: transparent; border: 1px solid transparent; border-radius: 6px; }
.state-samples button[aria-pressed='true'] { border-color: #3e4b5f; background: #191e27; color: #e8ebf0; }
.state-samples button > span:last-child { font-size: 10px; }
.state-samples .state-glyph { transform: scale(.72); height: 34px; flex-basis: 34px; }
.feedback { margin: 38px 0 0; color: #9aa4b2; font-size: 12px; min-height: 22px; }
.appendix-heading { grid-column: 1 / -1; padding-top: 24px; border-top: 1px solid #2b3038; scroll-margin-top: 110px; }
.appendix-heading h2 { font-size: 22px; }
.appendix-heading p { margin: 10px 0 0; color: #a3afc1; font-size: 12px; line-height: 1.8; }
.design-reference { margin-top: 8px; border-top: 1px solid #2b3038; padding-top: 12px; font-size: 11px; line-height: 1.8; }
.design-reference a { color: #a9c6f2; text-decoration: none; }
.design-reference a:hover { text-decoration: underline; }
.design-reference p { margin: 5px 0 0; color: #9aa4b2; }
.new-option .state-samples .state-glyph { height: 42px; flex-basis: 42px; }
.new-option .state-samples .glyph-status-label { transform: scale(.62); }
@media (hover: hover) { .state-switch button:hover { background: #242a33; color: #fff; } }
@media (max-width: 960px) { .comparison { grid-template-columns: repeat(2, minmax(0, 1fr)); row-gap: 30px; } .page-heading { align-items: flex-start; flex-direction: column; gap: 15px; } .gallery { padding-top: 32px; } }
@media (max-width: 620px) { .gallery { padding: 24px 18px; } .comparison { grid-template-columns: 1fr; } .preview-controls { margin-top: 24px; } .state-switch { flex-wrap: wrap; } .state-switch button { padding: 8px 10px; } .display-controls { gap: 14px; } }
@media (prefers-reduced-motion: reduce) { *, *::before, *::after { animation: none !important; transition: none !important; } }
</style>
