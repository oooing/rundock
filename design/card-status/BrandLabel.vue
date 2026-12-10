<script setup lang="ts">
import { computed } from 'vue'
import UiIcon from '../../src/components/UiIcon.vue'
import { states, type State, type Variant } from './data'

const props = defineProps<{ variant: Variant; state: State; still?: boolean }>()
const label = computed(() => states.find(item => item.value === props.state)?.label || '')
const busy = computed(() => props.state === 'starting' || props.state === 'stopping')
const attached = computed(() => props.variant === 'apple-neutral' || props.variant === 'fusion-compact')
const usesDot = computed(() => ['apple-solid', 'apple-neutral', 'meta-quiet', 'fusion-compact'].includes(props.variant))
</script>

<template>
  <span class="brand-status" :class="[variant, state, { still, attached }]">
    <UiIcon v-if="attached" class="project-symbol" name="grid" :size="22" />
    <span class="status-symbol" aria-hidden="true">
      <span v-if="busy" class="wait-ring"></span>
      <span v-else-if="state === 'running' && usesDot" class="status-dot"></span>
      <UiIcon v-else-if="state === 'running'" name="check" :size="14" />
      <UiIcon v-else-if="state === 'failed'" :name="variant === 'fusion-split' ? 'alert-circle' : 'close'" :size="14" />
      <span v-else class="stop-mark"></span>
    </span>
    <span v-if="!attached" class="status-text">{{ label }}</span>
  </span>
</template>

<style scoped>
.brand-status {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  width: max-content;
  color: inherit;
  font-size: 12px;
  line-height: 20px;
  white-space: nowrap;
  cursor: default;
}
.status-text { color: var(--card-muted); }
.failed .status-text { color: inherit; }
.status-symbol {
  position: relative;
  display: grid;
  place-items: center;
  width: 16px;
  height: 16px;
  flex: 0 0 16px;
}
.status-dot { width: 8px; height: 8px; border-radius: 50%; background: currentColor; }
.stop-mark { width: 7px; height: 7px; border: 1.5px solid currentColor; border-radius: 1px; }
.wait-ring {
  width: 13px;
  height: 13px;
  border: 1.5px solid currentColor;
  border-right-color: transparent;
  border-radius: 50%;
  animation: status-wait 1.1s linear infinite;
}
.stopping .wait-ring { animation-direction: reverse; border-radius: 4px; }

/* A service-list indicator: a quiet dot and a separate text label. */
.apple-solid .status-symbol { width: 12px; flex-basis: 12px; }
.apple-solid.stopped .stop-mark { width: 8px; height: 8px; border-radius: 50%; }

/* The mark belongs to the project icon, not to a container around the label. */
.attached { position: relative; display: grid; place-items: center; width: 36px; height: 36px; }
.project-symbol { color: var(--card-muted); }
.attached .status-symbol { position: absolute; }
.apple-neutral .status-symbol { bottom: -7px; left: 10px; width: 16px; height: 12px; }
.apple-neutral .status-dot { width: 5px; height: 5px; }
.apple-neutral .wait-ring { width: 9px; height: 9px; }
.apple-neutral .stop-mark { width: 5px; height: 5px; border-radius: 50%; }
.apple-neutral.failed .status-symbol :deep(svg) { width: 10px; height: 10px; }

/* Astryx supports a symbol inside a status dot. Only this small mark is filled. */
.meta-solid:not(.starting):not(.stopping):not(.stopped) .status-symbol {
  border-radius: 50%;
  background: currentColor;
}
.meta-solid .status-symbol :deep(svg) { width: 11px; height: 11px; stroke-width: 2.6; color: var(--card-bg); }
.meta-solid .status-text { color: var(--card-fg); }
.meta-solid.failed .status-text { color: inherit; }
.meta-quiet { gap: 5px; font-size: 11px; }
.meta-quiet .status-symbol { width: 10px; height: 14px; flex-basis: 10px; }
.meta-quiet .status-dot { width: 6px; height: 6px; }
.meta-quiet .wait-ring { width: 10px; height: 10px; }
.meta-quiet.failed { font-weight: 600; }

/* Fusion's dot position and custom-icon badge are adapted to service states. */
.fusion-compact .status-symbol {
  right: 0;
  bottom: 0;
  width: 13px;
  height: 13px;
  border-radius: 50%;
  outline: 3px solid var(--card-bg);
  background: var(--card-bg);
}
.fusion-compact .status-dot { width: 9px; height: 9px; }
.fusion-compact.failed .status-symbol { background: currentColor; }
.fusion-compact.failed .status-symbol :deep(svg) { width: 10px; height: 10px; stroke-width: 2.6; color: var(--card-bg); }
.fusion-compact .wait-ring { width: 11px; height: 11px; }
.fusion-split { gap: 6px; }
.fusion-split .status-symbol { width: 15px; flex-basis: 15px; }
.fusion-split .status-symbol :deep(svg) { stroke-width: 2; }
.fusion-split .status-text { color: inherit; }

@keyframes status-wait { to { transform: rotate(360deg); } }
.still .wait-ring { animation: none; }
@media (prefers-reduced-motion: reduce) { .wait-ring { animation: none; } }
</style>
