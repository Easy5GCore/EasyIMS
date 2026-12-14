# ADR-0014: Cockpit-style configuration: live files are the source of truth, every setting in the GUI, Advanced mode for raw editing

- **Amended by [ADR-0026](0026-confirm-or-rollback-and-version-history.md)** (revisions grouped into component versions, recorded deletions, previewed rollbacks of a file or a whole component).
- **Status:** Accepted (revised 2026-12-10 after owner direction). Built (`internal/configengine`, `internal/catalog`): the settings catalog, the GUI and Advanced (Monaco) views of one draft, review, native validation, apply with automatic restore, revisions and rollback, with unit tests (catalog, masking, settings, rollback). Used throughout the dev-lab work on the EasyIMS VM (2026-12-11 to 12-13): component drafts applied and rolled back, edits made outside EasyIMS flagged as drift, and IMS deployments that failed restored automatically; the configuration the real phones used on 2026-12-13/14 (real eNodeB and gNodeB, Open5GS 2.8.0) was deployed through it. Not verified: a structured run of the configuration cases CFG-01 to CFG-11 of the [final acceptance test](../testing/final-acceptance-test.md), and the UI e2e suite
- **Date:** 2026-12-10
- **Architecture:** [12-management-plane.md](../architecture/12-management-plane.md) §4 and §8

## Context

The owner set four requirements:
1. **"EVERY single setting in the IMS backend must be able to be configured in the GUI."** This covers Kamailio (all roles), pyHSS, rtpengine, DNS, and everything else VoLTE/VoNR needs.
2. **An Advanced mode:** switch from the GUI view to config-file editing and edit every config directly in the UI with a very good editor.
3. **"Picture Cockpit, but for Kamailio, HSS, RTPengine":** a web console that runs the real system, where the GUI and the terminal can be used interchangeably.
4. The brief's rules still apply: never apply unvalidated config, never silently overwrite config, keep history and rollback, and never expose secrets.

The earlier draft rendered whole files from a database model and treated routing scripts as release-only code. That makes Advanced mode impossible and hides out-of-band edits, so it is replaced.

## Decision

### 1. The live config files are the source of truth (Cockpit model)

- **Locations:** each component's config lives in its normal location, following the layout of the reference server VM 103 (research note 12, `12-reference-vm103.md`, a local note that is not published). There is no hidden generated copy.
- **Reading:** EasyIMS reads the files to show the current state. It writes them only through the change pipeline (§4).
- **Cross-cutting data stays in PostgreSQL:** IMS identity, service bindings, network, subscribers and carriers. It is **projected** into the files as *managed keys* (§3).

### 2. Every setting is in the GUI, through a settings catalog

- **Catalog:** every parameter of every managed component is described in a machine-readable **settings catalog**:
  - key, location (file, section or module), type, default and allowed values, units;
  - help text with a link to the upstream docs;
  - reload or restart impact, and whether it is secret.
- **Built from upstream sources at build time:**
  - Kamailio core parameters and the `modparam`s of every module, from the module docs in the Kamailio source tree;
  - every pyHSS `config.yaml` key, from its default config;
  - every rtpengine option, from its documentation;
  - the BIND options EasyIMS uses, plus zone records;
  - OpenXCAP and conference-server settings.

  Hand corrections are kept in an overlay file.
- **Settings view:** the UI renders a generic, schema-driven **Settings** view per component from the catalog. It is searchable and grouped by module or section, and shows "not set (default X)" for absent keys, so **nothing is left without a GUI control**. Curated pages and wizards handle common tasks on top of that.
- **Kamailio routing logic:** the route blocks are code, not settings. Their behaviour switches (`#!define WITH_IPSEC`, `WITH_RX` and so on) are catalog settings. The route code itself is edited in Advanced mode.

### 3. One draft, two lenses: GUI view ⇄ Advanced mode

- **Drafts:** each component has a **draft**: the full text of its files. Both lenses edit the same draft, and switching views re-parses it, so nothing is lost when toggling.
  - **GUI view:** form edits become **surgical, format-preserving edits** to the parsed file. Only the value tokens change; comments, ordering and unknown content are kept. Parsers per format:
    - Kamailio cfg: a line-level parser for `#!define`/`#!substdef`/`#!ifdef`, core parameters, `loadmodule`, `modparam`, `listen`, with route blocks kept as opaque regions;
    - YAML: an AST that preserves comments;
    - INI/systemd: a line-preserving editor;
    - XML: a DOM that preserves order;
    - BIND zones: a parser plus record-level edits.
  - **Advanced mode:** the whole file in a **Monaco editor**, the editor engine from VS Code. It has:
    - syntax highlighting, with custom grammars for Kamailio cfg, BIND zones and nftables, and YAML with schema completion from the catalog;
    - autocomplete and hover docs from the catalog;
    - find/replace, multi-cursor and a minimap;
    - validation errors from the native validators shown inline at their line.

    It needs the `config.advanced` permission.
- **Values the GUI can't read:** if a hand edit makes a value unparseable (for example an expression), the GUI shows that key as "set in Advanced mode" with its raw text, rather than guessing.
- **Managed keys:** keys projected from cross-cutting data, such as the IMS domain in every role or a `listen=` from a binding, are tagged. If an Advanced edit overrides one, the key is marked **detached**. A later change to the global value then raises a conflict in review; it never silently overwrites.
- **Secrets:** they never appear in either view. They are written as placeholders (`«secret:pyhss.db_password»`), kept in the secrets store, and substituted by the agent only when it writes the file.

### 4. One change pipeline for both lenses

- **The pipeline:** the draft is turned into a **review diff** (Monaco diff editor) with its impact (reload or restart, disruptive or not). Then:
  1. native validation: `kamailio -c` plus a canary start, `named-checkconf`/`named-checkzone`, `nft -c`, pyHSS config schema, rtpengine parse;
  2. snapshot;
  3. atomic write by the agent;
  4. reload or restart in dependency order;
  5. verification: unit active, sockets bound, RPC health, Diameter peers;
  6. **commit**, or **automatic rollback** to the snapshot followed by re-verification.
- **Revisions:** every committed change is stored as a **revision** (author, reason, diff, hashes). Any revision can be viewed, diffed or restored, and a restore goes through the same pipeline.
- **Concurrency:** a draft records its base revision. If the live file changed in the meantime, a **three-way merge** view opens.
- **Edits made outside EasyIMS** (SSH, the Cockpit way): the agent watches the managed files. An external change is **recorded as an "external" revision** with its diff and shown in the Events feed. The file is never reverted on its own: the admin can keep it, or restore an earlier revision.
- **Upgrades:** EasyIMS ships default files per release as **base revisions**. On upgrade it **three-way merges** the admin's live file, the old base and the new base. Clean merges still go to review, and conflicts open the merge editor. Nothing is applied silently.

### 5. Adapters

Each component has one adapter: `Files`, `Parse`, `Edit`, `NativeValidate`, `Apply` (with its reload or restart strategy), `Verify`, `Rollback`, `Status`, `Logs`, `Metrics` and `Catalog`.

## Consequences

- The GUI and the terminal can be used interchangeably, as in Cockpit.
- Advanced users keep full control, including the routing scripts, and every change is still validated, reviewed, revisioned and reversible.
- **More work than whole-file rendering:**
  - format-preserving parsers and editors for five formats;
  - catalog generators and their upkeep for each upstream release;
  - the merge flows.

  New risks R-31 and R-32 cover this.
- "Regenerate from database" is replaced by "restore any revision" plus "reset to the shipped default", which shows a diff and goes through review.
- An admin's edits to the routing scripts can conflict with EasyIMS upgrades. The three-way merge brings these up at upgrade time.
