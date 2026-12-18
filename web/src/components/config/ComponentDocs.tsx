import { BookOpen, ExternalLink } from 'lucide-react'
import { useRouter } from '@tanstack/react-router'
import { Menu, MenuItem } from '@/components/ui'
import { docRefs, useDocsForRoute } from '@/lib/docs/meta'
import { componentDocs, upstreamLinks } from '@/lib/componentDocs'

const heading = 'px-2.5 pt-1.5 pb-1 text-[11px] font-semibold tracking-wide text-fg-subtle uppercase'

/**
 * The documents menu on a component page, beside its title: the guides that
 * explain this component, the Configuration and deploy guide (and the
 * Components guide), and the upstream reference documents the settings
 * catalog was generated from.
 */
export function ComponentDocs({ component, catalogTitle, catalogSources }: { component: string; catalogTitle?: string; catalogSources?: string[] }) {
  const router = useRouter()
  const open = (href: string) => router.navigate({ href })
  const generic = useDocsForRoute()
  const own = (componentDocs[component] ?? [])
    .map((p) => docRefs.find((d) => d.path === `/docs/${p}`))
    .filter((d): d is NonNullable<typeof d> => !!d)
  const guides = generic.filter((d) => !own.some((o) => o.path === d.path))
  const upstream = upstreamLinks(catalogSources)
  if (!own.length && !guides.length && !upstream.length) return null
  return (
    <Menu
      align="start"
      trigger={
        <button
          type="button"
          className="inline-flex size-7 shrink-0 items-center justify-center rounded-md text-fg-subtle hover:bg-surface-3 hover:text-accent"
          aria-label="Documents for this component"
          title="Documents: guides, configuration and deployment, upstream reference"
        >
          <BookOpen className="size-4" aria-hidden />
        </button>
      }
    >
      {own.length > 0 && (
        <>
          <div className={heading}>About this component</div>
          {own.map((d) => (
            <MenuItem key={d.path} onSelect={() => open(d.path)}>
              <BookOpen className="size-3.5 text-fg-subtle" aria-hidden />
              {d.title}
            </MenuItem>
          ))}
        </>
      )}
      {guides.length > 0 && (
        <>
          <div className={heading}>Configuration and deployment</div>
          {guides.map((d) => (
            <MenuItem key={d.path} onSelect={() => open(d.path)}>
              <BookOpen className="size-3.5 text-fg-subtle" aria-hidden />
              {d.title}
            </MenuItem>
          ))}
        </>
      )}
      {upstream.length > 0 && (
        <>
          <div className={heading}>Upstream reference{catalogTitle ? `: ${catalogTitle}` : ''}</div>
          {upstream.map((u) => (
            <MenuItem key={u.url} onSelect={() => window.open(u.url, '_blank', 'noopener,noreferrer')}>
              <ExternalLink className="size-3.5 text-fg-subtle" aria-hidden />
              {u.label}
            </MenuItem>
          ))}
        </>
      )}
    </Menu>
  )
}
