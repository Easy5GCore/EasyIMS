// Explanations built from the flow itself: a participant column, a whole
// message (its method or status from the knowledge base plus the hop), and
// a path hop.
import type { Explanation } from "@/lib/explain/types";
import { explain, explainStatus, explainResult } from "@/lib/explain/engine";
import { adhoc } from "@/lib/explain/tokenize";
import { hopPhrase, legPhrase, type Roles } from "@/lib/explain/roles";
import { messageLook } from "@/lib/explain/colors";
import { accessLabel, isAccess, serviceLabel } from "@/lib/access";

const roleText: Record<string, string> = {
  UE: "A user's device (phone or test UE). It registers through the P-CSCF over IPsec and sends and receives calls and messages.",
  "P-CSCF":
    "Proxy-CSCF: the UE's first and last IMS hop. It protects signalling with IPsec, keeps a registration cache, anchors media (rtpengine) and requests QoS from the PCRF (Rx) or PCF (N5).",
  "I-CSCF":
    "Interrogating-CSCF: the home network's entry point. It asks the HSS which S-CSCF serves a user (UAR for REGISTER, LIR for calls) and forwards there.",
  "S-CSCF":
    "Serving-CSCF: registrar and session controller. It authenticates the UE (AKA, MAR), registers it with the HSS (SAR), applies the service profile's iFCs and routes calls.",
  HSS: "Home Subscriber Server (pyHSS): subscriber identities, authentication vectors and service profiles, reached over Diameter Cx and Sh.",
  PCRF: "Policy and Charging Rules Function: authorises QoS for the IMS sessions over Rx.",
  PCF: "Policy Control Function of the 5G core, reached over N5 (HTTP/2) through the SCP: the address shown is the SCP's, where the P-CSCF sends its requests and where a PCF behind the SCP's host (NATed, as Open5GS in containers is) sends its notifications from. The P-CSCF asks it for the call's media QoS and, while a 5G UE is registered, keeps an application session for its IMS signalling. The arrows are the P-CSCF's own account of each request and answer, not captured packets.",
  "AS/TAS":
    "Telephony application server: the EasyIMS MMTel TAS (kamailio-tas with easyims-mmtel). The S-CSCF's iFCs send it registrations and calls; it applies supplementary services (forwarding, barring, caller ID, Do Not Disturb) and returns the request to the S-CSCF.",
  SMSC: "SMS centre for SMS over IP.",
  OCS: "Online charging system (Ro).",
};

function ueTitle(r: Roles, i: number) {
  const d = r.parts[i]?.direction;
  return r.ueText(i) + (d ? ` · ${d}` : "");
}

export function participantEx(r: Roles, i: number): Explanation {
  const p = r.parts[i];
  const name = r.nameOf(i);
  const facts = p.addrs.map((a) => ({
    label: "Seen at",
    value: `${a}${r.who(a)?.text && r.who(a)?.text !== name ? ` (${r.who(a)?.text})` : ""}`,
  }));
  const ue = p.role === "UE";
  const s = p.subscriber;
  if (s) {
    if (s.msisdn) facts.unshift({ label: "MSISDN", value: `+${s.msisdn}` });
    if (s.imsi) facts.unshift({ label: "IMSI", value: s.imsi });
    if (s.impu) facts.push({ label: "IMPU", value: s.impu });
  }
  const acc = (p.access ?? []).filter(isAccess);
  const earlier = p.access_from === "earlier";
  if (ue && acc.length)
    facts.unshift({
      label: "Access",
      value:
        acc.map((a) => `${serviceLabel[a]} (${accessLabel[a]})`).join(", ") +
        (earlier ? ", said earlier (its REGISTER)" : ", said in this dialog"),
    });
  if (p.direction)
    facts.unshift({
      label: "Side",
      value:
        p.direction === "MO"
          ? "MO: originated this call or SMS"
          : "MT: the call or SMS was delivered to it",
    });
  const who = ue
    ? s?.known
      ? ` It is subscriber ${s.msisdn ? `+${s.msisdn}` : s.imsi}${s.imsi && s.msisdn ? ` (IMSI ${s.imsi})` : ""}, found in the HSS from the identities in this dialog.`
      : s
        ? " The HSS has no subscriber with the identities this dialog uses; what is shown comes from the messages."
        : " This dialog doesn't say which subscriber it is."
    : "";
  const accName = acc.map((a) => serviceLabel[a]).join(" and ");
  const accessText =
    ue && acc.length
      ? earlier
        ? ` It is on ${accName}: it sent no P-Access-Network-Info in this dialog, so this is what it said before, normally in its REGISTER (drawn with a dashed outline).`
        : ` It is on ${accName}, as the P-Access-Network-Info of this dialog says.`
      : "";
  return adhoc(
    "log-field",
    ue ? ueTitle(r, i) : name + (p.direction ? ` (${p.direction})` : ""),
    (roleText[p.role] ?? "A peer the trace could not map to an IMS function.") +
      (ue
        ? ` ${name} is numbered by order of appearance in this trace, so UE1 is the side that started the dialog.`
        : "") +
      who +
      accessText,
    p.addrs.join(", "),
    facts,
  );
}

interface MsgLike {
  proto: string;
  method: string;
  is_request: boolean;
  status: number;
  label: string;
  src: string;
  dst: string;
  transport: string;
  node?: string;
  source?: string;
}

/** The message-level explanation shown at the top of the panel. */
export function messageEx(
  r: Roles,
  m: MsgLike,
  reason = "",
  diameter?: { code: number; experimental: boolean },
): Explanation {
  let base: Explanation;
  if (m.proto === "diameter") {
    base = explain("diameter-command", m.method);
    if (!m.is_request && diameter?.code) {
      const res = explainResult(diameter.code, diameter.experimental);
      if (res.known)
        base = {
          ...base,
          title: `${base.title}: ${res.title}`,
          text: `${base.text} ${res.text}`,
          severity: res.severity,
          action: res.action ?? base.action,
          source: [base.source, res.source].filter(Boolean).join("; "),
        };
    }
  } else if (m.proto === "n5") base = n5Ex(m.is_request, m.label, m.status);
  else if (m.is_request) base = explain("sip-method", m.method);
  else base = explainStatus(m.status, reason || m.label.replace(/^\d+\s*/, ""));
  const a = r.who(m.src, m.proto);
  const b = r.who(m.dst, m.proto);
  const leg =
    m.proto === "sip" && a && b
      ? legPhrase(a.role, b.role, m.method, m.is_request)
      : undefined;
  const facts: Explanation["facts"] = [
    { label: "From", value: a?.text ?? m.src },
    { label: "To", value: b?.text ?? m.dst },
  ];
  if (m.transport)
    facts.push({ label: "Transport", value: m.transport.toUpperCase() });
  // Only the UE <-> P-CSCF leg runs over the IPsec security associations;
  // the P-CSCF also sends to the I-CSCF/S-CSCF from those sockets, unprotected.
  const ueLeg = a?.role === "UE" || b?.role === "UE";
  if (ueLeg && (a?.protectedPort || b?.protectedPort))
    facts.push({
      label: "IPsec",
      value: `Protected: sent over the UE's security association (P-CSCF ${a?.protectedPort ?? b?.protectedPort} port)`,
    });
  else if (
    ueLeg &&
    m.proto === "sip" &&
    [a, b].some((w) => w?.role === "P-CSCF" && w.text.includes("unprotected"))
  )
    facts.push({
      label: "IPsec",
      value:
        "Not protected: the P-CSCF's plain port (initial REGISTER, or IPsec off)",
    });
  if (m.source)
    facts.push({
      label: "Seen by",
      value: `${m.source}${m.node ? ` on ${m.node}` : ""}`,
    });
  const look = messageLook(m);
  return {
    ...base,
    severity: base.known ? base.severity : look.severity,
    text: [base.text, hopPhrase(r, m), leg].filter(Boolean).join(" "),
    facts: [...base.facts, ...facts],
  };
}

/** An N5 request ("POST app-sessions/3/delete", as the ladder labels it)
 *  or answer, from the N5 KB. */
function n5Ex(request: boolean, label: string, status: number): Explanation {
  if (!request) return explain("n5", `status ${status}`);
  const [verb, rest = ""] = label.split(" ");
  // The PCF's notifications go to the P-CSCF's notifUri, not the API root.
  if (rest === "terminate" || rest === "notify")
    return explain("n5", `${verb} /${rest}`);
  return explain("n5", `${verb} /npcf-policyauthorization/v1/${rest}`);
}

/** A hop of the analysis path ("UE 10.62.0.244 → P-CSCF: 401 …"). */
export function hopEx(h: {
  from: string;
  to: string;
  label: string;
  proto: string;
  status: number;
}): Explanation {
  let e: Explanation;
  if (h.proto === "diameter") {
    const [cmd] = h.label.split(" ");
    e = explain("diameter-command", cmd);
  } else if (h.proto === "n5") e = n5Ex(!h.status, h.label, h.status);
  else if (h.status)
    e = explainStatus(h.status, h.label.replace(/^\d+\s*/, ""));
  else e = explain("sip-method", h.label.split(" ")[0]);
  return {
    ...e,
    facts: [
      ...e.facts,
      { label: "From", value: h.from },
      { label: "To", value: h.to },
    ],
  };
}
