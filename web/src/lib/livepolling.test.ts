// No status query polls slower than 5 s: the live-status rule. Each
// refetchInterval above 5000 left in the web app must be listed here with the
// reason it is not status.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { STATUS_POLL_MAX, applyEvent, liveInterval, wsUrl } from './livelogic.ts'

const ALLOWED: Record<string, string> = {
  'components/backup/ScheduledBackups.tsx|runsKey': 'history of backup runs',
  'components/charging/Records.tsx|': 'charging records (history)',
  'components/ha/HAActions.tsx|ha-archives': 'list of stored archives',
  'components/ha/shared.tsx|ha-settings': 'settings form data',
  'components/ha/shared.tsx|ha-events': 'event history',
  'components/system/OSUpdates.tsx|os-updates': 'availability check of package updates, slow on purpose',
  'routes/alerts.tsx|alerts': 'alert history (the active list is live)',
  'routes/calls.tsx|': 'usage report over a date range',
  'routes/mms.tsx|mms-phones': 'directory search',
  'routes/network/routing/dialogs.tsx|routing-config': 'settings form data',
  'routes/testphone.tsx|': 'test run history',
  'routes/ha.tsx|ha-archives': 'list of stored archives',
}

function walk(dir: string, out: string[] = []): string[] {
  for (const n of readdirSync(dir)) {
    const p = join(dir, n)
    if (statSync(p).isDirectory()) walk(p, out)
    else if (/\.tsx?$/.test(n) && !/\.test\./.test(n)) out.push(p)
  }
  return out
}

test('every refetchInterval above 5 s is listed as not status', () => {
  const root = new URL('..', import.meta.url).pathname
  const bad: string[] = []
  const used = new Set<string>()
  for (const f of walk(root)) {
    const rel = f.slice(root.length)
    const lines = readFileSync(f, 'utf8').split('\n')
    lines.forEach((l, i) => {
      if (!l.includes('refetchInterval')) return
      const nums = (l.split('refetchInterval')[1].match(/\b\d[\d_]*\b/g) ?? []).map((x) => Number(x.replace(/_/g, '')))
      if (!nums.some((n) => n > STATUS_POLL_MAX)) return
      const ctx = lines.slice(Math.max(0, i - 12), i + 1).join('\n')
      const keys = [...ctx.matchAll(/queryKey:\s*(?:\[\s*["']([\w-]+)["']|(\w+))/g)]
      const k = keys.length ? (keys[keys.length - 1][1] ?? keys[keys.length - 1][2]) : ''
      const key = `${rel}|${k}`
      if (ALLOWED[key] !== undefined || ALLOWED[`${rel}|`] !== undefined) used.add(ALLOWED[key] !== undefined ? key : `${rel}|`)
      else bad.push(`${rel}:${i + 1} (${k})`)
    })
  }
  assert.deepEqual(bad, [], 'slow polling of a status query: use useLiveQuery or poll at 5 s or faster')
  for (const k of Object.keys(ALLOWED)) assert.ok(used.has(k), `stale allowlist entry ${k}`)
})

test('liveInterval: off while the socket delivers, 5 s at most while it does not', () => {
  assert.equal(liveInterval(true, false, 3000), false)
  assert.equal(liveInterval(false, false, 3000), 3000)
  assert.equal(liveInterval(false, false, 30000), STATUS_POLL_MAX)
  assert.equal(liveInterval(false, false, false), STATUS_POLL_MAX)
  assert.equal(liveInterval(true, true), STATUS_POLL_MAX)
})

test('applyEvent: update sets, changed invalidates, error and denied fall back', () => {
  let set: unknown = null
  let inv = 0
  assert.equal(applyEvent({ topic: 't', type: 'update', data: { a: 1 } }, (d) => (set = d), () => inv++), true)
  assert.deepEqual(set, { a: 1 })
  assert.equal(applyEvent({ topic: 't', type: 'changed' }, () => {}, () => inv++), true)
  assert.equal(inv, 1)
  assert.equal(applyEvent({ topic: 't', type: 'denied' }, () => {}, () => {}), false)
  assert.equal(applyEvent({ topic: 't', type: 'error' }, () => {}, () => {}), false)
  assert.equal(applyEvent({ topic: 't', type: 'subscribed' }, () => {}, () => {}), true)
})

test('wsUrl carries the proxy prefix', () => {
  assert.equal(wsUrl('https:', 'h:1', ''), 'wss://h:1/api/v1/ws')
  assert.equal(wsUrl('http:', 'h', '/p/ims'), 'ws://h/p/ims/api/v1/ws')
})
