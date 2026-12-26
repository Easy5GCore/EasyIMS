// The pure parts of live status (lib/live.ts), kept free of imports so
// livelogic.test.ts can run them under node.

/** No status refreshes slower than this (ms). */
export const STATUS_POLL_MAX = 5000

/** The websocket URL: it carries the path prefix EasyManager's proxy serves the app under. */
export function wsUrl(protocol: string, host: string, base: string): string {
  const proto = protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${host}${base}/api/v1/ws`
}

/** The REST refetch interval of a live query: off while the socket delivers the
 * topic, 5 s (or the caller's faster one) while the socket is down or the topic
 * failed or was denied. */
export function liveInterval(socketUp: boolean, topicFailed: boolean, wanted?: number | false): number | false {
  if (socketUp && !topicFailed) return false
  const w = typeof wanted === 'number' && wanted > 0 ? wanted : STATUS_POLL_MAX
  return Math.min(w, STATUS_POLL_MAX)
}

export type TopicEvent = { topic: string; type: string; data?: unknown }

/** applyEvent routes one topic event: update stores the data, changed
 * invalidates, error and denied send the query back to polling. It returns
 * whether the topic works. */
export function applyEvent(e: TopicEvent, set: (data: unknown) => void, invalidate: () => void): boolean {
  switch (e.type) {
    case 'update':
      set(e.data)
      return true
    case 'changed':
      invalidate()
      return true
    case 'error':
    case 'denied':
      return false
    default:
      return true
  }
}
