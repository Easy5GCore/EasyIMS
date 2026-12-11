// Log lines of the units next to the CSCFs: the rtpengine daemon
// (rtpengine-daemon.service), pyHSS (pyhss-diameter.service and
// pyhss-hss.service) and systemd's own unit messages, which land in the
// journal of every unit. These lines have no Kamailio prefix: the UI passes
// module "rtpengine", "pyhss" or "systemd" with continuation: true, and the
// regex runs on the whole line.
//
// rtpengine line shape (mr13.5 lib/loglib.c __vpilog, daemon/log.c):
//   LEVEL: [call context]: [subsystem] message
// LEVEL is EMERG/ALERT/CRIT/ERR/WARNING/NOTICE/INFO/DEBUG; the call context
// is "[call-id]", "[call-id/tag/index]" or "[call-id/tag/index port N]".
// EasyIMS runs rtpengine with log-level = 5 (NOTICE), so INFO lines only show
// after raising the level.
//
// pyHSS line shape (2.0.2 lib/logtool.py logStdout):
//   [MM/DD/YYYY HH:MM:SS] [LEVEL] message
// EasyIMS sets logging.level INFO, so pyHSS DEBUG lines (all of the
// per-request Cx detail) are not logged.
import type { Entry } from "../types.ts";

export const otherLogEntries: Entry[] = [
  // ---------------------------------------------------------------- rtpengine
  {
    id: "log.rtpengine.new-call",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Creating new call/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: new call created",
    text: "rtpengine created a media session for this Call-ID because the P-CSCF sent the first offer for it (rtpengine_manage() in route[NATMANAGE], sent to udp:ims-agw.<domain>:2223, which rtpengine serves on listen-ng 127.0.0.1:2223). From now on rtpengine allocates relay ports on the media address and rewrites the SDP so both UEs send RTP to it.",
    severity: "info",
    source:
      "rtpengine mr13.5 daemon/call.c (call_create); EasyIMS kamailio_pcscf/route/rtp.cfg route[NATMANAGE], kamailio_pcscf/pcscf.cfg.tmpl, rtpengine/rtpengine.conf.tmpl",
    fields: { callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.received-command",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Received command '(?<cmd>[^']*)' from (?<from>\S+)/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: '{cmd}' command received",
    text: "rtpengine received an ng control command '{cmd}' from {from|who}. In our stack the sender is the P-CSCF's rtpengine module: 'offer' for an SDP offer, 'answer' for the SDP answer, 'delete' when the call ends, 'ping' as a keepalive. Logged at INFO, so it only appears when rtpengine's log-level is 6 or more (EasyIMS sets 5).",
    severity: "info",
    source: "rtpengine mr13.5 daemon/control_ng.c (control_ng_process_payload)",
    fields: { cmd: "Command", from: "From", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.replying",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Replying to '(?<cmd>[^']*)' from (?<from>\S+) \(elapsed time (?<elapsed>[\d.]+) sec\)/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: reply to '{cmd}' ({elapsed} s)",
    text: "rtpengine answered the '{cmd}' command from {from|who} after {elapsed} seconds; for offer and answer the reply carries the rewritten SDP the P-CSCF puts into the SIP message. Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "info",
    action:
      "Replies slower than the rtpengine module's timeout make the P-CSCF retransmit the command (see 'Detected command ... as a duplicate').",
    source: "rtpengine mr13.5 daemon/control_ng.c (control_ng_process_payload)",
    fields: {
      cmd: "Command",
      from: "From",
      elapsed: "Elapsed (s)",
      callid: "Call-ID",
    },
  },
  {
    id: "log.rtpengine.duplicate-command",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Detected command from (?<from>\S+) as a duplicate/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: retransmitted command",
    text: "An ng command arrived from {from|who} with a cookie rtpengine already answered, so it resent the cached reply without processing the command again. The P-CSCF's rtpengine module retransmits over UDP when a reply is late or lost.",
    severity: "warn",
    action:
      "Occasional duplicates are harmless. Many of them point to a slow or overloaded rtpengine, or loss on the control socket.",
    source: "rtpengine mr13.5 daemon/control_ng.c (control_ng_process)",
    fields: { from: "From" },
  },
  {
    id: "log.rtpengine.error-unknown-callid",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Protocol error in packet from (?<from>\S+): (?<err>Unknown call-id)/i,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: unknown Call-ID",
    text: "rtpengine rejected a command from {from|who} because it holds no session for this Call-ID, and replied result=error. This is typical for an 'answer' after rtpengine was restarted mid-call (sessions live only in memory), or after the session was already deleted or timed out. The P-CSCF then cannot rewrite the SDP of that message.",
    severity: "error",
    action:
      "Look in this unit for a recent restart (Stopping/Started lines) and for the 'Creating new call' line of this Call-ID's offer.",
    source:
      "rtpengine mr13.5 daemon/call_interfaces.c (call_offer_answer_ng), daemon/control_ng.c",
    fields: { callid: "Call-ID", from: "From", err: "Error" },
  },
  {
    id: "log.rtpengine.error-ports",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Protocol error in packet from (?<from>\S+): (?<err>Ran out of ports)/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: out of media ports",
    text: "rtpengine could not allocate relay ports for this offer or answer, destroyed the session and replied with an error to {from|who}. The call has no media anchor.",
    severity: "error",
    action:
      "Check the media port range (port-min/port-max in /etc/rtpengine/rtpengine.conf, set by the Media settings) against the number of active calls, and look for calls never deleted.",
    source:
      "rtpengine mr13.5 daemon/call_interfaces.c (call_offer_answer_ng), daemon/call.c",
    fields: { callid: "Call-ID", from: "From" },
  },
  {
    id: "log.rtpengine.protocol-error",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Protocol error in packet from (?<from>\S+): (?<err>[^[]+?) \[/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine rejected a command: {err}",
    text: 'rtpengine could not carry out an ng command from {from|who} and replied result=error with the reason "{err}"; the bracketed part is the raw command. Reasons include "Failed to parse SDP", "Incomplete SDP specification" and "Unrecognized command".',
    severity: "error",
    action:
      "Find the P-CSCF line for the same Call-ID: the SIP message whose SDP was sent is the one that failed.",
    source:
      "rtpengine mr13.5 daemon/control_ng.c (control_ng_process_payload), daemon/call_interfaces.c",
    fields: { callid: "Call-ID", from: "From", err: "Reason" },
  },
  {
    id: "log.rtpengine.invalid-ng",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Received invalid NG data \(no cookie\) from (?<from>\S+)/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: malformed control packet",
    text: "A packet on the ng control socket from {from|who} did not start with the cookie every ng command carries, so rtpengine dropped it. Only the P-CSCF should talk to this socket (listen-ng, 127.0.0.1:2223).",
    severity: "warn",
    action: "Check what else sends to the control port.",
    source: "rtpengine mr13.5 daemon/control_ng.c (control_ng_process)",
    fields: { from: "From" },
  },
  {
    id: "log.rtpengine.unknown-flag",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Unknown (?:'(?<group>[^']+)' )?flag encountered: '(?<flag>[^']*)'/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: unknown flag '{flag}'",
    text: "The flags sent with an offer or answer contained '{flag}', which this rtpengine version does not know; it ignores the flag and goes on. The P-CSCF builds these flags from $avp(rtpproxy_offer_flags) and $avp(rtpproxy_answer_flags).",
    severity: "warn",
    action:
      "Check the flag spelling in kamailio_pcscf/route/rtp.cfg against the installed rtpengine version.",
    source:
      "rtpengine mr13.5 daemon/call_interfaces.c (call_ng_flags_flags); EasyIMS kamailio_pcscf/route/rtp.cfg",
    fields: { flag: "Flag", group: "Flag group", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.delete-scheduled",
    kind: "log",
    match: [
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Scheduling deletion of (?<what>entire call) in (?<secs>\d+) seconds/,
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Scheduling deletion of (?<what>call branch) '(?<tag>[^']*)' \(via-branch '[^']*'\) in (?<secs>\d+) seconds/,
    ],
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: {what} deletion scheduled",
    text: "The P-CSCF sent 'delete' (the call ended) and rtpengine scheduled the {what} for removal in {secs} seconds, its delete-delay (default 30 s), so late packets and retransmitted commands still find the session. The 'Final packet stats' block is printed when the delay expires. Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "info",
    source:
      "rtpengine mr13.5 daemon/call.c (call_delete_branch, monologue_delete_iter)",
    fields: { callid: "Call-ID", tag: "Tag", secs: "Delay (s)" },
  },
  {
    id: "log.rtpengine.delete-now",
    kind: "log",
    match: [
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Deleting (?<what>entire call)$/,
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Deleting (?<what>call branch) '(?<tag>[^']*)'/,
    ],
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: {what} deleted",
    text: "rtpengine removed the {what} right away after a 'delete' from the P-CSCF (no delete-delay applied) and released its relay ports. Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "info",
    source:
      "rtpengine mr13.5 daemon/call.c (call_delete_branch, monologue_delete_iter)",
    fields: { callid: "Call-ID", tag: "Tag" },
  },
  {
    id: "log.rtpengine.delete-tag-not-found",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Tag '(?<tag>[^']*)' in delete message not found, ignoring/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: delete for an unknown tag",
    text: "A 'delete' named a From/To tag that is not part of this session, so rtpengine deleted nothing and answered with the warning \"Call-ID not found or tags didn't match\". The session stays until its media timeout.",
    severity: "warn",
    action:
      "Compare the tags in the BYE or CANCEL with those of the INVITE dialog in the SIP trace.",
    source:
      "rtpengine mr13.5 daemon/call.c (call_delete_branch), daemon/call_interfaces.c (call_delete_ng)",
    fields: { tag: "Tag", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.final-stats",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Final packet stats:/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: final packet stats",
    text: "The session is being destroyed (after a delete and its delete-delay, or after a media timeout) and rtpengine prints a per-call report: one '--- Tag' line per call leg, one '------ Media' line per media section, and one '--------- Port' line per stream with its packet counters. Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "info",
    source: "rtpengine mr13.5 daemon/call.c (call_destroy)",
    fields: { callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.stats-tag",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?--- Tag '(?<tag>[^']*)'(?: \(label '(?<label>[^']*)'\))?, created (?<age>\d+:\d{2}) ago for branch '(?<branch>[^']*)'/,
    scope: { module: "rtpengine", continuation: true },
    title: "Call leg '{tag}' (stats)",
    text: "Final stats for one call leg, identified by its SIP From or To tag; the leg was created {age} (minutes:seconds) before the session ended.",
    severity: "info",
    source: "rtpengine mr13.5 daemon/call.c (call_destroy)",
    fields: {
      tag: "Tag",
      age: "Age (m:ss)",
      branch: "Via branch",
      label: "Label",
    },
  },
  {
    id: "log.rtpengine.stats-media",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?------ Media #(?<idx>\d+) \((?<type>\S+) over (?<proto>[^)]+)\) using (?<codec>.+)$/,
    scope: { module: "rtpengine", continuation: true },
    title: "Media #{idx}: {type} over {proto}, {codec}",
    text: 'Final stats header for SDP media section #{idx} of the leg above: media type {type}, transport {proto}, codec {codec} (the codec seen in the RTP, or "unknown codec" when none was seen).',
    severity: "info",
    source: "rtpengine mr13.5 daemon/call.c (call_destroy)",
    fields: { type: "Media", proto: "Transport", codec: "Codec" },
  },
  {
    id: "log.rtpengine.stats-port",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?--------- Port +(?<local>\S+?):(?<lport>\d+) *<> +(?<remote>\S+?):(?<rport>\d+) *(?<rtcp>\(RTCP\))?, SSRC (?<ssrc>[0-9a-f]+), in (?<inp>\d+) p, (?<inb>\d+) b, (?<ine>\d+) e, (?<idle>\d+) ts, out (?<outp>\d+) p, (?<outb>\d+) b, (?<oute>\d+) e/,
    scope: { module: "rtpengine", continuation: true },
    title: "Stream {local}:{lport} <> {remote|who}: in {inp} p, out {outp} p",
    text: "Per-stream counters: rtpengine's relay port {local}:{lport} paired with the endpoint {remote|who}:{rport}. 'in' counts packets, bytes and errors received from that endpoint, 'ts' is the seconds since the last packet, and 'out' counts what rtpengine sent to it. An RTP stream with 'in 0 p' means that side never sent media: one-way or no audio.",
    severity: "info",
    action:
      "If 'in' is 0 for a UE's RTP stream, check that UE's media path (bearer, firewall, the IP and port in its SDP).",
    source: "rtpengine mr13.5 daemon/call.c (call_destroy)",
    fields: {
      local: "Relay address",
      lport: "Relay port",
      remote: "Endpoint",
      rport: "Endpoint port",
      rtcp: "RTCP",
      inp: "In packets",
      inb: "In bytes",
      ine: "In errors",
      idle: "Since last packet (s)",
      outp: "Out packets",
      outb: "Out bytes",
      oute: "Out errors",
    },
  },
  {
    id: "log.rtpengine.stats-quality",
    kind: "log",
    match: [
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?------ Average MOS (?<mos>\d+\.\d), lowest MOS (?<low>\d+\.\d) \(at [\d:]+\), highest MOS (?<high>\d+\.\d) \(at [\d:]+\) lost:(?<lost>\d+)/,
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?------ respective \(avg\/min\/max\) jitter (?<jitter>\d+\/\d+\/\d+) ms, RTT-e2e (?<rtt>[\d.\/]+) ms, RTT-dsct [\d.\/]+ ms, packet loss (?<loss>\d+\/\d+\/\d+)%/,
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?--- SSRC (?<ssrc>[0-9a-f]+)$/,
    ],
    scope: { module: "rtpengine", continuation: true },
    title: "Media quality (from RTCP)",
    text: "Quality summary for one RTP source (SSRC), computed from the RTCP reports rtpengine saw during the call: MOS (average, lowest, highest), packets lost, and the average/min/max jitter, round-trip time and packet loss. Present only when the endpoints sent RTCP.",
    severity: "info",
    source: "rtpengine mr13.5 daemon/call.c (call_destroy)",
    fields: {
      ssrc: "SSRC",
      mos: "Average MOS",
      low: "Lowest MOS",
      high: "Highest MOS",
      lost: "Packets lost",
      jitter: "Jitter avg/min/max (ms)",
      rtt: "RTT e2e avg/min/max (ms)",
      loss: "Loss avg/min/max (%)",
    },
  },
  {
    id: "log.rtpengine.timeout",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Closing call due to timeout/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: call closed on media timeout",
    text: "No stream of this session received media within its timeout (60 s by default; 3600 s for muted or inactive streams and for an offer never answered), so rtpengine closed the session itself. Usually the call ended without a 'delete' reaching rtpengine (BYE lost, UE gone), or media never flowed. Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "warn",
    action:
      "If the call was still up, the UEs stopped sending RTP: check the bearer and the SDP addresses. If it had ended, check that the P-CSCF saw the BYE.",
    source:
      "rtpengine mr13.5 daemon/call.c (call_timer_iterator), daemon/main.c (timeout defaults)",
    fields: { callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.final-timeout",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Closing call due to final timeout/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: call closed on final timeout",
    text: "The session reached rtpengine's final-timeout (maximum call age), so it was closed whatever its media state. The final-timeout is off unless set; EasyIMS does not set it. Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "warn",
    action:
      "Check for a final-timeout option in /etc/rtpengine/rtpengine.conf.",
    source: "rtpengine mr13.5 daemon/call.c (call_timer_iterator)",
    fields: { callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.ports-exhausted",
    kind: "log",
    match: [
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?(?<msg>Failed to get \d+ consecutive ports on .+)$/,
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?(?<msg>Error allocating media ports|Error finding logical interface with free ports|Ran out of ports, can't engage an additional port \(for RTCP\))/,
    ],
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: no free media ports",
    text: 'rtpengine could not open the relay ports a stream needs (RTP and RTCP use consecutive ports) on its media interface: {msg}. The offer or answer then fails with "Ran out of ports" and the session is destroyed.',
    severity: "error",
    action:
      "Widen port-min/port-max (Media settings) or look for sessions that are never deleted; also check that no other process holds ports in that range.",
    source:
      "rtpengine mr13.5 daemon/media_socket.c (__get_consecutive_ports, get_consecutive_ports), daemon/call.c (monologue_offer_answer)",
    fields: { msg: "Message", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.read-error",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Read error on media socket: (?<errno>\d+) \((?<err>[^)]*)\) -- closing call/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: media socket error, call closed",
    text: "A relay socket of this session reported an error ({err}), so rtpengine destroyed the whole session. Media for this call stops.",
    severity: "error",
    source: "rtpengine mr13.5 daemon/media_socket.c (stream_fd_closed)",
    fields: { err: "Error", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.no-sink",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?Media packet from (?<from>\S+) discarded due to lack of sink/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: packet dropped, no destination yet",
    text: "A media packet from {from|who} arrived on a relay port, but rtpengine has no outgoing socket selected for the other side of that stream yet, so it dropped the packet. Expected for a moment around call setup; if it persists, that direction carries no audio.",
    severity: "warn",
    action:
      "If it persists, check that the answer went through rtpengine (an 'answer' command for this Call-ID).",
    source: "rtpengine mr13.5 daemon/media_socket.c (stream_packet)",
    fields: { from: "From", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.unknown-payload",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?RTP packet with unknown payload type (?<pt>\d+) received from (?<from>\S+)/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: RTP with payload type {pt} not in SDP",
    text: "{from|who} sent RTP with payload type {pt}, which was not negotiated in the SDP for this stream; rtpengine counts it as an error. Seen when a UE switches codec without renegotiating, or the SDP and the RTP disagree.",
    severity: "warn",
    action: "Compare the payload types in the SDP offer/answer with {pt}.",
    source: "rtpengine mr13.5 daemon/media_socket.c (media_packet_rtp_in)",
    fields: { pt: "Payload type", from: "From", callid: "Call-ID" },
  },
  {
    id: "log.rtpengine.loop-protect",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?More than (?<n>\d+) duplicate packets detected, dropping packet from (?<from>\S+?) ?to avoid potential loop/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: media loop suspected",
    text: "rtpengine saw more than {n} identical packets from {from|who} and dropped them, assuming its own output came back to it (a media loop, e.g. an SDP pointing at rtpengine's own relay address).",
    severity: "warn",
    action:
      "Check the SDP c= and m= lines of both legs: neither side should point at the other leg's relay port.",
    source: "rtpengine mr13.5 daemon/media_socket.c (media_loop_detect)",
    fields: { from: "From", n: "Threshold" },
  },
  {
    id: "log.rtpengine.kernel-table",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<callid>[^\]]*)\]: )?(?:\[(?<sub>[a-z]+)\] )?FAILED TO (?<op>DELETE|CREATE|OPEN) KERNEL TABLE (?<table>\d+) \((?<err>[^)]*)\), KERNEL FORWARDING DISABLED/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine: kernel forwarding disabled",
    text: "A kernel table was configured but rtpengine could not {op} it ({err}), so all media is relayed in user space. Calls still work, with more CPU per stream. EasyIMS's rtpengine.conf sets no kernel table, so this only appears if one was added.",
    severity: "warn",
    action:
      "Check that the rtpengine kernel module is installed and loaded for the running kernel, or remove the table option.",
    source: "rtpengine mr13.5 daemon/kernel.c (kernel_setup_table)",
    fields: { table: "Table", err: "Error" },
  },
  {
    id: "log.rtpengine.startup",
    kind: "log",
    match: [
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<sub>[a-z]+)\] )?(?<what>Startup complete), version (?<version>\S+)/,
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<sub>[a-z]+)\] )?Version (?<version>\S+) (?<what>shutting down)/,
    ],
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine {what} ({version})",
    text: "rtpengine daemon lifecycle: '{what}' for version {version}. All sessions live in memory, so a restart drops media for calls in progress and later commands for them fail with \"Unknown call-id\". Logged at INFO (hidden at EasyIMS's log-level 5).",
    severity: "info",
    source: "rtpengine mr13.5 daemon/main.c (main)",
    fields: { version: "Version" },
  },
  {
    id: "log.rtpengine.fatal-listen",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<sub>[a-z]+)\] )?Fatal error: Failed to open (?<what>.+?) connection port \((?<ep>[^)]*)\): (?<err>.+)$/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine cannot bind {what} port {ep}",
    text: 'rtpengine could not open its {what} listener on {ep} ({err}) and exited. The one the P-CSCF uses is the UDP NG control port (listen-ng, 127.0.0.1:2223); without rtpengine the P-CSCF\'s rtpengine_manage() calls fail and calls get no media anchor. "Address already in use" usually means a second rtpengine (or another process) holds the port.',
    severity: "error",
    action:
      "Check what listens on {ep} (ss -lunp) and the listen-ng line in /etc/rtpengine/rtpengine.conf.",
    source:
      "rtpengine mr13.5 daemon/main.c (create_listeners), lib/loglib.h (die)",
    fields: { what: "Listener", ep: "Address", err: "Error" },
  },
  {
    id: "log.rtpengine.fatal",
    kind: "log",
    match:
      /^(?:\[\d+\.\d+\] )?(?:(?<level>[A-Z]+): )?(?:\[(?<sub>[a-z]+)\] )?Fatal error: (?<err>.+)$/,
    scope: { module: "rtpengine", continuation: true },
    title: "rtpengine stopped: {err}",
    text: "rtpengine hit a fatal error at startup (typically a configuration problem) and exited; systemd records the exit right after.",
    severity: "error",
    action:
      "Fix the setting named in the message in /etc/rtpengine/rtpengine.conf (written from the Media settings), then restart rtpengine-daemon.",
    source: "rtpengine mr13.5 lib/loglib.h (die), daemon/main.c (options)",
    fields: { err: "Error" },
  },

  // -------------------------------------------------------------------- pyHSS
  {
    id: "log.pyhss.banner-header",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>INFO)\]\s*$/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS startup banner",
    text: "First line of the multi-line banner a pyHSS service prints when it starts; the next lines are ASCII art and the service name.",
    severity: "muted",
    source: "pyHSS 2.0.2 lib/banners.py, lib/logtool.py (logStdout)",
  },
  {
    id: "log.pyhss.banner-art",
    kind: "log",
    match: /^ *#[# ]*$/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS startup banner",
    text: "ASCII art from the pyHSS startup banner. Nothing to read here.",
    severity: "muted",
    source: "pyHSS 2.0.2 lib/banners.py",
  },
  {
    id: "log.pyhss.banner-service",
    kind: "log",
    match:
      /^\s*(?<svc>Diameter|HSS|Geographic Redundancy|Metric|Log) Service\s*$/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS {svc} service started",
    text: "The banner names the pyHSS service that just started. pyhss-diameter.service runs the Diameter service (TCP listener for the CSCFs) and pyhss-hss.service the HSS service (answers the Cx/Sh requests the Diameter service queues in Redis).",
    severity: "info",
    source:
      "pyHSS 2.0.2 lib/banners.py, services/diameterService.py, services/hssService.py",
    fields: { svc: "Service" },
  },
  {
    id: "log.pyhss.serving-on",
    kind: "log",
    match: /^\[Diameter\] Serving on (?<addrs>.+)$/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS Diameter listening on {addrs}",
    text: "The pyHSS Diameter service is listening on {addrs} (bind_ip and bind_port from /etc/pyhss/config.yaml; 127.0.1.3:3868 in the default EasyIMS layout). The I-CSCF and S-CSCF connect here as Diameter clients for Cx.",
    severity: "ok",
    source: "pyHSS 2.0.2 services/diameterService.py (startServer)",
    fields: { addrs: "Address" },
  },
  {
    id: "log.pyhss.library-init",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] Initialized Diameter Library/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS Diameter library initialised",
    text: "The HSS service loaded its Diameter library; the next lines print the identity it answers with.",
    severity: "info",
    source: "pyHSS 2.0.2 lib/diameter.py (Diameter.__init__)",
  },
  {
    id: "log.pyhss.identity",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] (?<key>Origin Host|Realm|Product Name|PLMN): (?<val>.+)$/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS {key}: {val}",
    text: "Startup setting of the HSS: {key} is {val}. Origin Host and Realm identify the HSS in every answer; they should agree with the HSS peer (hss.<IMS domain>) in the I-CSCF and S-CSCF Diameter (cdp) configuration.",
    severity: "info",
    source:
      "pyHSS 2.0.2 lib/diameter.py (Diameter.__init__); EasyIMS pyhss/config.yaml.tmpl",
    fields: { key: "Setting", val: "Value" },
  },
  {
    id: "log.pyhss.eir-skip",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] Not loading EIR IMEI TAC Database/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS: EIR TAC database not loaded",
    text: "pyHSS skips its optional IMEI TAC database (an EIR feature) because none is configured. Not used by the IMS.",
    severity: "muted",
    source: "pyHSS 2.0.2 lib/database.py (Database.__init__)",
  },
  {
    id: "log.pyhss.schema-version",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] New database schema version is (?<ver>\d+)/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS database upgraded to schema {ver}",
    text: "pyHSS upgraded its database (ims_hss_db) to schema version {ver} at startup; this happens once after an install or upgrade.",
    severity: "info",
    source: "pyHSS 2.0.2 lib/databaseSchema.py (set_version)",
    fields: { ver: "Schema version" },
  },
  {
    id: "log.pyhss.new-connection",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] New Connection from: (?<ip>\S+) on port (?<port>\d+)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: Diameter connection from {ip|who}",
    text: "A Diameter client opened a TCP connection to pyHSS from {ip|who}, source port {port}. In our stack these are the I-CSCF and S-CSCF (cdp module); because all run on the same host the source address is often 127.0.0.1, and the 'Active Peers' line that follows names the peer by its Origin-Host.",
    severity: "info",
    source: "pyHSS 2.0.2 services/diameterService.py (handleConnection)",
    fields: { ip: "Peer address", port: "Peer port" },
  },
  {
    id: "log.pyhss.validated-peer",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[inboundDataWorker\] \[[^\]]*\] Validated peer: (?<ip>\S+) on port (?<port>\d+)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: first message from {ip|who} accepted",
    text: "pyHSS decoded the first Diameter message on this connection (normally the CER) and recorded the sender's Origin-Host as the peer name. This step checks no peer list: it only needs a decodable message carrying an Origin-Host.",
    severity: "info",
    source:
      "pyHSS 2.0.2 services/diameterService.py (inboundDataWorker, validateDiameterInbound)",
    fields: { ip: "Peer address", port: "Peer port" },
  },
  {
    id: "log.pyhss.active-peers",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[logActivePeers\] (?<count>\d+) Active Peers/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: {count} Diameter peer(s) known",
    text: "pyHSS lists the Diameter peers it knows after a connect or disconnect. Each entry shows the peer's address, Hostname (its Origin-Host, e.g. icscf.<domain> or scscf.<domain>) and Connected=True/False. Disconnected entries are pruned after active_diameter_peers_timeout (10 s in our config). With the IMS up, expect the I-CSCF and the S-CSCF.",
    severity: "info",
    action:
      "If a CSCF is missing or shows Connected=False, check that CSCF's log for its HSS peer state.",
    source:
      "pyHSS 2.0.2 services/diameterService.py (logActivePeers); EasyIMS pyhss/config.yaml.tmpl",
    fields: { count: "Peers" },
  },
  {
    id: "log.pyhss.connection-closed",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[handleConnection\] \[[^\]]*\] Connection closed for (?<ip>\S+) on port (?<port>\d+)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: Diameter connection from {ip|who} closed",
    text: "The TCP connection from {ip|who} (port {port}) ended: the peer closed it, it sent nothing for client_socket_timeout (300 s), or a read failed. Expected when a CSCF restarts; it reconnects from a new port.",
    severity: "warn",
    action:
      "If no new connection follows, check the I-CSCF and S-CSCF logs (cdp) for their HSS peer state.",
    source: "pyHSS 2.0.2 services/diameterService.py (handleConnection)",
    fields: { ip: "Peer address", port: "Peer port" },
  },
  {
    id: "log.pyhss.writer-closed",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[writeOutboundData\] \[[^\]]*\] Connection closed for (?<ip>\S+) on port (?<port>\d+), closing writer/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: send path to {ip|who} closed",
    text: "pyHSS could no longer send answers to {ip|who} (port {port}) and stopped the writer for that connection; the connection is torn down. The Python error text follows on the same and next lines.",
    severity: "warn",
    source: "pyHSS 2.0.2 services/diameterService.py (writeOutboundData)",
    fields: { ip: "Peer address", port: "Peer port" },
  },
  {
    id: "log.pyhss.socket-exception",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[readInboundData\] \[[^\]]*\] Socket Exception for (?<ip>\S+) on port (?<port>\d+), closing connection/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: read from {ip|who} failed, closing",
    text: "Reading from the Diameter connection of {ip|who} failed or timed out (no data for client_socket_timeout, 300 s in our config), so pyHSS closes it. The next line holds the error text; it is empty for a timeout.",
    severity: "warn",
    action:
      "Watchdog traffic (DWR/DWA; pyHSS sends a DWR every 5 s with send_dwr on) normally keeps the connection busy, so a timeout means the peer went silent: check that CSCF is running.",
    source:
      "pyHSS 2.0.2 services/diameterService.py (readInboundData); EasyIMS pyhss/config.yaml.tmpl",
    fields: { ip: "Peer address", port: "Peer port" },
  },
  {
    id: "log.pyhss.invalid-header",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[readInboundData\] \[[^\]]*\] Invalid Diameter header from (?<ip>\S+) on port (?<port>\d+) \(version (?<ver>\d+), length (?<len>\d+)\)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: non-Diameter data from {ip|who}",
    text: "Data from {ip|who} did not start with a valid Diameter header (version {ver}, length {len}; Diameter needs version 1 and a length of at least 20), so pyHSS closed the connection.",
    severity: "error",
    action:
      "Something other than a Diameter peer is talking to port 3868, or the stream got out of step: check which process uses that source address and port.",
    source:
      "pyHSS 2.0.2 services/diameterService.py (readInboundData); RFC 6733 §3",
    fields: {
      ip: "Peer address",
      port: "Peer port",
      ver: "Version",
      len: "Length",
    },
  },
  {
    id: "log.pyhss.invalid-inbound",
    kind: "log",
    match: [
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[inboundDataWorker\] \[[^\]]*\] Invalid Diameter Inbound, discarding data/,
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[validateDiameterInbound\] (?:Exception|AVPs):/,
    ],
    scope: { module: "pyhss", continuation: true },
    title: "HSS: first message from a peer rejected",
    text: "pyHSS could not decode the first message of a new connection or find its Origin-Host, so it discarded the data; the peer never gets an answer. The validateDiameterInbound lines carry the Python error and the decoded AVPs.",
    severity: "error",
    action:
      "Check the Diameter settings (Origin-Host) of the peer that just connected.",
    source:
      "pyHSS 2.0.2 services/diameterService.py (inboundDataWorker, validateDiameterInbound)",
  },
  {
    id: "log.pyhss.peer-pruned",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] Deleted (?<peer>\S+) from (?<key>\S+) successfully\./,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: stale peer entry {peer} removed",
    text: "Housekeeping, despite the ERROR level: pyHSS removed the peer entry {peer} (address-port) from its Redis peer table, because that connection has been closed for longer than active_diameter_peers_timeout (10 s in our config) or the same Origin-Host reconnected from a new port.",
    severity: "muted",
    source:
      "pyHSS 2.0.2 services/diameterService.py (handleActiveDiameterPeers), lib/messagingAsync.py (deleteHashKey)",
    fields: { peer: "Peer (ip-port)", key: "Redis key" },
  },
  {
    id: "log.pyhss.peer-task-error",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[(?<task>handleOutboundDwr|handleActiveDiameterPeers|inboundDataWorker|logActivePeers)\] (?:\[[^\]]*\] )?(?:Exception|Error removing stale peer)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS Diameter service: error in {task}",
    text: "An internal task of the pyHSS Diameter service ({task}) raised an exception and carries on; the Python traceback follows. These tasks keep the peer table in Redis and send DWR keepalives, so Redis trouble is the usual cause.",
    severity: "warn",
    action: "Check redis-server.service and the traceback lines that follow.",
    source: "pyHSS 2.0.2 services/diameterService.py",
    fields: { task: "Task" },
  },
  {
    id: "log.pyhss.connection-exception",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[Diameter\] \[handleConnection\] \[[^\]]*\] Unhandled exception in diameterService\.handleConnection: (?<err>.*)$/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS: connection handler failed",
    text: "Handling a Diameter connection failed with an unexpected error ({err}); that connection is dropped.",
    severity: "error",
    source: "pyHSS 2.0.2 services/diameterService.py (handleConnection)",
    fields: { err: "Error" },
  },
  {
    id: "log.pyhss.response-error",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[diameter\.py\] \[generateDiameterResponse\] \[(?<cmd>[A-Za-z]*)\] Error generating response/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS failed to answer a {cmd}",
    text: "The pyHSS handler for this {cmd} raised an exception, so no answer is sent at all. The CSCF that sent it (I-CSCF for UAR/LIR, S-CSCF for MAR/SAR) waits until its Diameter transaction times out and then fails the SIP request. The Python traceback follows on the next lines.",
    severity: "error",
    action:
      "Read the last traceback line for the cause; subscriber data (IMS subscriber, AuC) and database access are the usual suspects.",
    source:
      "pyHSS 2.0.2 lib/diameter.py (generateDiameterResponse), services/hssService.py (handleQueue)",
    fields: { cmd: "Request" },
  },
  {
    id: "log.pyhss.outbound-failed",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[HSS\] \[handleQueue\] Failed to generate diameter outbound: (?<err>.*)$/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS could not process a request",
    text: "The HSS service could not build an answer for a queued Diameter request ({err}); the request is dropped without an answer and the CSCF times out.",
    severity: "error",
    source: "pyHSS 2.0.2 services/hssService.py (handleQueue)",
    fields: { err: "Error" },
  },
  {
    id: "log.pyhss.queue-exception",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[HSS\] \[handleQueue\] Exception:/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS request loop error",
    text: "The loop of the HSS service that takes Diameter requests from Redis raised an exception and restarts the loop; requests in that batch may go unanswered. The traceback follows.",
    severity: "error",
    action: "Check redis-server.service and the traceback lines that follow.",
    source: "pyHSS 2.0.2 services/hssService.py (handleQueue)",
  },
  {
    id: "log.pyhss.metrics-error",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[HSS\] \[handleQueue\] Error updating (?<metric>prom_\w+)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS metric update failed",
    text: "pyHSS could not update the Prometheus counter {metric}; request handling carries on. Only the metrics are affected.",
    severity: "warn",
    source: "pyHSS 2.0.2 services/hssService.py (handleQueue)",
    fields: { metric: "Metric" },
  },
  {
    id: "log.pyhss.db-rollback",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] An error occurred, rolling back session: (?<err>.*)$/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS database update failed",
    text: "A pyHSS database update was rolled back ({err}). In the IMS flow this is the serving S-CSCF update on SAR, which fails when no IMS subscriber row exists for the IMSI or the database is unreachable; the SAR then gets no answer.",
    severity: "error",
    action:
      "Check that the subscriber has an IMS subscriber entry (Subscribers page) and that mariadb.service is up.",
    source:
      "pyHSS 2.0.2 lib/database.py (Update_Serving_CSCF), lib/diameter.py (Answer_16777216_301)",
    fields: { err: "Error" },
  },
  {
    id: "log.pyhss.db-query",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] Failed to (?:query|query or update object|commit session), error: (?<err>.*)$/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS database error",
    text: "A pyHSS database operation failed ({err}). Diameter answers that need this data fail or are not sent.",
    severity: "error",
    action:
      "Check mariadb.service and the pyhss database user in /etc/pyhss/config.yaml.",
    source: "pyHSS 2.0.2 lib/database.py (GetObj, UpdateObj, CreateObj)",
    fields: { err: "Error" },
  },
  {
    id: "log.pyhss.sh-user-unknown",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] No MSISDN or IMSI matched from Sh User-Data-Answer input/,
    scope: { module: "pyhss", continuation: true },
    title: "Sh UDR for an unknown user",
    text: "An Sh User-Data-Request named a user (MSISDN or public identity) for whom pyHSS has no IMS subscriber, so it answers Experimental-Result-Code 5001 (DIAMETER_ERROR_USER_UNKNOWN). Sh requests come from application servers, not from the CSCFs.",
    severity: "warn",
    action:
      "Check the identity the application server asked for against the subscriber's MSISDN and IMPU.",
    source:
      "pyHSS 2.0.2 lib/diameter.py (Answer_16777217_306); TS 29.329 §6.1.1, §6.2; TS 29.229 §6.2.2.1",
  },
  {
    id: "log.pyhss.decode-failsafe",
    kind: "log",
    match:
      /^(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] \[diameter\.py\] \[(?<fn>decodeAvpPacket|split_diameter_message)\] (?:Diameter (?:Sub-)?AVP Decoder Failsafe activated|Error splitting diameter message)/,
    scope: { module: "pyhss", continuation: true },
    title: "HSS could not fully decode a message",
    text: "pyHSS gave up decoding part of a Diameter message ({fn}): either more than 100 AVPs at one level, or a malformed length. AVPs after that point are ignored, which can make the answer wrong or missing.",
    severity: "warn",
    source:
      "pyHSS 2.0.2 lib/diameter.py (decodeAvpPacket, split_diameter_message)",
    fields: { fn: "Step" },
  },
  {
    id: "log.pyhss.redis-error",
    kind: "log",
    match: /^redis\.exceptions\.(?<exc>\w+): (?<err>.*)$/,
    scope: { module: "pyhss", continuation: true },
    title: "pyHSS cannot use Redis: {exc}",
    text: "Last line of a Python traceback: pyHSS failed to talk to Redis ({err}). The pyHSS services pass every Diameter request, answer, peer entry and log record through Redis, so Cx and Sh stop working while Redis is unreachable. The HSS service keeps retrying, so expect this traceback to repeat (followed by '[HSS] [handleQueue] Exception' lines) until Redis is back.",
    severity: "error",
    action:
      "Check redis-server.service (pyhss-hss.service requires it) and the redis host/port in /etc/pyhss/config.yaml.",
    source:
      "pyHSS 2.0.2 lib/messaging.py (awaitBulkMessage), lib/messagingAsync.py, services/hssService.py (handleQueue); redis-py 5.0.0 (pinned in requirements.txt)",
    fields: { exc: "Exception", err: "Error" },
  },
  {
    id: "log.pyhss.traceback",
    kind: "log",
    match:
      /^(?:(?:\[\d{2}\/\d{2}\/\d{4} \d{2}:\d{2}:\d{2}[^\]]*\] )?\[(?<level>[A-Z]+)\] )?Traceback \(most recent call last\):\s*$/,
    scope: { module: "pyhss", continuation: true },
    title: "Python traceback",
    text: "pyHSS logged a Python exception. The next lines show the call stack, and the last of them names the exception type and message; the pyHSS line just before says which step failed.",
    severity: "error",
    source: "pyHSS 2.0.2 (traceback.format_exc() in its error logs)",
  },

  // ------------------------------------------------------------------ systemd
  {
    id: "log.systemd.starting",
    kind: "log",
    match:
      /^Starting (?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope))(?: - (?<desc>.+?))?\.\.\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: starting {unit}",
    text: "systemd began starting {unit}, after a boot, a manual start or restart, an apply from EasyIMS, or an automatic restart.",
    severity: "info",
    source: "systemd v260 src/core/job.c (job_emit_start_message)",
    fields: { unit: "Unit", desc: "Description" },
  },
  {
    id: "log.systemd.started",
    kind: "log",
    match:
      /^Started (?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope))(?: - (?<desc>.+?))?\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} started",
    text: "systemd reports {unit} as started. For our Type=simple services this means the process was launched; whether it then initialised correctly shows in its own log lines that follow.",
    severity: "ok",
    source: "systemd v260 src/core/job.c (job_done_message_format)",
    fields: { unit: "Unit", desc: "Description" },
  },
  {
    id: "log.systemd.stopping",
    kind: "log",
    match:
      /^Stopping (?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope))(?: - (?<desc>.+?))?\.\.\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: stopping {unit}",
    text: "systemd is stopping {unit}: a stop or restart was requested (manually, by EasyIMS applying a configuration, or at shutdown). Stopping a CSCF or rtpengine interrupts calls and registrations it handles.",
    severity: "info",
    source: "systemd v260 src/core/job.c (job_emit_start_message)",
    fields: { unit: "Unit", desc: "Description" },
  },
  {
    id: "log.systemd.stopped-error",
    kind: "log",
    match:
      /^Stopped (?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope))(?: - (?<desc>.+?))? with error\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} stopped with error",
    text: "The stop job for {unit} finished with an error, for example the process had to be killed or exited with a failure while stopping.",
    severity: "error",
    action:
      "Look at the lines before for 'Stopping timed out' or 'Main process exited'.",
    source: "systemd v260 src/core/job.c (job_done_message_format)",
    fields: { unit: "Unit", desc: "Description" },
  },
  {
    id: "log.systemd.stopped",
    kind: "log",
    match:
      /^Stopped (?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope))(?: - (?<desc>.+?))?(?<! with error)\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} stopped",
    text: "systemd finished stopping {unit}. It is down until the next start.",
    severity: "info",
    source: "systemd v260 src/core/job.c (job_done_message_format)",
    fields: { unit: "Unit", desc: "Description" },
  },
  {
    id: "log.systemd.start-failed",
    kind: "log",
    match:
      /^(?<what>Failed to start|Timed out starting|Dependency failed for) (?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope))(?: - (?<desc>.+?))?\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {what} {unit}",
    text: "Starting {unit} did not succeed: {what}. 'Dependency failed' means a unit it requires failed first (pyhss-diameter requires pyhss-hss, which requires mariadb and redis-server).",
    severity: "error",
    action:
      "Read the unit's own lines just before this one, and 'Main process exited' / 'Failed with result' for the reason.",
    source:
      "systemd v260 src/core/job.c (job_done_message_format); EasyIMS systemd/pyhss-*.service",
    fields: { unit: "Unit", desc: "Description", what: "Result" },
  },
  {
    id: "log.systemd.deactivated",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): Deactivated successfully\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} ended cleanly",
    text: "{unit} stopped and systemd recorded no failure (the process exited normally or on the stop signal).",
    severity: "info",
    source: "systemd v260 src/core/unit.c (unit_log_success)",
    fields: { unit: "Unit" },
  },
  {
    id: "log.systemd.consumed",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): Consumed (?<cpu>.+?) CPU time(?: over (?<wall>.+?) wall clock time)?(?:, (?<mem>[^,]+?) memory peak)?(?:, .*)?\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} resource usage",
    text: "Resource summary systemd logs when {unit} stops: CPU time used ({cpu}) and, when available, the run time and peak memory shown in the table. Informational only.",
    severity: "muted",
    source: "systemd v260 src/core/unit.c (unit_log_resources)",
    fields: {
      unit: "Unit",
      cpu: "CPU time",
      wall: "Run time",
      mem: "Memory peak",
    },
  },
  {
    id: "log.systemd.process-exited",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): (?<kind>Main|Control) process exited, code=(?<code>\w+), status=(?<status>\d+\/[\w+-]+)(?<ok> \(success\))?$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} process exited ({code}, {status})",
    text: "The {kind} process of {unit} ended: code={code} (exited = it called exit, killed = a signal, dumped = it crashed with a core dump), status={status} (exit code or signal name). systemd logs this at notice or warning level only when it counts as a failure.",
    severity: "error",
    action:
      "Read the unit's last own log lines before this one; for code=dumped or killed check for crashes (coredumpctl) or the OOM killer.",
    source:
      "systemd v260 src/core/unit.c (unit_log_process_exit), src/core/service.c (service_sigchld_event)",
    fields: { unit: "Unit", kind: "Process", code: "Code", status: "Status" },
  },
  {
    id: "log.systemd.failed-result",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): Failed with result '(?<result>[\w-]+)'\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} failed ({result})",
    text: "{unit} entered the failed state with result '{result}': exit-code (non-zero exit), signal or core-dump (killed or crashed), timeout (start or stop took too long), watchdog, oom-kill, or start-limit-hit (restarted too often).",
    severity: "error",
    action:
      "Our services use Restart=on-failure, so a 'Scheduled restart job' line usually follows; fix the cause shown in the unit's lines above.",
    source:
      "systemd v260 src/core/unit.c (unit_log_failure), src/core/service.c (service_result_table); EasyIMS systemd/*.service",
    fields: { unit: "Unit", result: "Result" },
  },
  {
    id: "log.systemd.restart-scheduled",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): Scheduled restart job(?: immediately on client request)?, restart counter is at (?<n>\d+)\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: restarting {unit} (attempt {n})",
    text: "{unit} failed and systemd queued an automatic restart (Restart=on-failure, RestartSec=5 s in our units); this is restart number {n} since the unit was last healthy.",
    severity: "warn",
    action:
      "A rising counter means the service keeps crashing: read its lines before each restart. Too many restarts in a short time end in 'Start request repeated too quickly'.",
    source:
      "systemd v260 src/core/service.c (service_enter_restart); EasyIMS systemd/*.service",
    fields: { unit: "Unit", n: "Restart counter" },
  },
  {
    id: "log.systemd.start-limit",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): Start request repeated too quickly\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd gave up restarting {unit}",
    text: "{unit} was started too many times within the start-limit interval, so systemd refuses further starts and leaves it failed (result start-limit-hit). The service stays down until someone intervenes.",
    severity: "error",
    action:
      "Fix the crash cause, then run: systemctl reset-failed {unit} && systemctl start {unit}.",
    source: "systemd v260 src/core/unit.c (unit_test_start_limit)",
    fields: { unit: "Unit" },
  },
  {
    id: "log.systemd.stop-timeout",
    kind: "log",
    match:
      /^(?<unit>[\w@.:\\-]+?\.(?:service|socket|target|timer|mount|path|slice|scope)): Stopping timed out\. (?<step>Terminating|Aborting|Killing|Skipping SIGKILL)\.$/,
    scope: { module: "systemd", continuation: true },
    title: "systemd: {unit} did not stop in time",
    text: "{unit} did not exit within its stop timeout, so systemd escalates: {step}. The process is likely hung.",
    severity: "warn",
    source: "systemd v260 src/core/service.c (service_dispatch_timer)",
    fields: { unit: "Unit", step: "Next step" },
  },
];
