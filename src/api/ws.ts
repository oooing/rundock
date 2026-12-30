// WebSocket 客户端：连接 sidecar /ws，自动重连，分发消息给订阅者。
import { getWsURL } from './base'
import type { WSMessage } from '@/types'

type Handler = (msg: WSMessage) => void

export class WSClient {
  constructor(private readonly query: string) {}

  private ws: WebSocket | null = null
  private handlers = new Set<Handler>()
  private reconnectTimer: number | null = null

  connect() {
    if (this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) {
      return
    }
    this.cancelReconnect()
    let ws: WebSocket
    try {
      ws = new WebSocket(`${getWsURL()}?${this.query}`)
    } catch {
      this.scheduleReconnect()
      return
    }
    this.ws = ws
    ws.onclose = () => {
      if (this.ws !== ws) return
      this.ws = null
      this.scheduleReconnect()
    }
    ws.onerror = () => ws.close()
    ws.onmessage = (ev) => {
      if (this.ws !== ws) return
      try {
        const msg = JSON.parse(ev.data) as WSMessage
        this.handlers.forEach((h) => h(msg))
      } catch {
        /* ignore malformed */
      }
    }
  }

  private scheduleReconnect() {
    if (this.reconnectTimer != null) return
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null
      this.connect()
    }, 2000)
  }

  private cancelReconnect() {
    if (this.reconnectTimer != null) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
  }

  disconnect() {
    this.cancelReconnect()
    const ws = this.ws
    this.ws = null
    ws?.close()
  }

  on(handler: Handler): () => void {
    this.handlers.add(handler)
    return () => this.handlers.delete(handler)
  }
}

export const wsClient = new WSClient('scope=dashboard')
