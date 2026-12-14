---
title: Routing flow
summary: The flowchart of each CSCF's Kamailio routing scripts, how to read it, what the colours and lines mean, following a request through it, the #!define switches, and how it relates to the call trace.
order: 1.5
tags: [routing flow, flowchart, Kamailio, routing script, request_route, route, failure_route, onreply_route, event_route, ifdef, define, mo.cfg, mt.cfg, register.cfg, rtp.cfg, P-CSCF, I-CSCF, S-CSCF, follow a request, cfg]
---

The P-CSCF, I-CSCF and S-CSCF are Kamailio instances, and most of what they do is decided by their **routing scripts**. These are the `.cfg` files such as `kamailio_pcscf.cfg`, `route/mo.cfg`, `route/mt.cfg`, `route/register.cfg` and `route/rtp.cfg`. They are a small programming language rather than a list of settings. That is why the Settings view has little or nothing to show for them. The **routing flow** draws these scripts as an interactive flowchart, with an explanation for every block, function, variable and switch.

![Reading the routing flow](img/operations-routing-flow.svg "Left: how routes connect. Right: the logic inside one route.")

## Concepts

A Kamailio routing script is a set of named **routes**: blocks of logic that run when something happens.

| Route type | Runs when | In the chart |
|---|---|---|
| `request_route` | a SIP request arrives (every request starts here) | blue, fed by the *SIP request in* entry |
| `route[NAME]` | another route calls `route(NAME)`; works like a subroutine and returns to the caller | accent blue |
| `onreply_route[NAME]` | a reply arrives for a request whose route armed it with `t_on_reply("NAME")` | amber |
| `failure_route[NAME]` | all branches of a request failed (or timed out) after `t_on_failure("NAME")` | amber |
| `branch_route[NAME]` | each outgoing branch, after `t_on_branch("NAME")` | amber |
| `event_route[module:event]` | a module event: start-up, an HTTP request, a timer, an expired hash-table entry, a reply to a request the CSCF itself sent | violet, fed by an entry such as *Startup* or *Timer* |

Some functions are **asynchronous**: the transaction is suspended while the CSCF asks another node, and a named route resumes it when the answer arrives. Examples are the Diameter Rx request to the PCRF (`Rx_AAR`, `Rx_AAR_Register`), the Cx queries to the HSS (`I_perform_user_authorization_request`, `I_perform_location_information_request`), and the S-CSCF's authentication and charging requests. The chart draws these as a separate kind of line, because the route that handles the answer is never called with `route()`.

Lines starting with `#!` are **preprocessor** directives, which are evaluated once at start-up. `#!define WITH_IPSEC` switches a feature on. `#!ifdef WITH_IPSEC … #!else … #!endif` keeps one branch of the script and throws the other away before Kamailio ever runs it. `include_file` and `import_file` pull other files in. A line written `##!define X` is commented out, so `X` is not defined.

## How EasyIMS does it

EasyIMS reads the same files it manages for the component: the draft, if there is one, otherwise the live files. It evaluates the preprocessor exactly as Kamailio would, follows the includes from the main `kamailio_<role>.cfg`, and parses every route. It runs nothing: the chart is computed in your browser from the file text, and it is read-only. To change the logic, open the file in the editor (Advanced mode). Every block has a link that opens it at the right line.

Branches switched off by `#!ifdef` are **kept in the chart**, greyed and dashed at the place where they appear in the file, with the condition that turns them on. So you can see what a feature would add before you enable it.

Explanations come from a built-in knowledge base written for EasyIMS's own scripts. It covers what each route is for, step by step; every Kamailio function the scripts call, including its IMS meaning and pitfalls, and how the same function behaves differently in the P-, I- or S-CSCF; the pseudo-variables; and the `#!define` switches, including which site setting controls each one. If a block has no entry yet, the panel says *No explanation yet* and still shows the source.

## Where to find it

- **Routing flow** (*all scripts*), at the top of the file list on the [P-CSCF](/config/pcscf), [I-CSCF](/config/icscf) and [S-CSCF](/config/scscf) configuration pages, opens the whole component. <!-- verify: Routing flow entry above the file tree on each CSCF page -->
- When a `.cfg` file is selected, the view switcher has a **Flow** option next to Settings and Advanced. It opens the chart scoped to that file, and the scope switch above the chart widens it to the whole component. Files that contain only routing logic (`route/*.cfg`) open in Flow by default. <!-- verify: Flow segment next to Settings / Advanced; routing-only files default to Flow -->
- If the component has an unapplied draft, a **Draft / Live** switch picks which version is drawn. Draft is selected by default, because it shows what the next apply will run. <!-- verify: Draft/Live switch appears only when a draft exists -->

## Reading the chart

### The overview

The first view shows how the routes connect, left to right:

- **Entry points** (rounded pills) on the left: *SIP request in*, *SIP reply in*, and one entry for each event route and timer, such as *Startup*, *HTTP request in* or *Timer: every 30 s*.
- **Route blocks**, each with its type, the explanation's title, the route name and its file. The badges show external I/O (Diameter, rtpengine, IPsec, HTTP, database), routes that are only active under an `#!ifdef`, and a route nothing calls (*no caller found*).
- **Lines**:
  - solid grey: a `route()` call; *×2* means it is called from two places;
  - amber dashed: a reply, failure or branch handler armed with `t_on_reply`, `t_on_failure` or `t_on_branch`;
  - pink dotted: the route that resumes after an asynchronous answer, such as a Diameter AAA, UAA or LIA.

Every line has its own anchor on a block and its own track; lines don't share a stretch or run through a block. A line that goes back against the direction of the chart (a loop, or a route that calls one drawn before it) leaves its block on the incoming side and reaches the other block on its outgoing side. The arrows in the toolbar lay the chart out left to right or top to bottom. The legend under the chart says what the colours, shapes and lines mean; **Legend** in the toolbar hides or shows it (your browser remembers the choice). It sits below the chart, so it never covers a block or a line.

Hovering over a route highlights its lines. Click a route to read its explanation in the side panel. Double-click it, or use **Open the flow of …** in the panel, to drill into its logic. The breadcrumbs at the top lead back. When scoped to one file, routes from other files that it calls or is called from are shown greyed, so the connections stay visible.

### Inside a route

A route's logic reads top to bottom:

| Block | Colour | Meaning |
|---|---|---|
| Start / End | route colour | where the route begins, and where it falls off the end (returns to its caller) |
| **Steps** | neutral | consecutive simple statements grouped into one block (header edits, variable assignments, flags) |
| **If** / **Switch** / **While** | neutral, with yes/no or case lines | a decision; the title is the condition in plain words, the raw condition is underneath |
| **Call** | accent | `route(NAME)`: double-click to open that route |
| **External I/O** | pink | Diameter, rtpengine, IPsec, HTTP, database or other traffic leaving the CSCF |
| **Arms handler** | amber | `t_on_reply` / `t_on_failure` / `t_on_branch`; the handler runs later, when replies arrive |
| **Relay** / 2xx reply | green | the request is forwarded (`t_relay`) or answered successfully |
| **Error reply** | red | the CSCF answers with a 3xx-6xx (for example *403 Forbidden*) |
| **Exit / drop / return** | neutral pill | the script stops here for this message, or returns to the caller |
| **Inactive branch** | grey, dashed | an `#!ifdef` branch that is switched off; click it to see which define turns it on |

Green lines are *yes* branches; grey lines are *no* branches or the next step. A dashed line that loops back is a `while` loop. Selecting any block shows, in the side panel:

- what the block does and, for a decision, the condition both as written and as it *reads*;
- an explanation of every function it calls, with how it behaves in this CSCF;
- the variables it reads or writes;
- the comment written above it in the script;
- the `#!ifdef` guards it sits under;
- the exact source lines, with **Open in editor at line N**.

The **View** menu can show the inactive `#!ifdef` branches expanded instead of collapsed, and can add the logging lines (`xlog`, `xnotice` and so on) as steps; they are hidden by default to keep the chart readable. **Search** matches route names and the text of every statement (a function, a header name, a variable, a reply's reason text), lists the hits across the scripts, and jumps to the block that contains each one. <!-- verify: View menu options and search behaviour -->

> [!TIP]
> Start with the overview of the P-CSCF, double-click `request_route`, then follow the *Call* blocks. The step-by-step explanation in the side panel reads like a walkthrough of the script.

## Follow a request

**Follow a request…** highlights the path a typical message takes through the scripts. Pick one of:

- **Requests**: an initial INVITE from or to a phone, REGISTER, MESSAGE (SMS over IMS) in either direction, SUBSCRIBE to the reg event, OPTIONS, CANCEL;
- **In-dialog**: a re-INVITE, ACK, BYE, PRACK or UPDATE;
- **Replies**: a 183 or 200 to a phone's INVITE, a 200 from a called phone, a 486 Busy (failure handling), a 200 to a REGISTER.

The chart then shows:

- the likely path in bold blue;
- blocks that may be reached but that the chart can't decide in dashed blue;
- everything else faded.

Decisions it could settle carry a *→ yes* or *→ no* badge. A bar above the chart gives the likely outcome (for example *relayed in RELAY*) and the chain of routes, and each route name in it opens that route.

This is a **static walk** of the script, not a recording. It knows the method, whether the request has a To tag (in-dialog), the direction (from or to a phone), which component the request is at, and the flags and variables the script sets on the way. It assumes:

- the phone is registered;
- no application server is involved (the S-CSCF's hand-off to the MMTel TAS is not followed; open
  the TAS's own script, `kamailio_tas.cfg`, to walk it);
- the message is a first transmission.

Anything that depends on the actual message content or on another node's answer (a header's value, a database lookup, a Diameter result) is shown as *can't tell*. For replies, it first follows the request to find which reply or failure route that request armed.

## Defines

**Defines** lists every `#!define` the scripts test or set. It shows whether each one is **on**, **off**, or **off (commented out)**; where it is written (click to open the file at that line); how many `#!ifdef` tests depend on it; and what it does. If a site setting controls the define, the panel names it. Filter by *On* / *Off* or search by name or meaning. Values that look like passwords or keys are masked. <!-- verify: Defines panel filters and masking -->

> [!NOTE]
> Most defines are written by EasyIMS from your site settings, in the generated main file (for example `pcscf.cfg`). Change the setting rather than the define: a hand edit to a generated line is overwritten by the next apply. See [Configuration and deploy](/docs/operations/configuration-and-deploy).

## How it relates to the call trace

The [call trace](/docs/operations/call-trace) shows what actually went over the wire: each SIP message, between which components, and in what order. The routing flow shows the logic inside each CSCF that produced those messages. Use them together:

1. In the trace, find the step that went wrong, for example a 403 sent by the P-CSCF, or an INVITE that never left the S-CSCF.
2. In the routing flow of that component, choose the matching **Follow a request** scenario (for example *Initial INVITE from a phone*).
3. Look along the highlighted path for the block that produces that reply or stops the request. Red *Error reply* blocks give the code and the reason text, so a 403 with *You must register first* leads straight to the check in `route[MO]`.
4. Read the explanation of the function involved, and its pitfalls, then check the related setting or open the file at that line.

The reason text that the scripts put in their error replies is unique enough to search for. Paste it into the chart's search box.

## Best practices

- **Read before you edit.** When you plan an Advanced-mode change to a routing script, find the block in the flow first, read its explanation and pitfalls, and check where else the route is called from (*Connections* in the side panel).
- **Check the draft.** After an edit, the chart draws the draft. A route left without callers (*no caller found*) or a call to a route that does not exist (shown as *not defined*) usually means a typo.
- **Prefer settings to defines.** Turn features on and off with the site settings that write the defines, not by editing the `#!define` lines.
- **Treat Follow a request as a guide.** It shows where to look, not proof of what happened. The trace and the logs are the evidence.

## Limits

- Kamailio's preprocessor substitutions (`#!subst`, `#!substdef`) are shown by name, not substituted into the code.
- Routes named by a variable (`route($var(name))`) are drawn as a call without a known target.
- `#!ifdef` branches that split a block in the middle (an opening brace in one branch and the closing brace in another) are drawn as an inactive block next to the active code, rather than merged into it.
- The chart can't tell which branch a decision takes when that depends on message content, databases or answers from other nodes.

## See also

- [Configuration and deploy](/docs/operations/configuration-and-deploy): drafts, Advanced mode and applying changes
- [Call trace](/docs/operations/call-trace): the messages themselves
- [Registration and security](/docs/ims/registration-and-security): what `route[REGISTER]` implements
- [Calls and media](/docs/ims/calls-and-media): what the MO, MT and media routes implement
- [Troubleshooting](/docs/operations/troubleshooting)
