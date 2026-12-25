# Writing the built-in documentation

The pages in this folder are the guides shown in the web interface at `/docs` (the book icon in the
top bar). They are bundled at build time into the lazy `/docs` chunk; nothing is fetched at run
time, and the appliance works offline. The API reference at `/docs/api` is generated separately and
is not written here.

- Viewer: `web/src/routes/docs.tsx` and `web/src/components/docs/`.
- Parsing, search and lookups: `web/src/lib/docs/` (pure TypeScript, tested with `npm test`).
- Light index of the front matter for the rest of the GUI: `web/src/lib/docs/meta.ts`, built by
  the Vite plugin `web/docs-meta-plugin.ts`.

Run `npm test` in `web/` after every change: it checks every page, link, anchor and diagram against
the rules below.

## Where

- Pages: `web/src/docs/<section>/<slug>.md`, served at `/docs/<section>/<slug>`.
- Sections, in order (directory = section id):
  - `getting-started`: overview, first-setup, lab
  - `ims`: architecture, registration-and-security, calls-and-media, qos-and-policy,
    subscribers-and-hss, packet-core-integration, dns-and-naming, mmtel, sms-over-ims, wifi-calling,
    charging, sending-sms, mms
  - `pstn`: overview, carriers, numbering-and-routes, dids, short-codes, emergency, rules-and-pbx
  - `network`: interfaces-and-addresses, service-addresses, firewall, changes-and-rollback, routing,
    dynamic-routing
  - `operations`: configuration-and-deploy, routing-flow, call-trace, observability, logs,
    users-roles-and-tokens, audit, security-best-practices, secret-rotation, backup-and-restore, high-availability,
    troubleshooting
- Section metadata: `web/src/docs/<section>/_section.md`, front matter only: `title`, `order`,
  `icon` (a lucide-react icon name from `web/src/lib/docs/icon-names.ts`; add new ones there and in
  `web/src/components/docs/icons.tsx`).
- Diagrams: `web/src/docs/img/<name>.svg`.

## Front matter

A YAML subset: `key: value` lines, lists as `[a, b]` (or `- item` lines), quotes allowed.

| Key | Required | Meaning |
|---|---|---|
| `title` | yes | The page title. |
| `summary` | yes (checked) | One sentence, shown in lists and search results. |
| `order` | | Position within the section; unique within it (checked). A section's `order` in `_section.md` is unique among sections. |
| `settings` | | Setting keys or key prefixes this page explains, as the Configuration views name them (`define:WITH_IPSEC`, `ini:rtpengine.*`, `modparam:ims_qos`). `*` matches anything; a key without `*` also matches longer keys after a separator (`:`, `.`, `/`, `_`, `-`). The settings info panel shows a **Learn more** link to the most specific match. |
| `routes` | | App routes this page explains (`/pstn`, `/subscribers/$imsi`). A book icon beside that page's title links here; several matching pages show as a menu. Routes must exist in `web/src/router.tsx`. |
| `tags` | | Extra search terms. |

```yaml
---
title: Registration and security
summary: How a phone registers with IMS AKA and how the P-CSCF protects it with IPsec.
order: 2
routes: [/ims]
settings: ["define:WITH_IPSEC", "define:IPSEC_*"]
tags: [aka, ipsec, sec-agree]
---
```

## Markdown

- GitHub-flavoured: tables, fenced code with a language (`sh`, `yaml`, `ini`, `json`, `sql`,
  `sip`, `kamailio` are highlighted), task lists.
- Callouts: `> [!NOTE]`, `> [!TIP]`, `> [!IMPORTANT]`, `> [!WARNING]`, `> [!CAUTION]`.
- Links: other pages as `/docs/<section>/<slug>` or `/docs/<section>/<slug>#anchor`; app pages as
  their route (`/ims`, `/pstn`, `/packet-core`); the API as `/docs/api` or
  `/docs/api/<operationId>`. No relative links.
- Headings get anchors: lower case, punctuation removed, spaces as `-`
  (`## Rx vs N5: which one?` becomes `#rx-vs-n5-which-one`). A repeated heading gets `-1`, `-2`.
  The page title is the front matter `title`; start the body with text or `##`.
- Images: `![Alt text](img/<name>.svg "Caption")`, on a line of their own. The viewer inlines the
  SVG so it follows the light and dark theme, and offers an enlarged view.
- Settings, files and commands in `inline code`. Never real secrets, real subscriber data or real
  carrier credentials. Use documentation addresses (`192.0.2.0/24`, `198.51.100.0/24`,
  `203.0.113.0/24`, `2001:db8::/32`) and the test PLMN 001/01.

## Diagrams

- Hand-authored SVG, `viewBox` only (no `width` or `height` on `<svg>`), about 960 units wide,
  `font-family="inherit"`; text 13 to 15 units, labels 11 to 12.
- Colours only through the theme's CSS variables, never hex values:
  - surfaces `var(--color-surface)`, page `var(--color-bg)`;
  - lines `var(--color-line)`, `var(--color-line-strong)`;
  - text `var(--color-fg)`, `var(--color-fg-muted)`, `var(--color-fg-subtle)`.
- Component families (stroke with the strong colour, fill with its `-soft` variant):
  - phones and RAN: `--color-info`
  - IMS core (CSCFs, HSS, rtpengine): `--color-accent`
  - packet core (Open5GS: AMF, SMF, UPF, PCF, PCRF): `--color-violet`
  - PSTN gateway and carriers: `--color-pink`
  - data stores and observability: `--color-ok`
  - network, firewall and routing: `--color-warn`
  - errors and refused paths: `--color-err`
- Rounded rectangles (`rx` 8), `stroke-width` 1.5, one arrowhead `<marker>` style per file, dashed
  lines for optional or control paths, numbered circle badges for steps. Sequence diagrams: boxes on
  top, dashed lifelines, labelled arrows, time going down.
- Every `<svg>` has `<title>` and `<desc>`. Every `id` starts with the file name
  (`id="pstn-overview-arrow"`), because all diagrams are inlined into one page.
- No external fonts, raster images, scripts or screenshots.

## Content

- Describe what EasyIMS actually does: read the code (`internal/...`, the templates, the web
  routes), the setting descriptions, the ADRs (`docs/decisions`) and architecture docs. Where they
  disagree, the code wins. Never invent options.
- Each page covers, in this order:
  1. concepts: what it is, why it matters in IMS/VoLTE, the 3GPP name (TS numbers in moderation);
  2. how EasyIMS does it;
  3. every option the GUI exposes for it: what it does, the default, when to change it;
  4. best practices and common mistakes;
  5. "See also".
- Tone: clear and direct, for a telecom engineer who knows networks but may be new to IMS. No
  marketing language.
- For features still being built, document the concept and the intended behaviour, and put an HTML
  comment `<!-- verify: ... -->` next to each UI-specific claim so it can be checked once the
  feature lands. Comments are not rendered or searched.
