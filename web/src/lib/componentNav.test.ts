import { describe, expect, it } from 'vitest'
import { componentSubgroups, groupComponents, tabbedPageOf } from './componentNav'

const names = ['pcscf', 'icscf', 'scscf', 'pyhss', 'rtpengine', 'mariadb', 'redis', 'dns', 'hosts', 'chrony', 'monitoring', 'asterisk', 'smsc', 'tas', 'mmtel', 'chfgw', 'mms', 'mm1', 'conference', 'voicemail', 'grafana', 'newthing']
const comps = names.map((n) => ({ name: n, title: n }))

describe('component nav', () => {
  it('places every component exactly once', () => {
    const groups = groupComponents(comps)
    const all = groups.flatMap((g) => g.entries.flatMap((e) => e.names))
    expect([...all].sort()).toEqual(names.filter((n) => n !== 'dns').sort())
  })
  it('merges tabbed pages into one entry', () => {
    const flat = groupComponents(comps).flatMap((g) => g.entries)
    expect(flat.find((e) => e.name === 'redis')?.names).toEqual(['redis', 'mariadb'])
    expect(flat.some((e) => e.name === 'mariadb')).toBe(false)
  })
  it('keeps BIND out of the sidebar (it lives on the DNS page)', () => {
    const flat = groupComponents(comps).flatMap((g) => g.entries)
    expect(flat.some((e) => e.names.includes('dns'))).toBe(false)
    expect(flat.find((e) => e.name === 'hosts')?.names).toEqual(['hosts'])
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
