import { describe, expect, it } from 'vitest'
import { componentSubgroups, groupComponents, tabbedPageOf } from './componentNav'

const names = ['pcscf', 'icscf', 'scscf', 'pyhss', 'rtpengine', 'mariadb', 'redis', 'dns', 'hosts', 'chrony', 'monitoring', 'asterisk', 'smsc', 'tas', 'mmtel', 'chfgw', 'mms', 'mm1', 'conference', 'voicemail', 'grafana', 'newthing']
const comps = names.map((n) => ({ name: n, title: n }))

describe('component nav', () => {
  it('places every component exactly once', () => {
    const groups = groupComponents(comps)
    const all = groups.flatMap((g) => g.entries.flatMap((e) => e.names))
    expect([...all].sort()).toEqual([...names].sort())
  })
  it('merges tabbed pages into one entry', () => {
    const flat = groupComponents(comps).flatMap((g) => g.entries)
    expect(flat.find((e) => e.name === 'redis')?.names).toEqual(['redis', 'mariadb'])
    expect(flat.find((e) => e.name === 'dns')?.names).toEqual(['dns', 'hosts'])
    expect(flat.some((e) => e.name === 'hosts' || e.name === 'mariadb')).toBe(false)
  })
  it('puts unknown components in Other and skips empty groups', () => {
    const groups = groupComponents([{ name: 'newthing', title: 'x' }])
    expect(groups.map((g) => g.key)).toEqual(['other'])
  })
  it('knows tab pages', () => {
    expect(tabbedPageOf('hosts')?.key).toBe('dns')
    expect(tabbedPageOf('pcscf')).toBeUndefined()
    expect(componentSubgroups.length).toBeGreaterThan(3)
  })
})
