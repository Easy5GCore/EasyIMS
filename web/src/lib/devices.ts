// The device behind a subscriber (vendor, model, OS), read by the server from
// the User-Agent of the phone's REGISTER and kept after the phone leaves.
// No React here: `node --test` runs the tests.

export interface DeviceInfo {
  identity: string;
  user_agent: string;
  label: string;
  vendor?: string;
  model?: string;
  os?: string;
  /** Vendor and model without the OS (what every phone of this model is called). */
  device?: string;
  /** The IMEI TAC (8 digits) from the REGISTER's +sip.instance, when sent. */
  imei_tac?: string;
  recognised: boolean;
  last_seen: string;
  registered: boolean;
  /** On the call records page: the record numbers the device was matched for. */
  numbers?: string[];
}

/**
 * identityOf reduces what a table shows (an IMSI, an MSISDN with or without
 * "+", a SIP or tel URI, "sip:+1555…@ims…;user=phone") to the identity the
 * server keys devices by: the user part without a leading "+".
 */
export function identityOf(v: string | null | undefined): string {
  let u = (v ?? "").trim();
  const lt = u.indexOf("<");
  if (lt >= 0) u = u.slice(lt + 1).replace(/>.*$/, "");
  u = u.replace(/^(sips?|tel):/i, "");
  const cut = u.search(/[@;?]/);
  if (cut >= 0) u = u.slice(0, cut);
  return u.replace(/^\+/, "");
}

/** deviceIndex keys the devices by identity. */
export function deviceIndex(list: readonly DeviceInfo[]): Map<string, DeviceInfo> {
  const m = new Map<string, DeviceInfo>();
  for (const d of list) m.set(d.identity, d);
  // A device stored under an IMSI is also found by the numbers it was matched for.
  for (const d of list) {
    for (const n of d.numbers ?? []) {
      const have = m.get(n);
      if (!have || d.last_seen > have.last_seen) m.set(n, d);
    }
  }
  return m;
}

/**
 * findDevice is the device of the first of the identities that has one
 * (a subscriber has an IMSI and one or more MSISDNs; the phone registered
 * as any of them). The newest wins when several match.
 */
export function findDevice(
  idx: ReadonlyMap<string, DeviceInfo>,
  ...ids: (string | null | undefined)[]
): DeviceInfo | undefined {
  let best: DeviceInfo | undefined;
  for (const id of ids) {
    const d = idx.get(identityOf(id));
    if (d && (!best || d.last_seen > best.last_seen)) best = d;
  }
  return best;
}

/** The hover text: the raw User-Agent, and when it was last seen. */
export function deviceTitle(d: DeviceInfo, when: string): string {
  return `User-Agent: ${d.user_agent}\n${d.registered ? "Registered now" : `Last seen ${when}`}`;
}
