// A single shared WebSocket to /api/v1/ws with topic subscriptions and
// automatic reconnect. Topics: "jobs", "job:<id>", "config:<component>",
// "logs:<unit>", "logs:?<filter query>" (central log), "services".

export type WsEvent = { topic: string; type: string; ts: string; data?: unknown }
type Handler = (e: WsEvent) => void

class Socket {
  private ws: WebSocket | null = null
  private handlers = new Map<string, Set<Handler>>()
  private retry = 0
  private timer: number | undefined
  private statusListeners = new Set<(up: boolean) => void>()
  up = false

  private url() {
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
    return `${proto}//${location.host}/api/v1/ws`
  }

  private connect() {
    if (this.ws || this.handlers.size === 0) return
    const ws = new WebSocket(this.url())
    this.ws = ws
    ws.onopen = () => {
      this.retry = 0
      this.setUp(true)
      for (const topic of this.handlers.keys()) this.send({ op: 'subscribe', topics: [topic] })
    }
    ws.onmessage = (m) => {
      let e: WsEvent
      try {
        e = JSON.parse(m.data as string)
      } catch {
        return
      }
      const exact = this.handlers.get(e.topic)
      exact?.forEach((h) => h(e))
    }
    ws.onclose = () => {
      this.ws = null
      this.setUp(false)
      if (this.handlers.size === 0) return
      const delay = Math.min(15000, 500 * 2 ** this.retry++)
      this.timer = window.setTimeout(() => this.connect(), delay)
    }
  }

  private setUp(v: boolean) {
    this.up = v
    this.statusListeners.forEach((l) => l(v))
  }

  private send(msg: unknown) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify(msg))
  }

  subscribe(topic: string, h: Handler): () => void {
    let set = this.handlers.get(topic)
    if (!set) {
      set = new Set()
      this.handlers.set(topic, set)
      this.send({ op: 'subscribe', topics: [topic] })
    }
    set.add(h)
    this.connect()
    return () => {
      const s = this.handlers.get(topic)
      if (!s) return
      s.delete(h)
      if (s.size === 0) {
        this.handlers.delete(topic)
        this.send({ op: 'unsubscribe', topics: [topic] })
      }
      if (this.handlers.size === 0) {
        window.clearTimeout(this.timer)
        this.ws?.close()
      }
    }
  }

  onStatus(l: (up: boolean) => void) {
    this.statusListeners.add(l)
    return () => this.statusListeners.delete(l)
  }
}

export const socket = new Socket()
