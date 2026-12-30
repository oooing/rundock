<script setup lang="ts">
import { tr } from '@/i18n'

import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRunLogs } from '@/composables/useRunLogs'
import { useAppsStore } from '@/stores/apps'

const props = defineProps<{ appId: string }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const apps = useAppsStore()

const bodyRef = ref<HTMLElement | null>(null)
const drawerRef = ref<HTMLElement | null>(null)
let previousFocus: HTMLElement | null = null

const app = computed(() => apps.apps.find((a) => a.id === props.appId))
const { keyword, autoScroll, filtered, loading, error, loadHistory, previousPage, clearAndReload } =
  useRunLogs(() => props.appId, app, bodyRef)

function levelTag(level: string) {
  if (level === 'error') return 'ERR'
  if (level === 'warn') return 'WRN'
  if (level === 'debug') return 'DBG'
  return '   '
}

onMounted(() => {
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  drawerRef.value?.focus()
})

onUnmounted(() => {
  if (previousFocus?.isConnected) previousFocus.focus()
})
</script>

<template>
  <div class="overlay" @click.self="emit('close')" @keydown.esc.stop.prevent="emit('close')">
    <div ref="drawerRef" class="drawer" role="dialog" aria-modal="true" :aria-label="tr('日志 —') + ' ' + (app?.name || appId)" tabindex="-1">
      <header class="d-head">
        <div class="d-title">
          <h3>{{ tr("日志 —") }} {{ app?.name || appId }}</h3>
          <span class="badge" :class="app?.status" v-if="app">
            <span class="dot"></span>{{ app.status }}
          </span>
        </div>
        <div class="d-tools">
          <label class="auto">
            <input type="checkbox" v-model="autoScroll" /> {{ tr("自动滚动") }}
          </label>
          <input
            v-model="keyword"
            :placeholder="tr('搜索 / 过滤')"
            @keyup.enter="loadHistory"
            class="search"
          />
          <button class="ghost icon" @click="clearAndReload" :title="tr('重新加载')">↻</button>
          <button class="ghost icon" @click="emit('close')" :title="tr('关闭')">✕</button>
        </div>
      </header>

      <div class="d-body" ref="bodyRef" @scroll.passive="previousPage">
        <p v-if="app?.runtimeCheck?.state === 'running'" class="no-logs">{{ tr('当前仅显示已保存的历史日志，未连接到现有进程的实时输出。') }}</p>
        <div v-if="error" class="no-logs" role="alert">{{ error }}</div>
        <div v-else-if="filtered.length === 0 && !loading" class="no-logs">{{ tr("暂无日志") }}</div>
        <div
          v-for="(l, index) in filtered"
          :key="l.id || `local-${index}`"
          class="log-line"
          :class="[l.stream, l.level]"
        >
          <span class="ts">{{ (l.ts || '').slice(11, 19) || '--:--:--' }}</span>
          <span class="lvl">{{ levelTag(l.level) }}</span>
          <span class="stream" v-if="l.stream === 'event'">EVT</span>
          <span class="txt">{{ l.text }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  justify-content: flex-end;
  z-index: 90;
}
.drawer {
  width: 70%;
  max-width: 900px;
  min-width: 480px;
  background: var(--bg-elev);
  border-left: 1px solid var(--border);
  display: flex;
  flex-direction: column;
}
.d-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border);
  gap: 12px;
}
.d-title {
  display: flex;
  align-items: center;
  gap: 10px;
}
.d-title h3 {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
}
.d-tools {
  display: flex;
  align-items: center;
  gap: 8px;
}
.auto {
  font-size: 12px;
  color: var(--text-dim);
  display: flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
}
.search {
  width: 160px;
}
.d-body {
  flex: 1;
  overflow: auto;
  padding: 8px 12px;
  font-family: 'JetBrains Mono', 'Cascadia Code', Consolas, monospace;
  font-size: 12px;
  line-height: 1.5;
  background: var(--bg);
}
.no-logs {
  color: var(--text-faint);
  text-align: center;
  padding: 40px;
}
.log-line {
  display: flex;
  gap: 8px;
  white-space: pre-wrap;
  word-break: break-all;
  padding: 1px 0;
}
.log-line .ts {
  color: var(--text-faint);
  flex-shrink: 0;
}
.log-line .lvl {
  color: var(--text-faint);
  flex-shrink: 0;
  width: 3ch;
}
.log-line .stream {
  color: var(--purple);
  flex-shrink: 0;
  font-size: 10px;
  opacity: 0.85;
}
.log-line.stderr,
.log-line.error {
  color: var(--red);
}
.log-line.warn {
  color: var(--amber);
}
.log-line.debug .txt {
  color: var(--text-dim);
}
.log-line.event .txt {
  color: var(--purple);
  font-style: italic;
}
</style>
