# ADR-0036: Call records and usage reports: built from the S-CSCF's accounting, kept in a durable table

- **Status:** Accepted (phase 7 plan, 2026-12-14). Built, with unit tests; live results are in the amendment below.
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** ADR-0025 (PSTN gateway), ADR-0031 (charging records), ADR-0019 (SIP trace and retention), ADR-0032 (backup), phase 7 plan (T4)

## Context

The S-CSCF has written accounting rows (`acc`, `missed_calls`) since ADR-0022, and nothing read
them. The SIP trace shows a call in detail, but it records only while a trace session runs and keeps
its messages for 72 hours at most. Charging records exist only for charged calls. An operator who
asks "who called whom last Tuesday, for how long, over which carrier" had no answer, and no usage
report existed.

## Options considered

1. **Source.** (a) The SIP trace: complete, but a session must be running and it is pruned after
   days; (b) the S-CSCF's accounting, written for every call whatever the trace does; (c) Kamailio's
   `cdr_enable` dialog accounting, which needs the module named `dialog` (this build loads
   `ims_dialog`); (d) the charging records, only for charged calls.
2. **Where the correlator runs.** (a) In easyims-api; (b) in the agent. The accounting tables
   are in a database only the agent reaches.
3. **Carrier.** (a) From the trace's gateway leg (needs a session); (b) from Asterisk's CDR, which
   the gateway can always write.

## Decision

1. **Source (1b).** The S-CSCF's `acc` extras are extended (`db_extra`): the arrival time,
   the caller's and the answering side's `P-Access-Network-Info`, whether the offer and the answer
   carry video, `History-Info`, and the PSTN direction (`gw_out`, `gw_in`). They are saved in the
   main route (before any rewriting) and in the INVITE reply routes. The new columns are added to
   `acc` and `missed_calls` by the agent's database fixup, which runs on every IMS deployment.
   Only an S-CSCF restart is needed; the P-CSCF is untouched.
2. **Correlator (2).** The agent reads rows after a cursor (`/v1/calls/accounting`, a fixed query:
   the API never sends SQL) and prunes rows it was told were read and are over a week old.
   easyims-api's `callrecords` service collects every 20 seconds and builds one row per call in the
   durable table `call_records`, keyed by the SIP Call-ID. Every source row is kept in the record's
   `src_lines`, and the columns are derived again on each new row, so storing a row twice, or in
   another order, changes nothing (the same design as the charging records). A call appears when it
   is answered or has failed and gets its end when the BYE is seen; an answered call with no BYE is
   closed after six hours without an end.
3. **Results.** `answered`; `busy` (486, 600); `no_answer` (408); `cancelled` (487); `declined`
   (603); `unreachable` (480: no registered phone); `failed` (anything else). When a call fails after
   another try, as when the HSS's 604 sends it to the PSTN gateway, the last failure is the result.
4. **Direction.** `onnet`, `pstn_out`, `pstn_in`, `pbx_out` and `pbx_in` (a linked PBX: the gateway CDR names the link `pbx:<id>`), `service` (a short
   code the gateway answers).
5. **Carrier (3b).** The gateway always writes an internal CDR (Asterisk `cdr_custom`, a file of its
   own; the user-visible **PSTN, Call detail records** setting keeps its meaning and only controls
   the CSV file). Each line carries epoch times, the carrier and, for outgoing calls, the IMS leg's
   Call-ID. Outgoing calls match by Call-ID; incoming calls (the gateway's leg into the IMS has its
   own Call-ID) by time and caller number.
6. **Forwarding and voicemail** come from `History-Info`: the last entry, when it differs from the
   first, is the forwarded-to number; an entry at `vm.<domain>` marks voicemail.
7. **Links.** The trace is joined by Call-ID at read time (the link shows only while the trace
   still holds the dialog); so is the charging record. When a call carried no access information the
   record falls back on the trace's.
8. **Retention** is its own setting (default 365 days, `app_settings` `calls.records`, with version
   history), pruned hourly and on save. Gateway CDR lines are kept a week, only to be matched.
9. **GUI and API.** A **Call records** page: filters (number, dates, result, direction, access,
   carrier), paging, a detail row linking to the trace and charging record, the CSV export (formula
   cells defused), the retention card, and **Usage reports**: totals, calls per day, top callers, per
   subscriber and PSTN minutes per carrier. Permissions: `cdr.read` (list, detail, usage; operator
   and viewer roles) and `cdr.export` (CSV, audited; operator role).
10. **Test phone (T5).** Records carry a `synthetic` flag that excludes them from usage reports; the
    service accepts a lookup that says which numbers are the built-in test lines.

## Consequences

- Records exist from the day the S-CSCF is restarted with the new configuration; earlier acc rows
  lack the extras and make records without access, video and direction.
- Times have the accounting's one-second resolution, so a setup time is a whole number of seconds.
- Asterisk's `cdr.conf` is now `enable=yes` whenever the gateway runs; applying the gateway
  configuration after an upgrade restarts Asterisk once.
- The accounting rows hold phone numbers: reading needs `cdr.read`, like the SIP trace.
- Call records are not a billing system: they carry no rate or cost.
