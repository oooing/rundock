import { computed, nextTick, onUnmounted, ref, shallowRef, watch, type Ref } from 'vue'
import { api } from '@/api/http'
import { WSClient } from '@/api/ws'
import type { AppView, LogEntry } from '@/types'

const pageSize = 500
const liveWindow = 2000

/** Subscribe only while a log drawer is open. The server decides which run is latest. */
export function useRunLogs(id: () => string, app: Ref<AppView | undefined>, body: Ref<HTMLElement | null>) {
  const lines = shallowRef<LogEntry[]>([])
  const keyword = ref('')
  const autoScroll = ref(true)
  const error = ref('')
  const loading = ref(false)
  const filtered = computed(() => {
    const query = keyword.value.toLowerCase()
    return query ? lines.value.filter(line => line.text.toLowerCase().includes(query)) : lines.value
  })
  let paused = false
  let runId = ''
  let older = false
  let pending: LogEntry[] = []
  let request = 0
  let flushTimer: ReturnType<typeof setTimeout> | undefined
  let searchTimer: ReturnType<typeof setTimeout> | undefined

  function scrollBottom() {
    if (body.value) body.value.scrollTop = body.value.scrollHeight
  }

  function flush() {
    flushTimer = undefined
    if (!pending.length || loading.value) return
    // A short-lived run may have started and stopped during the HTTP read.
    // One fresh read per batch also covers a missed status notification.
    if (pending.some(line => line.appRunId !== runId)) {
      pending = []
      void read()
      return
    }
    const next = lines.value.slice()
    // While a history request was in flight the same rows may have arrived twice.
    let last = 0
    for (let i = next.length - 1; i >= 0 && !last; i--) last = next[i].id
    const query = keyword.value.toLowerCase()
    for (const line of pending) {
      if (line.id && line.id <= last) continue
      if (line.id) last = line.id
      if (!query || line.text.toLowerCase().includes(query)) next.push(line)
    }
    pending = []
    if (next.length === lines.value.length) return
    if (!autoScroll.value && next.length > liveWindow) {
      // Keep a paused reader's current view stable. The DB remains authoritative.
      paused = true
      return
    }
    if (autoScroll.value && next.length > liveWindow) {
      next.splice(0, next.length - liveWindow)
      older = true
    }
    lines.value = next
    if (autoScroll.value) void nextTick(scrollBottom)
  }

  function scheduleFlush() {
    if (flushTimer === undefined) flushTimer = setTimeout(flush, 45)
  }

  async function read(before?: number) {
    clearTimeout(searchTimer)
    const current = ++request
    loading.value = true
    error.value = ''
    try {
      const result = await api.logs(id(), { before, limit: pageSize, keyword: keyword.value })
      if (current !== request) return
      if (before && result.runId !== runId) {
        void read()
        return
      }
      if (!before) paused = false
      runId = result.runId
      const page = result.logs || []
      older = page.length === pageSize
      const prevHeight = body.value?.scrollHeight ?? 0
      const prevTop = body.value?.scrollTop ?? 0
      lines.value = before ? [...page, ...lines.value] : page
      await nextTick()
      if (current !== request) return
      if (before && body.value) body.value.scrollTop = prevTop + body.value.scrollHeight - prevHeight
      else if (autoScroll.value) scrollBottom()
    } catch (cause) {
      if (current === request) error.value = cause instanceof Error ? cause.message : String(cause)
    } finally {
      if (current === request) {
        loading.value = false
        if (pending.length) scheduleFlush()
      }
    }
  }

  function loadHistory() { return read() }

  function previousPage() {
    const first = lines.value[0]
    if (older && !loading.value && first?.id && body.value && body.value.scrollTop <= 2) void read(first.id)
  }

  function clearAndReload() {
    if (keyword.value) keyword.value = ''
    else void read()
  }

  watch(autoScroll, enabled => {
    if (enabled && paused) void read()
    else if (enabled) scrollBottom()
  })

  watch(keyword, value => {
    request++
    clearTimeout(searchTimer)
    loading.value = true
    if (value) searchTimer = setTimeout(loadHistory, 170)
    else void read()
  })

  watch(id, (appId, _old, cleanup) => {
    clearTimeout(searchTimer)
    paused = false
    runId = ''
    pending = []
    lines.value = []
    loading.value = true
    request++
    // Start after subscription so no output can fall between history and live.
    // HTTP still works when a WebSocket is unavailable.
    const fallback = setTimeout(loadHistory, 300)
    const client = new WSClient('logs=' + encodeURIComponent(appId))
    const unsubscribe = client.on(message => {
      if (message.type === 'hello') {
        clearTimeout(fallback)
        // On reconnect, fill any gap since the previous socket closed.
        void read()
        return
      }
      if (message.appId !== appId || message.type !== 'app:log' || !message.log) return
      if (paused && !loading.value && message.log.appRunId === runId) return
      pending.push(message.log)
      if (pending.length >= liveWindow * 2) pending = pending.slice(-liveWindow)
      scheduleFlush()
    })
    client.connect()
    cleanup(() => {
      clearTimeout(fallback)
      clearTimeout(searchTimer)
      clearTimeout(flushTimer)
      flushTimer = undefined
      unsubscribe()
      client.disconnect()
    })
  }, { immediate: true })

  watch([id, () => app.value?.runId, () => app.value?.lastStartedAt], ([nextId], [previousId]) => {
    if (nextId !== previousId) return
    runId = ''
    pending = []
    lines.value = []
    void read()
  })

  onUnmounted(() => {
    clearTimeout(searchTimer)
    clearTimeout(flushTimer)
    request++
  })

  return { keyword, autoScroll, filtered, loading, error, loadHistory, previousPage, clearAndReload }
}
