// Bootstrap HTTP once. After the first handshake, WSClient owns reconnects.
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { pingSidecar } from '@/api/base'
import { wsClient } from '@/api/ws'

export const useConnectionStore = defineStore('connection', () => {
  const sidecarReady = ref(false)
  const error = ref('')
  let stop: (() => void) | undefined

  function startPolling() {
    if (stop) return
    let closed = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let detach: (() => void) | undefined

    function ready() {
      clearTimeout(timer)
      detach?.()
      sidecarReady.value = true
    }

    async function check() {
      error.value = ''
      try {
        if (await pingSidecar(2000)) {
          if (closed) return
          // Subscribe before loading. A late hello (HTTP-only fallback) still
          // triggers a full reconciliation, covering the missed-event window.
          detach = wsClient.on(msg => { if (msg.type === 'hello') ready() })
          timer = setTimeout(ready, 300)
          wsClient.connect()
          return
        }
      } catch (cause) {
        if (!closed) error.value = cause instanceof Error ? cause.message : String(cause)
      }
      if (!closed) timer = setTimeout(check, 3000)
    }

    stop = () => {
      closed = true
      clearTimeout(timer)
      detach?.()
      wsClient.disconnect()
      sidecarReady.value = false
      stop = undefined
    }
    void check()
  }

  return { sidecarReady, error, startPolling, stopPolling: () => stop?.() }
})
