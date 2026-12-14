// MMTel supplementary services (ADR-0029): the SIP headers and parameters
// the TAS (kamailio-tas) and the S-CSCF's ISC use, and the TAS's log lines
// (internal/ims/templates/kamailio_tas/kamailio_tas.cfg, all "MMTel: ...").
import type { Entry } from "../types.ts";

const CFG = "EasyIMS kamailio_tas/kamailio_tas.cfg";
const script = { module: "<script>" } as const;

const headers: Entry[] = [
  {
    id: "sip.hdr.p-served-user",
    kind: "sip-header",
    match: "P-Served-User",
    title: "P-Served-User: whose services apply",
    text: "Added by the S-CSCF on requests it sends to an application server over ISC: the user whose services the AS must run, with sescase (orig: the caller's leg, term: the called party's) and regstate (reg or unreg). The MMTel TAS uses it to pick the subscriber and the service set.",
    source: "RFC 5502; TS 24.229 §5.4.3.2, §5.4.3.3; " + CFG + " route[MMTEL]",
  },
  {
    id: "sip.hdr.diversion",
    kind: "sip-header",
    match: "Diversion",
    title: "Diversion: the call was forwarded (pre-IMS form)",
    text: "Who forwarded the call and why (reason), and how many times (counter). IMS records forwarding in History-Info instead; the EasyIMS TAS adds Diversion only when MMTel → Services → Add a Diversion header is on, for carriers and voicemail systems that need it.",
    source: "RFC 5806; TS 24.604 §4.5.2.6.2",
  },
  {
    id: "sip.hdr.refer-sub",
    kind: "sip-header",
    match: "Refer-Sub",
    title: "Refer-Sub: whether a REFER creates a subscription",
    text: "false asks the recipient of the REFER not to send NOTIFYs about the transfer's progress. IMS phones send it when adding a party to a conference.",
    source: "RFC 4488",
  },
  {
    id: "sip.hdr.x-easyims-vm",
    kind: "sip-header",
    match: ["X-EasyIMS-VM", "X-EasyIMS-VM-Box", "X-EasyIMS-VM-Why"],
    title: "X-EasyIMS-VM: what voicemail does with the call",
    text: "EasyIMS-internal, from the TAS to the voicemail instance: X-EasyIMS-VM is deposit (leave a message), main (open the caller's own mailbox without a PIN) or login (ask for a mailbox number and PIN); X-EasyIMS-VM-Box is the mailbox and X-EasyIMS-VM-Why busy or unavail (which greeting plays). The TAS removes any that come with a caller's INVITE, so only easyims-mmtel's decision chooses the mailbox.",
    source: "ADR-0033; " + CFG + " route[VOICEMAIL]",
  },
  {
    id: "sip.hdr.x-easyims-conf",
    kind: "sip-header",
    match: "X-EasyIMS-Conf",
    title: "X-EasyIMS-Conf: create a conference",
    text: "EasyIMS-internal, between the TAS and the conference focus: create on the INVITE the TAS turned from a conference factory call into a new conference. The TAS removes it from every other request to the focus, so phones cannot create conferences by dialling a made-up conference URI.",
    source: CFG + " route[CONF_FACTORY], route[CONF_CLEAN]",
  },
  {
    id: "sip.hdr.x-3gpp-intended-identity",
    kind: "sip-header",
    match: "X-3GPP-Intended-Identity",
    title: "X-3GPP-Intended-Identity: whom a Ut request acts for",
    text: "HTTP header (not SIP) of Ut/XCAP requests: the public identity the phone acts for. easyims-mmtel refuses a request whose header names another subscriber than the document it changes.",
    source: "TS 24.109 §5.2.3.4; TS 24.623 §5.2.1",
  },
];

const params: Entry[] = [
  {
    id: "sip.param.p-served-user.sescase",
    kind: "sip-param",
    scope: { header: "p-served-user" },
    match: "sescase",
    title: "sescase={value}: which leg",
    text: "orig: the served user is calling (originating services: outgoing barring, caller ID restriction). term: the served user is called (terminating services: forwarding, incoming barring, Do Not Disturb, caller ID presentation).",
    source: "RFC 5502 §6",
  },
  {
    id: "sip.param.p-served-user.regstate",
    kind: "sip-param",
    scope: { header: "p-served-user" },
    match: "regstate",
    title: "regstate={value}: registered or not",
    text: "reg: the served user is registered. unreg: not registered (the S-CSCF runs the unregistered iFCs); for a called party the TAS applies forwarding on not registered (CFNL) or, if allowed, not reachable.",
    source: "RFC 5502 §6; TS 24.604 §4.5.2.6.5",
  },
  {
    id: "sip.param.history-info.index",
    kind: "sip-param",
    scope: { header: "history-info" },
    match: "index",
    title: "index={value}: position in the retargeting tree",
    text: "Dotted index of this entry (1, 1.1, 1.1.1): each retarget adds a level below the entry it came from.",
    source: "RFC 7044 §9.3",
  },
  {
    id: "sip.param.history-info.mp",
    kind: "sip-param",
    scope: { header: "history-info" },
    match: "mp",
    title: "mp={value}: retargeted by changing the user",
    text: "This target replaced the user of the entry with index {value}: the call was forwarded (diverted) from that user, for example by the MMTel TAS.",
    source: "RFC 7044 §9.4",
  },
  {
    id: "sip.param.history-info.rc",
    kind: "sip-param",
    scope: { header: "history-info" },
    match: "rc",
    title: "rc={value}: same user, new contact",
    text: "This entry is the entry {value} resolved to a registered contact of the same user (not a diversion).",
    source: "RFC 7044 §9.4",
  },
  {
    id: "sip.param.history-info.np",
    kind: "sip-param",
    scope: { header: "history-info" },
    match: "np",
    title: "np={value}: no change of target",
    text: "The request URI did not change at this step (a hop recorded for completeness).",
    source: "RFC 7044 §9.4",
  },
  {
    id: "sip.param.diversion.reason",
    kind: "sip-param",
    scope: { header: "diversion" },
    match: "reason",
    title: "reason={value}: why it was forwarded",
    text: "unconditional (always), user-busy (busy), no-answer, unavailable (not reachable or not registered), deflection, time-of-day, do-not-disturb, out-of-service, away, unknown.",
    source: "RFC 5806 §4",
  },
  {
    id: "sip.param.diversion.counter",
    kind: "sip-param",
    scope: { header: "diversion" },
    match: "counter",
    title: "counter={value}: forwards so far",
    text: "How many times the call has been forwarded.",
    source: "RFC 5806 §4",
  },
];

const uriParams: Entry[] = [
  {
    id: "sip.uri.cause",
    kind: "uri-param",
    match: /^cause=(?<code>\d+)$/,
    title: "cause={code}: why the call was forwarded here",
    text: "In a History-Info entry, the diversion that led to this target: 302 always (CFU), 486 busy (CFB), 408 no answer (CFNRy), 503 not reachable (CFNRc), 404 not registered (CFNL), 480 temporarily unavailable, 487 deflection during alerting, 480 Do Not Disturb.",
    source: "RFC 4458 §3; TS 24.604 §4.5.2.6.2, Table 4.5.2.6.2-1",
  },
  {
    id: "sip.uri.cause.plain",
    kind: "uri-param",
    match: "cause",
    title: "cause: the forwarding cause",
    text: "A SIP response code saying why the call was forwarded to this URI (RFC 4458), as the MMTel TAS writes in History-Info.",
    source: "RFC 4458 §3",
  },
  {
    id: "sip.uri.target",
    kind: "uri-param",
    match: "target",
    title: "target: the original called identity",
    text: "In a forwarded call's URI, the identity the call was originally for (RFC 4458 voicemail and IVR targets).",
    source: "RFC 4458 §3",
  },
];

const featureTags: Entry[] = [
  {
    id: "sip.feature.isfocus",
    kind: "feature-tag",
    match: "isfocus",
    title: "isfocus: this is a conference",
    text: "In a Contact, says the URI is a conference focus. The phone then shows a conference and sends REFERs to it to add or remove participants. The EasyIMS TAS adds it to replies from the conference focus.",
    source:
      "RFC 4579 §3; TS 24.147 §5.3.2.3.1; " +
      CFG +
      " onreply_route[CONF_REPLY]",
  },
];

const logs: Entry[] = [
  {
    id: "log.tas.not-isc",
    kind: "log",
    scope: script,
    match:
      /^MMTel: (?<method>\S+) to (?<ruri>\S+) did not come over ISC; refused/,
    title: "TAS: request not from the S-CSCF",
    text: "The TAS got a {method} for {ruri} without the S-CSCF's ISC Route header, so it did not come through the iFCs; it answers 404. Only the S-CSCF should send requests to the TAS.",
    severity: "warn",
    source: CFG + " request_route",
    where: "TAS request_route",
  },
  {
    id: "log.tas.register-failed",
    kind: "log",
    scope: script,
    match:
      /^MMTel: registration of (?<impu>\S+) not recorded \(HTTP (?<rc>\d+)\)/,
    title: "TAS: third-party registration not recorded",
    text: "easyims-mmtel did not take the REGISTER copy for {impu} (HTTP {rc}; below 100 is a connection error). The registration itself succeeded; only Ut is affected: that phone needs a Ut password or gets 403 until its next registration.",
    severity: "warn",
    action: "Check that easyims-mmtel is running (Services) and its log.",
    source: CFG + " route[THIRD_PARTY_REGISTER]",
    where: "TAS route[THIRD_PARTY_REGISTER]",
  },
  {
    id: "log.tas.no-psu",
    kind: "log",
    scope: script,
    match: /^MMTel: INVITE without P-Served-User/,
    title: "TAS: no served user",
    text: "The INVITE has no P-Served-User header, so the TAS cannot tell whose services apply; the call continues unchanged.",
    severity: "warn",
    source: CFG + " route[MMTEL]",
    where: "TAS route[MMTEL]",
  },
  {
    id: "log.tas.no-decision",
    kind: "log",
    scope: script,
    match:
      /^MMTel: no decision for (?<case>\S+) (?<served>\S+) \(HTTP (?<rc>\d+)\)/,
    title: "TAS: no decision, services skipped",
    text: "easyims-mmtel did not answer for {served} ({case}) within the decision timeout or failed (HTTP {rc}; 28 is a timeout, 7 no connection). The call continues without supplementary services.",
    severity: "warn",
    action:
      "Check easyims-mmtel (Services, logs) and the decision timeout on the MMTel page.",
    source: CFG + " route[MMTEL]",
    where: "TAS route[MMTEL]",
  },
  {
    id: "log.tas.reject",
    kind: "log",
    scope: script,
    match:
      /^MMTel: (?<svc>\S+) rejects the call to (?<served>\S+) with (?<code>\d+)/,
    title: "TAS: {svc} refuses the call",
    text: "A supplementary service refused the call ({code}): OCB or ICB barring (603), ACR anonymous call rejection (433) or DND Do Not Disturb. Served user: {served}.",
    severity: "warn",
    source: CFG + " route[MMTEL]",
    where: "TAS route[MMTEL]",
  },
  {
    id: "log.tas.divert",
    kind: "log",
    scope: script,
    match:
      /^MMTel: (?<svc>\S+) forwards the call to (?<served>\S+) to (?<target>\S+?)(?: after (?<code>\d+))?$/,
    title: "TAS: {svc} forwards the call",
    text: "Call forwarding ({svc}) sends the call for {served} to {target}. CFU and CFNL forward at once; CFB, CFNRy and CFNRc after the phone was busy, did not answer, or could not be reached. The S-CSCF then routes the call to the target as a call from the forwarding subscriber.",
    source: CFG + " route[MMTEL], failure_route[MMTEL_FAILURE]",
    where: "TAS route[MMTEL] / failure_route[MMTEL_FAILURE]",
  },
  {
    id: "log.tas.conference",
    kind: "log",
    scope: script,
    match: /^MMTel: conference (?<focus>\S+) for (?<served>\S+)/,
    title: "TAS: conference created",
    text: "{served} called the conference factory; the call goes to the conference focus as {focus}.",
    source: CFG + " route[CONF_FACTORY]",
    where: "TAS route[CONF_FACTORY]",
  },
  {
    id: "log.tas.conference-dial-out",
    kind: "log",
    scope: script,
    match: /^MMTel: conference (?<conf>\S+) calls (?<target>\S+)/,
    title: "TAS: the conference calls a participant",
    text: "A phone in {conf} asked (REFER) for {target} to be added. The focus's call leaves through the S-CSCF as the conference's own call: to a phone on this IMS, or out through the PSTN gateway. With a Replaces header it takes over the call between the inviting phone and {target}.",
    source:
      "TS 24.147 §5.3.2.5.4; TS 24.605 §4.5.2.1.2; " +
      CFG +
      " route[CONF_DIAL_OUT]",
    where: "TAS route[CONF_DIAL_OUT]",
  },
  {
    id: "log.tas.conference-join",
    kind: "log",
    scope: script,
    match: /^MMTel: (?<conf>sip:\S+) joined by (?<who>\S+)/,
    title: "TAS: someone dials into a conference",
    text: "{who} called the conference URI {conf} directly; the call goes to the conference focus, which refuses it (404) when the conference has ended and (486) when it is full.",
    source: "TS 24.147 §5.3.1.4; " + CFG + " route[CONF_OUT_OF_DIALOG]",
    where: "TAS route[CONF_OUT_OF_DIALOG]",
  },
  {
    id: "log.tas.feature-code-spoken",
    kind: "log",
    scope: script,
    match:
      /^MMTel: feature code (?<svc>\S+) for (?<who>\S+): (?<code>\d{3}) (?<reason>.*), spoken by the focus$/,
    title: "TAS: a dialled feature code, confirmed by voice",
    text: '{who} dialled a {svc} change code. easyims-mmtel made the change (or refused it: {code} "{reason}") and, with spoken confirmations on, chose what the caller hears. The call goes to the conference focus\'s announce extension, which answers, plays it (the change and the forwarding number, or the reason for a refusal) and hangs up.',
    source: "ADR-0029 Q5; " + CFG + " route[ANNOUNCE]",
    where: "TAS route[MMTEL], route[ANNOUNCE]",
  },
  {
    id: "log.tas.feature-code",
    kind: "log",
    scope: script,
    match:
      /^MMTel: feature code (?<svc>\S+) for (?<who>\S+): (?<code>\d{3}) (?<reason>.*)$/,
    title: "TAS: a dialled feature code",
    text: '{who} dialled a {svc} change code (such as *72 and a number, or *78). easyims-mmtel made the change, recorded in the subscriber\'s history as a dialled code, or refused it; the call ends with {code} "{reason}". A 484 means the number after the code was missing or malformed, a 403 that the service is not provided or the target is not allowed.',
    source: "ADR-0029 Q5; " + CFG + " route[MMTEL]",
    where: "TAS route[MMTEL]",
  },
  {
    id: "log.tas.per-call-code",
    kind: "log",
    scope: script,
    match:
      /^MMTel: per-call code \((?<svc>[^)]*)\) for (?<who>\S+): calling (?<ruri>\S+)/,
    title: "TAS: hide or show the number on one call",
    text: "{who} dialled a per-call code (*67 hides the number, *82 shows it) before the number. The TAS takes the code off and the call goes on to {ruri} with the Privacy header set accordingly.",
    source: "TS 24.607 §4.5.2.4; ADR-0029 Q5; " + CFG + " route[MMTEL]",
    where: "TAS route[MMTEL]",
  },
  {
    id: "log.tas.vm-deposit",
    kind: "log",
    scope: script,
    match:
      /^MMTel: voicemail deposit \((?<why>busy|unavail)\) in mailbox (?<box>\d+)/,
    title: "TAS: a call goes to voicemail",
    text: "The call goes straight to the voicemail instance to leave a message in mailbox {box}, with the {why} greeting (busy: busy, declined or Do Not Disturb; unavail: no answer, not reachable or not registered). The mailbox comes from easyims-mmtel's decision for the called subscriber, never from the caller.",
    source: "ADR-0033; " + CFG + " route[VOICEMAIL]",
    where: "TAS route[VOICEMAIL], from route[MMTEL] or failure_route[MMTEL_FAILURE]",
  },
  {
    id: "log.tas.vm-access",
    kind: "log",
    scope: script,
    match: /^MMTel: voicemail \((?<mode>main|login)\) for (?<who>\S+)/,
    title: "TAS: a call to the voicemail number",
    text: "{who} called the voicemail number (or their own number). main: from the subscriber's own phone, the mailbox opens without a PIN; login: the caller types a mailbox number and PIN, which easyims-mmtel checks.",
    source: "ADR-0033; " + CFG + " route[VOICEMAIL]",
    where: "TAS route[VOICEMAIL]",
  },
  {
    id: "log.tas.replaces",
    kind: "log",
    scope: script,
    match: /^MMTel: INVITE replaces call (?<replaces>.+?); no services applied/,
    title: "TAS: a call takes over another",
    text: "The INVITE carries Replaces ({replaces}): it takes over a call that is already set up, after a transfer or when the conference focus adds someone. The called party's forwarding, barring and Do Not Disturb do not apply to it.",
    source: "RFC 3891; TS 24.605 §4.5.2.1.2; " + CFG + " route[MMTEL]",
    where: "TAS route[MMTEL]",
  },
];

export const mmtelEntries: Entry[] = [
  ...logs,
  ...headers,
  ...params,
  ...uriParams,
  ...featureTags,
];
