import test from 'node:test'
import assert from 'node:assert/strict'
import { anyRebased, choiceFor, conflictCount, resolutionsFor, withChoice, type Choices } from './stalefile.ts'

const files = [
  { path: '/etc/a.cfg', rebased: true, conflicts: [{ id: 'x1' }, { id: 'x2' }] },
  { path: '/etc/b.cfg', conflicts: [{ id: 'y1' }] },
  { path: '/etc/c.cfg' },
]

test('conflicts default to keeping the live lines', () => {
  assert.equal(choiceFor({}, '/etc/a.cfg', 'x1'), 'live')
  const r = resolutionsFor(files, {})
  assert.deepEqual(r, { '/etc/a.cfg': { x1: 'live', x2: 'live' }, '/etc/b.cfg': { y1: 'live' } })
})

test('using my edit is an explicit choice for that conflict only', () => {
  const c: Choices = withChoice({}, '/etc/a.cfg', 'x2', 'mine')
  assert.deepEqual(resolutionsFor(files, c), { '/etc/a.cfg': { x1: 'live', x2: 'mine' }, '/etc/b.cfg': { y1: 'live' } })
})

test('no conflicts, no resolutions', () => {
  assert.equal(resolutionsFor([{ path: '/x' }], {}), undefined)
  assert.equal(resolutionsFor(null, {}), undefined)
  assert.equal(conflictCount(files), 3)
  assert.equal(conflictCount(undefined), 0)
})

test('rebased files are noticed', () => {
  assert.equal(anyRebased(files), true)
  assert.equal(anyRebased([{ path: '/x' }]), false)
})
