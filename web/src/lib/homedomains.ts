// Additional home domains (IMS setup → Network identity): the derivation
// and checks the server makes (internal/ims/homedomains.go), for the card's
// placeholders and inline messages. The server's Validate is the authority.

export const MAX_EXTRA_HOME_DOMAINS = 3;

export interface ExtraDomainInput {
  mcc: string;
  mnc: string;
  domain?: string;
}

export interface HomeDomainView {
  /** The domain in force: the override, else the TS 23.003 default ("" until the PLMN is valid). */
  domain: string;
  /** ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org, the placeholder of the override. */
  derived: string;
  epcRealm: string;
  pubZone: string;
  imsiPrefix: string;
}

const pad3 = (mnc: string) => (mnc.length === 2 ? "0" + mnc : mnc);

export const validMCC = (mcc: string) => /^\d{3}$/.test(mcc);
export const validMNC = (mnc: string) => /^\d{2,3}$/.test(mnc);

const fqdnRe = /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$/;

/** homeDomain derives a home domain's names from its PLMN, as the server does. */
export function homeDomain(e: ExtraDomainInput): HomeDomainView {
  const mcc = e.mcc.trim();
  const mnc = e.mnc.trim();
  const override = (e.domain ?? "").trim().toLowerCase().replace(/\.$/, "");
  const ok = validMCC(mcc) && validMNC(mnc);
  const derived = ok ? `ims.mnc${pad3(mnc)}.mcc${mcc}.3gppnetwork.org` : "";
  return {
    domain: override || derived,
    derived,
    epcRealm: ok ? `epc.mnc${pad3(mnc)}.mcc${mcc}.3gppnetwork.org` : "",
    pubZone: ok ? `ims.mnc${pad3(mnc)}.mcc${mcc}.pub.3gppnetwork.org` : "",
    imsiPrefix: mcc + mnc,
  };
}

export interface PrimaryIdentity {
  mcc: string;
  mnc: string;
  /** The IMS domain in force, the EPC realm and the 5GC domain. */
  domain: string;
  epcRealm: string;
  domain5GC: string;
}

/**
 * homeDomainProblems lists, per additional home domain, what the server
 * would refuse: the PLMN's digits, a PLMN or domain used twice, a domain
 * inside another, and two PLMNs whose IMSIs can't be told apart.
 */
export function homeDomainProblems(primary: PrimaryIdentity, extras: ExtraDomainInput[]): string[][] {
  const out: string[][] = extras.map(() => []);
  const plmns = new Map<string, string>([[`${primary.mcc}-${primary.mnc}`, "the primary PLMN"]]);
  const domains = new Map<string, string>([
    [primary.domain, "the IMS domain"],
    [primary.epcRealm, "the EPC realm"],
    [primary.domain5GC, "the 5GC domain"],
  ]);
  const all = [
    { n: 0, prefix: primary.mcc + primary.mnc, plmn: `${primary.mcc}-${primary.mnc}`, domain: primary.domain },
    ...extras.map((e, i) => ({ n: i + 1, prefix: e.mcc.trim() + e.mnc.trim(), plmn: `${e.mcc.trim()}-${e.mnc.trim()}`, domain: homeDomain(e).domain })),
  ];
  extras.forEach((e, i) => {
    const bad = (m: string) => out[i].push(m);
    const mcc = e.mcc.trim();
    const mnc = e.mnc.trim();
    if (!validMCC(mcc)) return bad("The MCC must be 3 digits.");
    if (!validMNC(mnc)) return bad("The MNC must be 2 or 3 digits.");
    const id = `${mcc}-${mnc}`;
    const plmnUser = plmns.get(id);
    if (plmnUser) return bad(`PLMN ${id} is already ${plmnUser}.`);
    plmns.set(id, `additional home domain ${i + 1}`);
    const h = homeDomain(e);
    if (!fqdnRe.test(h.domain)) return bad(`"${h.domain}" is not a valid domain name.`);
    const domainUser = domains.get(h.domain);
    if (domainUser) return bad(`${h.domain} is already ${domainUser}.`);
    domains.set(h.domain, `additional home domain ${i + 1}`);
    for (const o of all) {
      if (o.n === i + 1 || !o.domain) continue;
      if (h.domain.endsWith("." + o.domain) || o.domain.endsWith("." + h.domain)) {
        bad(`${h.domain} and ${o.domain} are inside one another; home domains must be separate zones.`);
      }
      if (o.n < i + 1 && o.prefix && (h.imsiPrefix.startsWith(o.prefix) || o.prefix.startsWith(h.imsiPrefix))) {
        const longer = h.imsiPrefix.length >= o.prefix.length ? h.imsiPrefix : o.prefix;
        bad(`PLMN ${id} and PLMN ${o.plmn} overlap: an IMSI starting ${longer} could belong to either.`);
      }
    }
  });
  return out;
}
