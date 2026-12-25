// Pure helpers for the DNS page (EasyDNS Servers, Records, Lookup, Handover,
// EasyIMS BIND): what every check, state, step and code the backend emits
// means, in words. No React, so `npm test` runs them with node --test. The
// Go test internal/easydns TestUIExplainsEveryCode fails when a code the
// backend emits has no words here.

export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

/* ------------------------------------------------------------ tabs */

export type DNSTab = "servers" | "records" | "lookup" | "handover" | "bind";

export const DNS_TAB_LABELS: Record<DNSTab, string> = {
  servers: "EasyDNS Servers",
  records: "Records",
  lookup: "Lookup",
  handover: "Handover",
  bind: "EasyIMS BIND (Local)",
};

/** dnsTabs lists the tabs: BIND keeps running in every mode (as a forward-only cache once EasyDNS is in charge), so its tab always shows. */
export function dnsTabs(_mode: string): DNSTab[] {
  return ["servers", "records", "lookup", "handover", "bind"];
}

/** validateDNSSearch keeps a known tab from the address (?tab=). */
export function validateDNSSearch(s: Record<string, unknown>): { tab?: DNSTab } {
  const known = Object.keys(DNS_TAB_LABELS);
  return typeof s.tab === "string" && known.includes(s.tab) ? { tab: s.tab as DNSTab } : {};
}

/* ------------------------------------------------------------ modes */

export const MODE_WORDS: Record<string, { label: string; text: string }> = {
  local: {
    label: "Local",
    text: "EasyIMS answers its own names: a BIND on this host serves the IMS and EPC zones (or /etc/hosts holds them).",
  },
  easydns: {
    label: "EasyDNS",
    text: "Handed over: the EasyDNS pair the core owns serves the IMS and EPC zones, and this host's BIND keeps running as a forward-only cache that sends the zones to ns1 and ns2.",
  },
};

export function modeLabel(mode: string): string {
  return MODE_WORDS[mode]?.label ?? mode;
}

/** bannerShown: EasyDNS is linked and EasyIMS is still local. */
export function bannerShown(s: { easydns_linked?: boolean; mode?: string } | undefined): boolean {
  return !!s && !!s.easydns_linked && s.mode === "local";
}

export const BANNER_TEXT = "EasyDNS is linked: hand over to retire this";

/* ------------------------------------------------------------ checks */

export type Explain = { title: string; means: string; fix: string };

/** CHECK_WORDS explains every check the handover runs (internal/easydns). */
export const CHECK_WORDS: Record<string, Explain> = {
  link: {
    title: "Core link",
    means: "EasyIMS is paired with the core and its manifest can be read.",
    fix: "Pair EasyIMS with the core on the Packet Core page.",
  },
  easydns_owned: {
    title: "EasyDNS owned by the core",
    means: "The core's manifest says it owns an EasyDNS pair and lists its name servers.",
    fix: "Adopt an EasyDNS on the core's DNS page; then EasyIMS can hand over to it.",
  },
  core_mode: {
    title: "Core on EasyDNS",
    means: "The core's own DNS is already on EasyDNS (its BIND stopped). The core stays EasyDNS's single owner, so it goes first.",
    fix: "Hand the core's DNS over to EasyDNS on the core's DNS page first.",
  },
  pushed: {
    title: "Records stored on the core",
    means: "The core holds exactly the zone records EasyIMS would publish now.",
    fix: "Open the Records tab and press Publish Now; read the error there if it fails.",
  },
  ims_zones: {
    title: "Core publishes the IMS zones",
    means: "The core has put the zones EasyIMS pushed into EasyDNS (the manifest's ims_zones is true).",
    fix: "It follows the core's handover and a stored push; wait a heartbeat, then check again.",
  },
  core_lookup: {
    title: "Core's lookup of EasyIMS's names",
    means: "Asked through the core, the name server answers a name of EasyIMS (the P-CSCF) with EasyIMS's address, authoritatively.",
    fix: "The name server does not hold EasyIMS's data yet: check the core's DNS page and the Records tab.",
  },
  direct_lookup: {
    title: "Direct lookup from this host",
    means: "This host asked the name server itself on UDP port 53 and got EasyIMS's address. After the handover its resolver asks that way, so a firewall or a route in between would break every name.",
    fix: "Allow UDP 53 from this host to the name server's address and check the route.",
  },
  deployed: {
    title: "IMS core deployed",
    means: "The IMS core is deployed, so there are zones to hand over.",
    fix: "Deploy the IMS core in IMS Setup first.",
  },
  resolve: {
    title: "Names resolve through EasyDNS",
    means: "After the switch every IMS name resolved through this host's resolver to the address EasyIMS defines.",
    fix: "A failure here rolls the handover back by itself; read the job's step for the names that failed.",
  },
  local_bind: {
    title: "Local BIND answers",
    means: "After a rollback or a revert the local BIND answers EasyIMS's names again, from its own zones.",
    fix: "Open the EasyIMS BIND tab and the DNS component's logs.",
  },
};

export function checkWords(id: string): Explain {
  return (
    CHECK_WORDS[id] ?? { title: id, means: "A check this page has no words for yet.", fix: "" }
  );
}

export function checkTone(ok: boolean): Tone {
  return ok ? "ok" : "err";
}

/** checksSummary says in a line whether the handover can go ahead. */
export function checksSummary(checks: { ok: boolean }[]): { tone: Tone; text: string } {
  const bad = checks.filter((c) => !c.ok).length;
  if (checks.length === 0) return { tone: "neutral", text: "Nothing checked yet." };
  if (bad === 0) return { tone: "ok", text: `All ${checks.length} checks hold.` };
  return { tone: "err", text: `${bad} of ${checks.length} checks do not hold.` };
}

/* ------------------------------------------------------------ changes */

export const CHANGE_WORDS: Record<string, string> = {
  resolver:
    "The resolver drop-in (systemd-resolved) is rewritten: the IMS and EPC zones still go to the local BIND on 127.0.0.1, which now forwards them to the EasyDNS name servers instead of answering them itself. Everything else resolves as before.",
  hosts:
    "Names that only exist on this host (loopback addresses such as the media control name) cannot be served by EasyDNS: they are written to the managed block of /etc/hosts.",
  bind: "BIND (named) keeps running, enabled, as a forward-only cache that listens on 127.0.0.1 only, has no zones and forwards every query to the EasyDNS name servers. Its old zone files stay on disk, so the handover can be undone.",
  ha: "On a high-availability pair the standby renders the same files from the replicated settings, and BIND stays in the set of services the pair manages, exactly as before: both nodes run the same cache.",
  publish: "The core is told EasyIMS now uses EasyDNS, with the zone records it holds.",
  revert:
    "Back to local: BIND gets its zones again and answers for them itself (it never stopped), the resolver keeps asking it on 127.0.0.1, and the loopback names leave /etc/hosts.",
};

export function changeWords(id: string): string {
  return CHANGE_WORDS[id] ?? "";
}

/* ------------------------------------------------------------ phases */

export const PHASE_WORDS: Record<string, { label: string; tone: Tone; text: string }> = {
  idle: { label: "Not Run", tone: "neutral", text: "No handover has been run on this host." },
  running: { label: "Running", tone: "info", text: "A deployment job is switching the DNS: its steps show the progress." },
  done: { label: "Done", tone: "ok", text: "The last handover finished and every check held." },
  failed: {
    label: "Failed",
    tone: "err",
    text: "The last attempt failed. The deployment restores the previous files and services by itself.",
  },
  rolled_back: {
    label: "Rolled Back",
    tone: "warn",
    text: "A check failed after something had changed: everything was put back in reverse order and the previous DNS was asked again.",
  },
};

export const ACTION_WORDS: Record<string, string> = {
  handover: "Handover to EasyDNS",
  revert: "Back to the local BIND",
};

export function phaseWords(phase: string) {
  return PHASE_WORDS[phase] ?? { label: phase, tone: "neutral" as Tone, text: "" };
}

/** STEP_WORDS explains the steps the handover adds to the deployment job. */
export const STEP_WORDS: Record<string, string> = {
  "Check that EasyDNS answers EasyIMS's names":
    "Publishes what changed, then runs every check of the Handover tab. One failed check stops the job before anything is changed.",
  "Record the DNS mode in the saved settings":
    "Sets the DNS mode in the saved IMS settings, so every later deployment (and the standby) renders it. A rollback puts the old mode back.",
  "Check that this host's names resolve through EasyDNS":
    "After the files and services changed, resolves every IMS name through this host's resolver (the local BIND cache, which forwards to EasyDNS) and compares the address with the one EasyIMS defines (about ten seconds of retries per name). A failure rolls everything back.",
  "Check that the local BIND answers":
    "Resolves every IMS name through the local BIND on 127.0.0.1 after the revert gave it its zones back.",
  "Tell the core which DNS EasyIMS uses now":
    "Pushes the zone records with the new mode; the core must store them.",
};

export function stepWords(name: string): string {
  return STEP_WORDS[name] ?? "";
}

/* ------------------------------------------------------------ push */

export type PushLike = {
  stored: boolean;
  published: boolean;
  error?: string;
  error_code?: string;
  refused_zones?: string[];
  at?: string;
  hash: string;
};

/** refusedZonesText says the primary was published and which extra zones were left out. */
export function refusedZonesText(zones: string[]): string {
  return `The primary domain's zones were published. The core refused ${zones.length === 1 ? "this zone" : "these zones"} of an additional home domain, so EasyIMS left ${zones.length === 1 ? "it" : "them"} out: ${zones.join(", ")}. To publish ${zones.length === 1 ? "it" : "them"}, add the PLMN under Additional PLMNs with IMS on in the core, then deploy. EasyIMS offers ${zones.length === 1 ? "it" : "them"} again within 10 minutes.`;
}

/** pushView says where the publication stands, with a tone. */
export function pushView(p: PushLike, upToDate: boolean, coreEasyDNS: boolean): { tone: Tone; label: string; text: string } {
  if (!coreEasyDNS) {
    return {
      tone: "neutral",
      label: "Not Sent",
      text: "The core owns no EasyDNS, so there is nothing to publish to. The records below are what EasyIMS would send.",
    };
  }
  if (p.error) {
    return { tone: "err", label: "Failed", text: p.error };
  }
  if (p.stored && p.refused_zones?.length) {
    return {
      tone: "warn",
      label: "Partly Published",
      text: refusedZonesText(p.refused_zones),
    };
  }
  if (!p.stored) {
    return { tone: "warn", label: "Not Stored", text: "The core has not stored a publication yet; EasyIMS sends one after the next heartbeat." };
  }
  if (!upToDate) {
    return { tone: "warn", label: "Out Of Date", text: "The core holds an older publication than the records now in force; the next push (within a minute) brings it up to date." };
  }
  if (p.published) {
    return { tone: "ok", label: "Published", text: "The core stored the records and serves them through EasyDNS." };
  }
  return { tone: "info", label: "Stored", text: "The core stored the records but does not serve them through EasyDNS yet: it does once its own DNS is on EasyDNS." };
}

/** ERROR_WORDS explains the codes the core answers a push or a lookup with. */
export const ERROR_WORDS: Record<string, string> = {
  "link.dns_zone_foreign":
    "A zone is not at or below ims.<parent> of a PLMN the core serves with IMS. EasyIMS's domain must sit under mnc<MNC>.mcc<MCC>.3gppnetwork.org (or .pub.3gppnetwork.org) of the core's PLMN, and each additional home domain is the IMS domain of one of the core's Additional PLMNs with IMS on: on the core, add the PLMN under Core setup → Identity → Additional PLMNs and turn IMS on for the PLMN. EasyIMS then publishes again without the refused additional zones (the status lists them); a refused zone of the primary domain still fails the whole publication.",
  "easydns.not_adopted": "The core owns no EasyDNS, so there is nothing to ask or publish to.",
  "link.scope_missing": "The link was not granted the DNS scope: pair EasyIMS again with a new pairing link.",
  "link.token_revoked": "The core revoked the link: pair EasyIMS again.",
  rate_limited: "The core limits lookups: wait the number of seconds it asks for, then try again.",
  no_route: "The core could not be reached.",
};

export function errorWords(code: string | undefined): string {
  return code ? (ERROR_WORDS[code] ?? "") : "";
}

/* ------------------------------------------------------------ records */

/** TYPE_WORDS says what each record type is for in EasyIMS's zones. */
export const TYPE_WORDS: Record<string, string> = {
  A: "An IPv4 address of a name (a function's address).",
  AAAA: "An IPv6 address of a name.",
  CNAME: "An alias to another name.",
  NS: "A name server of a zone (EasyDNS owns these).",
  SRV: "Where a service runs: priority, weight, port and the host name (SIP, Diameter).",
  NAPTR: "How SIP finds the service for a domain (RFC 3263): it points at the SRV names.",
  TXT: "A text record.",
};

export function typeWords(t: string): string {
  return TYPE_WORDS[t] ?? "";
}

/* ------------------------------------------------------------ lookup */

export const LOOKUP_TYPES = ["A", "AAAA", "SRV", "NAPTR", "NS", "CNAME", "TXT", "SOA", "PTR"] as const;

export const SERVER_WORDS: Record<string, string> = {
  ns1: "The first name server, on node A of the EasyDNS pair.",
  ns2: "The second name server, on node B of the EasyDNS pair.",
  auth: "The floating authoritative address: whichever node is active answers.",
  recursive: "The floating recursive address: it resolves anything, not only the zones EasyDNS holds.",
};

export const STATUS_WORDS: Record<string, { tone: Tone; text: string }> = {
  NOERROR: { tone: "ok", text: "The server answered without error (the answer can still be empty: the name exists but not with that type)." },
  NXDOMAIN: { tone: "err", text: "The name does not exist in a zone the server holds." },
  SERVFAIL: { tone: "err", text: "The server could not answer (a broken zone, or a recursion failure)." },
  REFUSED: { tone: "err", text: "The server refuses the question: it does not serve that zone to this asker, or recursion is off." },
  FORMERR: { tone: "err", text: "The question was malformed." },
  NOTIMP: { tone: "err", text: "The server does not support that kind of question." },
};

export function statusWords(s: string): { tone: Tone; text: string } {
  return STATUS_WORDS[s] ?? { tone: "neutral", text: "" };
}

export const FLAG_WORDS: Record<string, string> = {
  qr: "A response, not a question.",
  aa: "Authoritative answer: the server holds the zone itself.",
  tc: "Truncated: the answer did not fit; ask again over TCP.",
  rd: "Recursion was requested.",
  ra: "The server offers recursion.",
  ad: "Authenticated data (DNSSEC validated).",
  cd: "Checking disabled (DNSSEC).",
};

export function flagWords(f: string): string {
  return FLAG_WORDS[f] ?? "";
}

/** validLookup returns why a lookup form cannot be sent yet ("" when it can). */
export function validLookup(name: string, type: string): string {
  const n = name.trim().replace(/\.$/, "");
  if (!n) return "Enter a name.";
  if (n.length > 253) return "A name is at most 253 characters.";
  if (!/^[A-Za-z0-9_*]([A-Za-z0-9_.*-]*[A-Za-z0-9_*])?$/.test(n)) return "A name uses letters, digits, dots, hyphens and underscores.";
  if (n.split(".").some((l) => l.length > 63)) return "A label (between dots) is at most 63 characters.";
  if (!(LOOKUP_TYPES as readonly string[]).includes(type)) return "Pick a record type.";
  return "";
}

/* ------------------------------------------------------------ nodes */

/** roleTone: active green, standby blue, anything wrong red. */
export function roleTone(role: string): Tone {
  switch (role) {
    case "active":
    case "single":
      return "ok";
    case "standby":
      return "info";
    case "promoting":
    case "demoting":
      return "warn";
    case "fault":
      return "err";
    default:
      return "neutral";
  }
}

export function nodeName(id: string): string {
  return id === "a" ? "Node A" : id === "b" ? "Node B" : `Node ${id.toUpperCase()}`;
}

/** floatingWords says what a floating address of the pair is. */
export const PURPOSE_WORDS: Record<string, string> = {
  "dns-auth": "The floating authoritative address: the active node answers the zones.",
  "dns-recursive": "The floating recursive address: the active node resolves anything.",
};

export function purposeWords(p: string): string {
  return PURPOSE_WORDS[p] ?? "";
}
