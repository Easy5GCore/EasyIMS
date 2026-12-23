/**
 * How the Components section of the sidebar is organised, and which
 * component pages share one page with tabs. The component list itself comes
 * from the server (the catalog of managed components); this only groups it.
 */

export type NavSub = { key: string; title: string; members: string[] }

/** Sidebar subgroups, in order, with their components in order. A component no
 * subgroup lists shows in "Other" at the end. */
export const componentSubgroups: NavSub[] = [
  { key: 'sip', title: 'SIP core', members: ['pcscf', 'icscf', 'scscf', 'tas', 'mmtel'] },
  { key: 'subscriber', title: 'Subscriber data & Diameter', members: ['pyhss', 'chfgw'] },
  { key: 'media', title: 'Media & voice', members: ['rtpengine', 'asterisk', 'voicemail', 'conference'] },
  { key: 'messaging', title: 'Messaging', members: ['smsc', 'mms', 'mm1'] },
  { key: 'datastores', title: 'Data stores', members: ['redis', 'mariadb'] },
  { key: 'platform', title: 'Platform', members: ['hosts', 'chrony', 'monitoring', 'grafana'] },
]

export type TabbedPage = {
  key: string
  /** The sidebar entry's title for the page. */
  title: string
  /** The components that are its tabs, in order; the first is the entry. */
  tabs: { name: string; label: string }[]
}

/** Component pages that hold several components as tabs. Every tab keeps its
 * own URL, /config/<component>, so old links and deep links still work. */
export const tabbedPages: TabbedPage[] = [
  {
    key: 'dns',
    title: 'DNS (BIND)',
    tabs: [
      { name: 'dns', label: 'DNS (BIND)' },
      { name: 'hosts', label: 'Hosts file' },
    ],
  },
  {
    key: 'datastores',
    title: 'Redis & MariaDB',
    tabs: [
      { name: 'redis', label: 'Redis' },
      { name: 'mariadb', label: 'MariaDB' },
    ],
  },
]

/** The tabbed page a component belongs to, if any. */
export function tabbedPageOf(component: string): TabbedPage | undefined {
  return tabbedPages.find((p) => p.tabs.some((t) => t.name === component))
}

export type NavEntry = {
  /** The component the entry links to. */
  name: string
  title: string
  /** Every component that makes the entry current (the page's tabs). */
  names: string[]
}

export type NavGroupModel = { key: string; title: string; entries: NavEntry[] }

/** The sidebar's subgroups for the given components: tabbed pages are one
 * entry, empty subgroups are left out. */
export function groupComponents(allComps: { name: string; title: string }[]): NavGroupModel[] {
  // BIND lives on the DNS page now, not in the Components list.
  const comps = allComps.filter((c) => c.name !== 'dns')
  const byName = new Map(comps.map((c) => [c.name, c]))
  const placed = new Set<string>()
  const out: NavGroupModel[] = []
  const build = (sub: NavSub, extra: string[] = []) => {
    const entries: NavEntry[] = []
    for (const n of [...sub.members, ...extra]) {
      if (placed.has(n) || !byName.has(n)) continue
      const page = tabbedPageOf(n)
      if (page) {
        const names = page.tabs.map((t) => t.name).filter((t) => byName.has(t))
        names.forEach((t) => placed.add(t))
        entries.push({ name: names[0], title: names.length > 1 ? page.title : byName.get(n)!.title, names })
      } else {
        placed.add(n)
        entries.push({ name: n, title: byName.get(n)!.title, names: [n] })
      }
    }
    if (entries.length) out.push({ key: sub.key, title: sub.title, entries })
  }
  componentSubgroups.forEach((s) => build(s))
  const known = new Set(componentSubgroups.flatMap((s) => s.members))
  build({ key: 'other', title: 'Other', members: [] }, comps.map((c) => c.name).filter((n) => !known.has(n)))
  return out
}
