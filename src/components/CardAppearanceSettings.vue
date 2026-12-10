<script setup lang="ts">
import { tr } from '@/i18n'
import { cardDesign, cardHandlePosition, cardAppearanceSaveFailed, setCardDesign, setCardHandlePosition } from '@/stores/cardAppearance'
import UiIcon from './UiIcon.vue'

const designs = ['icon', 'watermark'] as const
const handles = ['top-center', 'top-left'] as const
</script>

<template>
  <section class="card-appearance-settings" aria-labelledby="card-appearance-title">
    <h4 id="card-appearance-title">{{ tr('卡片外观') }}</h4>
    <fieldset>
      <legend>{{ tr('卡片样式') }}</legend>
      <div class="appearance-options">
        <label v-for="design in designs" :key="design" class="appearance-option" :class="{ selected: cardDesign === design }">
          <span class="appearance-preview" :class="design" aria-hidden="true">
            <span v-if="design === 'icon'" class="preview-spotlight"></span>
            <span v-if="design === 'watermark'" class="preview-dots"></span>
            <UiIcon name="grid" :size="design === 'icon' ? 18 : 20" />
            <span class="preview-line"></span>
            <span class="preview-line short"></span>
          </span>
          <span class="option-label">
            <input type="radio" name="card-design" :value="design" :checked="cardDesign === design" @change="setCardDesign(design)" />
            {{ design === 'icon' ? tr('光感舞台') : tr('质感水印') }}
          </span>
          <small>{{ design === 'icon' ? tr('空态居中展示大图标与柔光，运行后展开服务。') : tr('点阵渐变配右侧大图标水印，突出项目主题色。') }}</small>
        </label>
      </div>
    </fieldset>
    <fieldset>
      <legend>{{ tr('把手位置') }}</legend>
      <div class="appearance-options">
        <label v-for="position in handles" :key="position" class="appearance-option handle-option" :class="{ selected: cardHandlePosition === position }">
          <span class="appearance-preview handle-preview" :class="position" aria-hidden="true">
            <svg :width="position === 'top-left' ? 4 : 16" :height="position === 'top-left' ? 16 : 4" :viewBox="position === 'top-left' ? '0 0 4 16' : '0 0 16 4'" fill="currentColor">
              <circle v-for="n in 3" :key="n" :cx="position === 'top-left' ? 2 : 3 + (n - 1) * 5" :cy="position === 'top-left' ? 3 + (n - 1) * 5 : 2" r="1.2" />
            </svg>
            <UiIcon v-if="position === 'top-left'" name="grid" :size="14" />
            <span class="preview-line"></span>
            <span class="preview-line short"></span>
          </span>
          <span class="option-label">
            <input type="radio" name="card-handle-position" :value="position" :checked="cardHandlePosition === position" @change="setCardHandlePosition(position)" />
            {{ position === 'top-center' ? tr('顶部居中') : tr('图标左侧') }}
          </span>
        </label>
      </div>
    </fieldset>
    <p v-if="cardAppearanceSaveFailed" class="save-warning" role="alert">{{ tr('无法保存设置，当前选择仅本次生效。') }}</p>
    <p v-else class="appearance-hint">{{ tr('立即生效，仅保存在当前设备。') }}</p>
  </section>
</template>

<style scoped>
h4 { margin: 0 0 12px; font-size: 14px; }
fieldset { min-width: 0; padding: 0; margin: 0 0 16px; border: 0; }
legend { margin-bottom: 10px; color: var(--text-dim); font-size: 13px; }
.appearance-options { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
.appearance-option { min-width: 0; padding: 14px 10px 12px; border: 1px solid var(--border); border-radius: 9px; background: var(--bg); cursor: pointer; transition: border-color 150ms ease-out, background-color 150ms ease-out; }
.appearance-option.selected { border-color: var(--accent); background: color-mix(in srgb, var(--accent) 12%, var(--bg)); }
.appearance-option:has(input:focus-visible) { outline: 2px solid var(--accent); outline-offset: 2px; }
.appearance-preview { position: relative; overflow: hidden; display: flex; flex-direction: column; justify-content: center; gap: 6px; width: min(104px, 100%); height: 58px; padding: 10px; margin: 0 auto 12px; border: 1px solid var(--border); border-radius: 8px; color: #a9c3ef; background: #141822; box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.08); }
.preview-spotlight { position: absolute; inset: 0; background: radial-gradient(85% 70% at 50% 15%, rgba(96, 165, 250, 0.34), transparent 72%); pointer-events: none; }
.preview-dots { position: absolute; inset: 0; background-image: radial-gradient(rgba(255, 255, 255, 0.14) 1px, transparent 1px); background-size: 8px 8px; pointer-events: none; }
.preview-line { position: relative; z-index: 1; display: block; height: 3px; width: 42px; border-radius: 2px; background: #cbd5e1; opacity: 0.65; }
.preview-line.short { width: 28px; opacity: 0.35; }
.icon { align-items: center; gap: 4px; }
.icon > .ui-icon { position: relative; z-index: 1; margin-bottom: 2px; }
.icon .preview-line { width: 38px; }
.icon .preview-line.short { width: 24px; }
.watermark { background: linear-gradient(142deg, rgba(55, 48, 163, 0.52), #12151d 88%); }
.watermark > .ui-icon { position: absolute; top: 8px; right: -8px; width: 46px; height: 46px; opacity: 0.25; transform: rotate(-10deg); mask-image: linear-gradient(135deg, transparent 8%, #000 85%); }
.handle-preview { padding-top: 19px; align-items: flex-start; }
.handle-preview > svg { position: absolute; top: 5px; left: calc(50% - 8px); }
.handle-preview.top-left > svg { left: 6px; top: 20px; }
.handle-preview.top-left > .ui-icon { position: absolute; left: 17px; top: 21px; }
.handle-preview.top-left .preview-line { margin-left: 24px; width: 26px; }
.handle-preview.top-left .preview-line.short { width: 18px; }
.option-label { display: flex; align-items: center; justify-content: center; gap: 6px; font-size: 12px; }
input { margin: 0; accent-color: var(--accent); }
small { display: block; margin-top: 8px; color: var(--text-dim); font-size: 11px; text-align: center; line-height: 1.6; }
.appearance-hint, .save-warning { margin: 0; font-size: 12px; line-height: 1.6; color: var(--text-dim); }
.save-warning { color: var(--red); }
@media (hover: hover) { .appearance-option:not(.selected):hover { background: var(--bg-elev-2); border-color: var(--text-faint); } }
</style>
