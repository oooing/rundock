<script setup lang="ts">
import { ref, watch } from 'vue'
import UiIcon from './UiIcon.vue'

const props = withDefaults(defineProps<{ src?: string; variant?: 'icon' | 'stage' | 'watermark' }>(), { variant: 'icon' })
const loaded = ref(false)
const failed = ref(false)
watch(() => props.src, () => { loaded.value = false; failed.value = false })
</script>

<template>
  <!-- Decorative: the adjacent project name already labels the card. Reserve
       the same space before/after loading, and never show a broken-image glyph. -->
  <span
    v-if="variant !== 'watermark' || (src && !failed)"
    class="project-logo"
    :class="{
      loaded,
      'project-logo-stage': variant === 'stage',
      'project-logo-watermark': variant === 'watermark',
    }"
    aria-hidden="true"
  >
    <UiIcon v-if="!loaded && variant !== 'watermark'" name="grid" :size="variant === 'stage' ? 24 : 20" />
    <img
      v-if="src && !failed"
      :key="src"
      :src="src"
      alt=""
      :width="variant === 'stage' ? 46 : 36"
      :height="variant === 'stage' ? 46 : 36"
      loading="lazy"
      decoding="async"
      draggable="false"
      @load="loaded = true"
      @error="failed = true; loaded = false"
    />
  </span>
</template>

<style scoped>
.project-logo {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 38px;
  width: 38px;
  height: 38px;
  border-radius: 10px;
  color: var(--card-muted, var(--text-dim));
  background: var(--card-panel, var(--bg-elev-2));
}
.project-logo.loaded { background: transparent; }
.project-logo img {
  position: absolute;
  inset: 1px;
  width: 36px;
  height: 36px;
  object-fit: contain;
  border-radius: 9px;
  opacity: 0;
}
.project-logo.loaded img { opacity: 1; }

.project-logo-stage,
.project-logo-stage.loaded {
  flex: 0 0 54px;
  width: 54px;
  height: 54px;
  border-radius: 14px;
  background: color-mix(in srgb, var(--card-fg, #fff) 6%, var(--card-panel, rgba(255, 255, 255, 0.04)));
  border: 1px solid color-mix(in srgb, var(--card-fg, #fff) 12%, transparent);
  box-shadow: 0 10px 24px -10px rgba(0, 0, 0, 0.65);
}
.project-logo-stage img {
  inset: 4px;
  width: 46px;
  height: 46px;
  border-radius: 10px;
}

.project-logo-watermark,
.project-logo-watermark.loaded {
  position: absolute;
  right: -14px;
  top: 26px;
  width: 136px;
  height: 136px;
  border-radius: 0;
  background: transparent;
  opacity: 0.19;
  transform: rotate(-9deg);
  filter: saturate(0.88);
  mask-image: linear-gradient(145deg, transparent 4%, #000 72%);
  pointer-events: none;
  user-select: none;
  transition: opacity 0.25s ease-out;
}
.project-logo-watermark img {
  inset: 0;
  width: 100%;
  height: 100%;
  border-radius: 0;
}
@media (forced-colors: active) { .project-logo-watermark { display: none; } }
</style>
