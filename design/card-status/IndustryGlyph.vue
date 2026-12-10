<script setup lang="ts">
import { computed } from 'vue'
import UiIcon from '../../src/components/UiIcon.vue'
import { states, type State, type Variant } from './data'

const props = defineProps<{ variant: Variant; state: State; still?: boolean }>()
const busy = computed(() => props.state === 'starting' || props.state === 'stopping')
const label = computed(() => states.find(item => item.value === props.state)?.label || '')
</script>

<template>
  <span class="industry-glyph" :class="[variant, state, { still }]">
    <span v-if="variant === 'cloud-check'" class="outline-mark">
      <span v-if="busy" class="waiting-ring"></span>
      <UiIcon v-if="state === 'running'" name="check" :size="17" />
      <UiIcon v-else-if="state === 'failed'" name="close" :size="17" />
      <UiIcon v-else-if="state === 'starting'" name="arrow-right" class="up" :size="14" />
      <span v-else class="stop-mark"></span>
    </span>

    <span v-else-if="variant === 'material-ring'" class="round-mark">
      <span v-if="busy" class="waiting-ring"></span>
      <span v-if="state === 'running'" class="solid-dot"></span>
      <UiIcon v-else-if="state === 'failed'" name="alert-circle" :size="25" />
      <UiIcon v-else-if="state === 'starting'" name="arrow-right" class="up" :size="12" />
      <span v-else class="stop-mark"></span>
    </span>

    <span v-else-if="variant === 'dock-dot' || variant === 'presence-corner'" class="project-symbol">
      <UiIcon name="grid" :size="22" class="project-icon" />
      <span class="attached-indicator">
        <span v-if="busy" class="waiting-ring"></span>
        <span v-if="state === 'running'" class="solid-dot"></span>
        <UiIcon v-else-if="state === 'failed'" name="close" :size="10" />
        <UiIcon v-else-if="state === 'starting'" name="arrow-right" class="up" :size="9" />
        <span v-else-if="state === 'stopping'" class="stop-mark"></span>
        <span v-else class="hollow-dot"></span>
      </span>
    </span>

    <span v-else-if="variant === 'material-line'" class="line-mark">
      <UiIcon v-if="state === 'failed'" name="alert-circle" :size="22" />
      <template v-else>
        <span v-if="busy" class="rail"><i></i></span>
        <span v-else-if="state === 'running'" class="steady-line"></span>
        <span v-else class="empty-line"></span>
        <UiIcon v-if="state === 'starting'" name="arrow-right" :size="11" class="line-cue" />
        <span v-else-if="state === 'stopping'" class="stop-mark line-cue"></span>
      </template>
    </span>

    <span v-else-if="variant === 'status-label'" class="status-label-content">
      <span class="label-symbol">
        <span v-if="busy" class="waiting-ring"></span>
        <UiIcon v-if="state === 'running'" name="check" :size="13" />
        <UiIcon v-else-if="state === 'failed'" name="close" :size="13" />
        <UiIcon v-else-if="state === 'starting'" name="arrow-right" class="up" :size="10" />
        <span v-else class="stop-mark"></span>
      </span>
      <span>{{ label }}</span>
    </span>
  </span>
</template>

<style scoped>
.industry-glyph { display: grid; place-items: center; position: relative; width: 46px; height: 42px; }
.outline-mark, .round-mark { display: grid; place-items: center; position: relative; width: 28px; height: 28px; }
.outline-mark { border: 1.8px solid currentColor; border-radius: 50%; }
.cloud-check.starting .outline-mark, .cloud-check.stopping .outline-mark { border-color: transparent; }
.round-mark { border: 2px solid color-mix(in srgb, currentColor 28%, transparent); border-radius: 50%; }
.material-ring.failed .round-mark { border-color: transparent; }
.solid-dot { display: block; width: 9px; height: 9px; border-radius: 50%; background: currentColor; }
.stop-mark { display: block; width: 7px; height: 7px; border: 1.5px solid currentColor; border-radius: 1px; }
.stopping .stop-mark { background: currentColor; }
.waiting-ring { position: absolute; inset: -2px; border: 2px solid transparent; border-top-color: currentColor; border-left-color: currentColor; border-radius: 50%; animation: industry-turn 1.2s linear infinite; }
.stopping .waiting-ring { animation-direction: reverse; }
.up { transform: rotate(-90deg); }
.project-symbol { position: relative; width: 36px; height: 36px; display: grid; place-items: center; }
.project-icon { color: var(--card-muted); }
.attached-indicator { position: absolute; display: grid; place-items: center; width: 13px; height: 13px; background: var(--card-bg); border-radius: 50%; }
.dock-dot .attached-indicator { bottom: -7px; left: 11.5px; }
.dock-dot.running .solid-dot { width: 5px; height: 5px; background: var(--card-fg); }
.dock-dot.stopped .hollow-dot { width: 4px; height: 4px; border: 1px solid currentColor; border-radius: 50%; }
.presence-corner .attached-indicator { right: -2px; bottom: -1px; box-shadow: 0 0 0 2px var(--card-bg); }
.presence-corner .solid-dot { width: 10px; height: 10px; }
.presence-corner .hollow-dot { width: 10px; height: 10px; border: 1.5px solid currentColor; border-radius: 50%; }
.attached-indicator .waiting-ring { inset: 0; border-width: 1.5px; }
.attached-indicator .stop-mark { width: 5px; height: 5px; border-width: 1px; }
.attached-indicator:has(.waiting-ring) { width: 15px; height: 15px; }
.line-mark { position: relative; display: grid; place-items: center; width: 36px; height: 28px; }
.steady-line { width: 25px; height: 5px; border-radius: 4px; background: currentColor; }
.empty-line { width: 25px; height: 5px; border-radius: 4px; border: 1px solid currentColor; }
.rail { display: block; overflow: hidden; position: relative; width: 34px; height: 4px; border-radius: 3px; background: color-mix(in srgb, currentColor 18%, transparent); }
.rail i { display: block; width: 12px; height: 100%; border-radius: inherit; background: currentColor; animation: industry-slide 1.4s cubic-bezier(.45, 0, .55, 1) infinite; }
.stopping .rail i { animation-direction: reverse; }
.line-cue { position: absolute; bottom: -4px; right: 0; }
.line-cue.stop-mark { width: 5px; height: 5px; bottom: -1px; }
.status-label { width: 86px; }
.status-label-content { display: inline-flex; gap: 6px; align-items: center; white-space: nowrap; font-size: 11px; font-weight: 500; padding: 6px 8px; border: 1px solid transparent; border-radius: 5px; }
.status-label.running .status-label-content { background: #d0efdc; color: #145c36; border-color: #a4d6b8; }
.status-label.starting .status-label-content,
.status-label.stopping .status-label-content { background: #ffedc2; color: #76500c; border-color: #e3cc91; }
.status-label.stopped .status-label-content { background: #e7ebf0; color: #475569; border-color: #cbd2dc; }
.status-label.failed .status-label-content { background: #f8ced5; color: #982238; border-color: #e7a3af; }
.label-symbol { position: relative; display: grid; place-items: center; width: 14px; height: 14px; }
.label-symbol .waiting-ring { border-width: 1.5px; }
.label-symbol .stop-mark { width: 6px; height: 6px; }
@keyframes industry-turn { to { transform: rotate(360deg); } }
@keyframes industry-slide { from { transform: translateX(-12px); } to { transform: translateX(34px); } }
.still *, .still *::before { animation: none !important; }
.still .rail i { transform: translateX(10px); }
@media (prefers-reduced-motion: reduce) { * { animation: none !important; } .rail i { transform: translateX(10px); } }
</style>
