<script setup lang="ts">
import { computed } from 'vue'
import UiIcon from '../../src/components/UiIcon.vue'
import IndustryGlyph from './IndustryGlyph.vue'
import BrandLabel from './BrandLabel.vue'
import { brandLabelVariants, states, type State, type Variant } from './data'

const props = defineProps<{ variant: Variant; state: State; still?: boolean }>()
const label = computed(() => states.find(item => item.value === props.state)?.label || '')
</script>

<template>
  <span class="state-glyph" :class="[`glyph-${variant}`, `is-${state}`, { 'is-still': still, 'glyph-brand-label': brandLabelVariants.includes(variant) }]" role="img" :aria-label="label">
    <BrandLabel v-if="brandLabelVariants.includes(variant)" :variant="variant" :state="state" :still="still" />
    <IndustryGlyph v-else-if="['cloud-check', 'material-ring', 'dock-dot', 'material-line', 'presence-corner', 'status-label'].includes(variant)" :variant="variant" :state="state" :still="still" />
    <span v-else-if="variant === 'transport'" class="transport">
      <span v-if="state === 'starting' || state === 'stopping'" class="transport-orbit"></span>
      <UiIcon v-if="state === 'failed'" name="close" :size="24" />
      <span v-else class="transport-symbol" :class="state === 'running' || state === 'starting' ? 'triangle' : 'stop-square'"></span>
    </span>
    <span v-else-if="variant === 'arrows'" class="arrows">
      <UiIcon v-if="state === 'failed'" name="close" :size="24" />
      <span v-else-if="state === 'stopped'" class="rest-line"></span>
      <span v-else class="arrow-pair"><i></i><i></i></span>
    </span>
    <span v-else-if="variant === 'switch'" class="switch-track"><span class="switch-knob"><UiIcon v-if="state === 'failed'" name="close" :size="11" /><UiIcon v-else-if="state === 'running'" name="check" :size="11" /><span v-else-if="state === 'stopping'" class="tiny-square"></span></span><span v-if="state === 'starting'" class="switch-direction">›</span></span>
    <span v-else-if="variant === 'lamps'" class="lamps"><i v-for="index in 3" :key="index" :style="{ '--index': index }"></i><span v-if="state === 'failed'" class="lamp-error">!</span></span>
    <span v-else-if="variant === 'server'" class="server-box"><span v-for="index in 2" :key="index" class="server-slot"><i></i><b></b></span><span v-if="state === 'failed'" class="server-error">!</span><span v-if="state === 'starting' || state === 'stopping'" class="server-arrow" :class="{ down: state === 'stopping' }">↑</span></span>
    <span v-else-if="variant === 'wave'" class="wave"><UiIcon v-if="state === 'failed'" name="alert-circle" :size="25" /><template v-else><i v-for="index in 4" :key="index" :style="{ '--index': index }"></i></template></span>
    <span v-else-if="variant === 'segments'" class="segments"><i v-for="index in 8" :key="index" :style="{ '--index': index }"></i><UiIcon v-if="state === 'failed'" name="close" :size="15" /><span v-else-if="state === 'running' || state === 'starting'" class="small-triangle"></span><span v-else class="tiny-square"></span></span>
    <span v-else-if="variant === 'diamond'" class="diamond"><span class="diamond-outline"></span><span class="diamond-echo"></span><UiIcon v-if="state === 'failed'" name="close" :size="17" /><UiIcon v-else-if="state === 'running'" name="check" :size="17" /><span v-else-if="state === 'starting'" class="diamond-plus">+</span><span v-else class="rest-line"></span></span>
    <span v-else class="badge-mark"><span v-if="state === 'starting'" class="badge-loader"></span><UiIcon v-else-if="state === 'running'" name="check" :size="19" /><UiIcon v-else-if="state === 'failed'" name="close" :size="19" /><span v-else-if="state === 'stopping'" class="tiny-square"></span><span v-else class="rest-line"></span></span>
    <span v-if="(state === 'starting' || state === 'stopping') && ['lamps', 'wave', 'segments'].includes(variant)" class="direction-cue" :class="{ down: state === 'stopping' }" aria-hidden="true"><UiIcon name="arrow-right" :size="11" /></span>
  </span>
</template>

<style scoped>
.state-glyph { display: inline-grid; place-items: center; flex: 0 0 46px; width: 46px; height: 42px; position: relative; color: var(--card-running-text, #21855a); --ease: cubic-bezier(.45, 0, .55, 1); }
.glyph-status-label { width: 86px; flex-basis: 86px; }
.glyph-brand-label { width: auto; flex-basis: auto; min-width: 60px; }
.glyph-apple-neutral, .glyph-fusion-compact { width: 36px; min-width: 36px; flex-basis: 36px; }
.is-starting { color: var(--card-status-amber, #a66a12); }
.is-stopping { color: var(--card-status-amber, #a66a12); }
.is-stopped { color: var(--card-muted, #8895a7); }
.is-failed { color: var(--card-status-red, #d14e57); }
.direction-cue { position: absolute; right: 0; bottom: 0; width: 15px; height: 15px; display: grid; place-items: center; background: var(--card-bg, #191e27); border-radius: 50%; transform: rotate(-90deg); }
.direction-cue.down { transform: rotate(90deg); }
.transport, .arrows, .diamond, .segments { position: relative; width: 32px; height: 32px; display: grid; place-items: center; }
.triangle { width: 20px; height: 23px; background: currentColor; clip-path: polygon(12% 0, 100% 50%, 12% 100%); }
.stop-square { width: 17px; height: 17px; background: currentColor; border-radius: 3px; }
.transport-orbit { position: absolute; inset: -2px; border: 1.5px solid currentColor; border-right-color: transparent; border-bottom-color: transparent; border-radius: 50%; animation: spin 1.8s linear infinite; opacity: .65; }
.is-stopping .transport-orbit { animation-direction: reverse; }
.is-running .triangle { animation: breathe 3.2s var(--ease) infinite; }
.is-stopped .stop-square { background: transparent; border: 2px solid currentColor; }
.rest-line { display: block; width: 15px; height: 2px; background: currentColor; border-radius: 2px; }
.tiny-square { width: 7px; height: 7px; background: currentColor; border-radius: 1.5px; }
.arrow-pair { display: flex; align-items: center; gap: 1px; width: 26px; height: 26px; }
.arrow-pair i { width: 12px; height: 12px; border-top: 2.4px solid currentColor; border-right: 2.4px solid currentColor; transform: rotate(45deg); }
.is-running .arrow-pair i { animation: arrow-light 2.4s var(--ease) infinite; }
.is-running .arrow-pair i + i { animation-delay: .35s; }
.is-starting .arrow-pair { transform: rotate(-90deg); animation: rising 1.6s var(--ease) infinite; }
.is-stopping .arrow-pair { transform: rotate(90deg); animation: falling 1.6s var(--ease) infinite; }
.switch-track { width: 36px; height: 21px; border: 1.5px solid currentColor; border-radius: 12px; position: relative; background: color-mix(in srgb, currentColor 9%, transparent); }
.switch-knob { position: absolute; width: 15px; height: 15px; top: 1.5px; left: 17px; border-radius: 50%; display: grid; place-items: center; background: currentColor; }
.switch-knob > * { color: var(--card-bg, #191e27); }
.is-stopped .switch-knob { left: 2px; opacity: .65; }
.is-starting .switch-knob { left: 9px; animation: breathe 1.6s var(--ease) infinite; }
.is-stopping .switch-knob { left: 9px; animation: breathe 1.6s var(--ease) infinite; }
.is-failed .switch-knob { left: 9px; }
.switch-direction { position: absolute; right: 3px; top: -3px; font: 20px/21px sans-serif; }
.lamps { position: relative; display: flex; gap: 5px; }
.lamps i { width: 7px; height: 20px; border: 1.5px solid currentColor; border-radius: 3px; background: currentColor; }
.is-running .lamps i { animation: lamp-steady 3s var(--ease) infinite; animation-delay: calc(var(--index) * .18s); }
.is-starting .lamps i { animation: lamp-fill 1.8s var(--ease) infinite; animation-delay: calc(var(--index) * .25s); }
.is-stopping .lamps i { animation: lamp-fill 1.8s var(--ease) infinite reverse; animation-delay: calc((4 - var(--index)) * .25s); }
.is-stopped .lamps i, .is-failed .lamps i { background: transparent; opacity: .45; }
.lamp-error { position: absolute; inset: 0; display: grid; place-items: center; font-weight: 800; background: var(--card-bg, #191e27); width: 9px; margin: auto; }
.server-box { position: relative; width: 29px; display: grid; gap: 4px; }
.server-slot { display: flex; align-items: center; gap: 5px; height: 11px; padding: 3px 4px; border: 1.5px solid currentColor; border-radius: 2px; }
.server-slot i { width: 3px; height: 3px; border-radius: 50%; background: currentColor; }
.server-slot b { width: 8px; height: 1.5px; background: currentColor; opacity: .6; }
.is-running .server-slot i { animation: lamp-steady 2.4s var(--ease) infinite; }
.is-running .server-slot + .server-slot i { animation-delay: .8s; }
.is-starting .server-slot:first-child, .is-stopping .server-slot:nth-child(2) { animation: breathe 1.5s var(--ease) infinite; }
.is-stopped .server-slot i { background: transparent; border: 1px solid currentColor; }
.server-error, .server-arrow { position: absolute; right: -7px; bottom: -5px; display: grid; place-items: center; width: 13px; height: 15px; background: var(--card-bg, #191e27); font-size: 13px; font-weight: 700; }
.server-arrow.down { transform: rotate(180deg); }
.wave { display: flex; align-items: center; gap: 4px; height: 28px; }
.wave i { width: 4px; height: 22px; background: currentColor; border-radius: 3px; transform: scaleY(.65); }
.wave i:nth-child(even) { transform: scaleY(1); }
.is-running .wave i { animation: waveform 1.9s var(--ease) infinite; animation-delay: calc(var(--index) * -.3s); }
.is-starting .wave i { animation: wake-wave 2s var(--ease) infinite; animation-delay: calc(var(--index) * .12s); }
.is-stopping .wave i { animation: wake-wave 2s var(--ease) infinite reverse; animation-delay: calc(var(--index) * .12s); }
.is-stopped .wave i { transform: scaleY(.12); }
.segments i { position: absolute; left: 14px; top: 1px; width: 4px; height: 7px; border-radius: 2px; transform-origin: 2px 15px; transform: rotate(calc((var(--index) - 1) * 45deg)); background: currentColor; }
.is-running .segments { animation: breathe 3.4s var(--ease) infinite; }
.is-starting .segments i { animation: segment-light 1.6s linear infinite; animation-delay: calc(var(--index) * .15s); }
.is-stopping .segments i { animation: segment-light 1.6s linear infinite reverse; animation-delay: calc((9 - var(--index)) * .15s); }
.is-stopped .segments i { opacity: .3; }
.small-triangle { width: 7px; height: 8px; clip-path: polygon(0 0, 100% 50%, 0 100%); background: currentColor; margin-left: 2px; }
.diamond-outline, .diamond-echo { position: absolute; width: 25px; height: 25px; border: 1.5px solid currentColor; border-radius: 5px; transform: rotate(45deg); }
.diamond-echo { opacity: 0; }
.is-running .diamond-outline { animation: diamond-breathe 3s var(--ease) infinite; }
.is-starting .diamond-echo { animation: diamond-expand 2.2s var(--ease) infinite; }
.is-stopping .diamond-echo { animation: diamond-expand 2.2s var(--ease) infinite reverse; }
.diamond-plus { font: 22px/1 sans-serif; }
.is-stopped .diamond-outline { border-style: dashed; opacity: .6; }
.badge-mark { display: grid; place-items: center; width: 29px; height: 29px; border-radius: 50%; background: currentColor; position: relative; }
.badge-mark > * { color: var(--card-bg, #191e27); }
.is-running .badge-mark::before { content: ''; position: absolute; inset: -4px; border: 1px solid currentColor; border-radius: inherit; animation: breathe 3s var(--ease) infinite; opacity: .25; }
.badge-loader { width: 14px; height: 14px; border: 2px solid currentColor; border-right-color: transparent; border-radius: 50%; animation: spin 1s linear infinite; }
.is-stopping .badge-mark { animation: breathe 1.8s var(--ease) infinite; }
.is-stopped .badge-mark { background: transparent; border: 1.5px solid currentColor; }
.is-stopped .badge-mark > * { color: inherit; }
@keyframes breathe { 0%, 100% { opacity: .55; } 50% { opacity: 1; } }
@keyframes spin { to { transform: rotate(360deg); } }
@keyframes arrow-light { 0%, 100% { opacity: .35; } 50% { opacity: 1; } }
@keyframes rising { 0%, 100% { transform: translateY(2px) rotate(-90deg); opacity: .4; } 50% { transform: translateY(-2px) rotate(-90deg); opacity: 1; } }
@keyframes falling { 0%, 100% { transform: translateY(-2px) rotate(90deg); opacity: .4; } 50% { transform: translateY(2px) rotate(90deg); opacity: 1; } }
@keyframes lamp-steady { 0%, 100% { opacity: .65; } 50% { opacity: 1; } }
@keyframes lamp-fill { 0%, 20%, 100% { opacity: .15; transform: scaleY(.7); } 55%, 70% { opacity: 1; transform: scaleY(1); } }
@keyframes waveform { 0%, 100% { transform: scaleY(.4); } 50% { transform: scaleY(1); } }
@keyframes wake-wave { 0%, 15% { transform: scaleY(.12); opacity: .3; } 70%, 100% { transform: scaleY(1); opacity: 1; } }
@keyframes segment-light { 0%, 100% { opacity: .2; } 40% { opacity: 1; } }
@keyframes diamond-breathe { 0%, 100% { transform: rotate(45deg) scale(.96); opacity: .6; } 50% { transform: rotate(45deg) scale(1.04); opacity: 1; } }
@keyframes diamond-expand { 0% { transform: rotate(45deg) scale(.7); opacity: .8; } 100% { transform: rotate(45deg) scale(1.4); opacity: 0; } }
.is-still *, .is-still *::before { animation: none !important; }
@media (prefers-reduced-motion: reduce) { *, *::before { animation: none !important; } }
</style>
