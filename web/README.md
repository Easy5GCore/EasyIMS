# EasyIMS web console

React 19, TypeScript, Vite and Tailwind 4. The build is embedded in the Go binary (`embed.go`).

```sh
npm ci
EASYIMS_API=https://<host>:8443 npm run dev   # API calls are proxied to an EasyIMS instance
npm test                                      # node --test over src/lib (pure logic)
npm run flow:metrics                          # routing-flow layout figures (crossings, overlaps) for the CSCF templates
npx tsc --noEmit && npm run build
```

## UI conventions

- **Left-hand lists of config files use `SideNav`** (`src/components/layout/SidePanel.tsx`).
  It is the one component for every navigation box on the left that lists config files or file
  sections: the component pages (Settings, Advanced and the routing flow), and the file and version
  lists of the review, rollback and history dialogs. It fits its width to the longest name (mark
  names with `SideNavLabel`), resizes from its right edge (drag, or the arrow keys on the focused
  handle; double-click fits again), collapses to a rail, remembers width and collapsed state per
  page (`id`; dialogs pass none), and opens over the content in narrow windows. Don't hand-roll a
  fixed-width column for a new one. Its logic is in `src/lib/sidepanel.ts`, tested by `npm test`.
- Side panels on the right (the flow view's inspector) use the same frame, `SidePanel`.
- No side-tab accent borders: a selected or highlighted item gets a tinted full border with a soft
  fill, or a soft fill alone.
