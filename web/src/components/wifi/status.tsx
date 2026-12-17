import { Link } from "@tanstack/react-router";
import { type Schemas } from "@/lib/api";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { Badge, Callout, Table, Td, Th } from "@/components/ui";
import { AccessBadge } from "@/components/AccessBadge";
import { DeviceLabel } from "@/components/DeviceLabel";
import { PeerCause } from "@/components/health/PeerCause";
import {
  AccessSourceText,
  LastCell,
  OutsidePools,
  When,
  type AccessState,
  type UEAccess,
} from "@/components/wifi/access";

// Wi-Fi calling status (ADR-0028), shared by the Wi-Fi Calling and Health
// pages: phones by access, the read-only ePDG check. The data comes from
// GET /ims/health (its wifi part).

export type WiFiHealth = Schemas["WiFiHealth"];
export type EPDGResult = Schemas["EPDGProbeResult"];
type IKEPing = Schemas["IKEPing"];
type Tone = "ok" | "warn" | "err";

const ikeResults: Record<
  IKEPing["result"],
  { label: string; tone: Tone; title: string }
> = {
  ok: {
    label: "accepted",
    tone: "ok",
    title: "The ePDG accepted encryption settings that phones commonly offer.",
  },
  no_proposal_chosen: {
    label: "no proposal accepted",
    tone: "err",
    title:
      "The ePDG answered NO_PROPOSAL_CHOSEN: it accepts none of the encryption settings phones commonly offer.",
  },
  invalid_ke_payload: {
    label: "wants another key group",
    tone: "warn",
    title:
      "The ePDG answered INVALID_KE_PAYLOAD: it wants a different Diffie-Hellman group for the key exchange.",
  },
  error_notify: {
    label: "answered with an error",
    tone: "err",
    title: "The ePDG answered with an IKEv2 error notification.",
  },
  no_answer: {
    label: "no answer",
    tone: "err",
    title: "Nothing came back on UDP port 500 in time.",
  },
  unreachable: {
    label: "port closed",
    tone: "err",
    title:
      "ICMP port unreachable: the ePDG's host is up, but nothing listens on UDP port 500. Is the ePDG running?",
  },
  no_route: {
    label: "no route",
    tone: "err",
    title: "This host has no route to that address, or a router said the network or host is unreachable.",
  },
  bad_reply: {
    label: "unreadable reply",
    tone: "err",
    title: "Something answered on UDP port 500, but not with a valid IKEv2 reply.",
  },
};

export const epdgStatus = {
  ok: { tone: "ok", label: "Reachable" },
  warn: { tone: "warn", label: "Partly reachable" },
  fail: { tone: "err", label: "Not reachable" },
} as const;

/** EPDGCheck shows the read-only ePDG check: the DNS answer and one
 * IKE_SA_INIT per address. */
export function EPDGCheck({ r }: { r: EPDGResult }) {
  const st = epdgStatus[r.status];
  return (
    <div className="space-y-3 px-4 py-4">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="text-[13px] font-semibold">ePDG check</h4>
        <Badge tone={st.tone}>{st.label}</Badge>
        <span className="mono text-[12.5px]">{r.target}</span>
        <span className="text-[12px] text-fg-muted">
          {r.from_plmn
            ? "the name phones build from the network's country and network codes (MCC, MNC)"
            : "the address set on the Wi-Fi Calling page"}{" "}
          · checked <span title={fmtTime(r.checked_at)}>{fmtRelative(r.checked_at)}</span>
        </span>
      </div>
      <Callout tone={st.tone}>{r.summary}</Callout>
      {r.diagnosis && <PeerCause d={r.diagnosis} className="px-1" />}
      {r.dns && <EPDGDNS dns={r.dns} />}
      {r.ike.length > 0 && (
        <div className="overflow-hidden rounded-md border border-line">
          <Table>
            <thead>
              <tr>
                <Th>Address</Th>
                <Th>IKE_SA_INIT</Th>
                <Th>Chosen proposal</Th>
                <Th title="Round-trip time">Round trip</Th>
                <Th title="NAT traversal (UDP port 4500), which phones behind home routers need">
                  NAT-T
                </Th>
                <Th>Detail</Th>
              </tr>
            </thead>
            <tbody>
              {r.ike.map((p) => {
                const res = ikeResults[p.result];
                const answered = !["no_answer", "unreachable", "no_route"].includes(p.result);
                return (
                  <tr key={p.address}>
                    <Td className="mono text-[12.5px]">{p.address}</Td>
                    <Td>
                      <Badge tone={res.tone} title={res.title}>
                        {res.label}
                      </Badge>
                    </Td>
                    <Td className="mono text-[12px]">
                      {p.chosen.length ? (
                        p.chosen.join(" · ")
                      ) : (
                        <span className="text-fg-subtle">—</span>
                      )}
                    </Td>
                    <Td className="text-[12.5px] tabular-nums">
                      {answered && p.rtt_ms >= 0 ? `${p.rtt_ms} ms` : "—"}
                    </Td>
                    <Td className="text-[12.5px] whitespace-nowrap">
                      {!answered ? (
                        <span className="text-fg-subtle">—</span>
                      ) : p.nat_t ? (
                        "supported"
                      ) : (
                        <span className="text-warn">not offered</span>
                      )}
                    </Td>
                    <Td className="text-[12.5px] text-fg-muted">
                      {p.detail || "—"}
                    </Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        </div>
      )}
      <p className="text-[12px] text-fg-subtle">
        Read-only: one DNS lookup and, per address, the first message of the
        IKEv2 (Internet Key Exchange) handshake a phone sends to open its
        tunnel, then abandoned. No tunnel is set up. The result is kept for a
        minute.
      </p>
    </div>
  );
}

/** EPDGDNS is the ePDG check's DNS lookup: the name, the resolver and the
 * answer. */
export function EPDGDNS({ dns }: { dns: NonNullable<EPDGResult["dns"]> }) {
  return (
    <dl className="grid grid-cols-[minmax(110px,max-content)_1fr] gap-x-6 gap-y-1.5 text-[13px]">
      <dt className="text-fg-muted">DNS lookup</dt>
      <dd className="min-w-0 break-words">
        <span className="mono">{dns.name}</span>
        <span className="text-fg-muted">
          {" "}
          through{" "}
          {dns.resolver ? (
            <span className="mono text-fg">{dns.resolver}</span>
          ) : (
            "this host's resolver"
          )}
        </span>
      </dd>
      <dt className="text-fg-muted">Answer</dt>
      <dd className="min-w-0 break-words">
        {dns.addresses.length > 0 ? (
          <span className="mono">{dns.addresses.join(", ")}</span>
        ) : (
          <span className="text-err">{dns.error || "no address"}</span>
        )}
      </dd>
    </dl>
  );
}

/** AccessCounts is the registered phones split by access: LTE, 5G NR and
 * Wi-Fi, as the P-CSCF knows it now (the phone's SIP or a newer packet core
 * report). */
export function AccessCounts({
  a,
  className,
}: {
  a: AccessState;
  className?: string;
}) {
  const counts = [
    { label: "LTE", n: a.lte, hint: "4G radio" },
    { label: "5G NR", n: a.nr, hint: "New Radio" },
    { label: "Wi-Fi", n: a.wifi, hint: "through the ePDG" },
  ];
  return (
    <div className={`grid grid-cols-3 divide-x divide-line ${className ?? ""}`}>
      {counts.map((c) => (
        <div key={c.label} className="px-4 py-3">
          <p className="label-caps">{c.label}</p>
          <p
            className={
              a.available
                ? "mt-1 text-[18px] font-semibold tabular-nums"
                : "mt-1 text-[18px] font-semibold text-fg-subtle"
            }
          >
            {a.available ? c.n.toLocaleString() : "—"}
          </p>
          <p className="text-[11.5px] text-fg-muted">{c.hint}</p>
        </div>
      ))}
    </div>
  );
}

/** AccessSources says how many phones' access the packet core reported
 * (Rx RAR, N5 notification) and how many are known from their SIP only. */
export function AccessSources({
  a,
  className,
}: {
  a: AccessState;
  className?: string;
}) {
  if (!a.available) return null;
  return (
    <p className={`px-4 py-2.5 text-[12px] text-fg-muted ${className ?? ""}`}>
      Access reported by the packet core:{" "}
      <span className="font-medium text-fg tabular-nums">
        {a.policy_reported.toLocaleString()}
      </span>{" "}
      · from the phones&apos; SIP only:{" "}
      <span className="font-medium text-fg tabular-nums">
        {a.sip_only.toLocaleString()}
      </span>
      .{" "}
      {a.policy_reported === 0 && a.sip_only > 0
        ? "The packet core sends no access reports (Open5GS never does): a phone's access is what its last request said, and a phone that leaves drops out when its registration ends (the PCRF's abort on Rx, the PCF's termination on N5, or expiry)."
        : "A packet core report newer than a phone's last request wins; a newer request wins over an older report."}
    </p>
  );
}

/** AccessTable lists registered phones with their access; for Wi-Fi the
 * access point and the last mobile cell the phone saw. With linkWiFi, Wi-Fi
 * badges lead to the Wi-Fi Calling page. */
export function AccessTable({
  ues,
  linkWiFi,
}: {
  ues: UEAccess[];
  linkWiFi?: boolean;
}) {
  return (
    <Table>
      <thead>
        <tr>
          <Th>Access</Th>
          <Th>Public identity</Th>
          <Th>Phone&apos;s IP</Th>
          <Th title="For Wi-Fi: the access point's hardware (MAC) address and the last mobile cell the phone saw">
            Access point (AP) / cell
          </Th>
          <Th title="Where the P-CSCF learnt the access (the phone's SIP, the PCRF on Rx or the PCF on N5) and when it was last confirmed">
            Access known from
          </Th>
          <Th>Last registered</Th>
        </tr>
      </thead>
      <tbody>
        {ues.map((u) => (
          <tr key={u.ue_ip + u.impu}>
            <Td>
              <AccessBadge access={u.access} linked={linkWiFi} />
            </Td>
            <Td className="max-w-80 text-[12.5px]">
              <div className="mono truncate" title={u.impu}>
                {u.impu}
              </div>
              <DeviceLabel ids={[u.impu]} className="block truncate" />
            </Td>
            <Td className="text-[12.5px]">
              <span className="mono">{u.ue_ip}</span> <OutsidePools u={u} />
            </Td>
            <Td className="text-[12.5px]">
              {u.access === "wifi" ? (
                <div className="space-y-0.5">
                  <div>
                    <span className="text-fg-muted">AP </span>
                    {u.ap_mac ? (
                      <span className="mono">{u.ap_mac}</span>
                    ) : (
                      <span className="text-fg-subtle">not reported</span>
                    )}
                  </div>
                  {u.last_cell && (
                    <div>
                      <span className="text-fg-muted">last cell </span>
                      <LastCell u={u} />
                    </div>
                  )}
                </div>
              ) : u.cell ? (
                <span>
                  <span className="text-fg-muted">cell </span>
                  <span className="mono">{u.cell}</span>
                </span>
              ) : (
                <span className="text-fg-subtle">—</span>
              )}
            </Td>
            <Td className="text-[12.5px] whitespace-nowrap">
              <AccessSourceText u={u} />
            </Td>
            <Td className="text-[12.5px] whitespace-nowrap">
              <When ts={u.updated_at} />
              <span className="text-fg-muted">
                {" "}
                · {u.transport.toUpperCase()}
              </span>
            </Td>
          </tr>
        ))}
      </tbody>
    </Table>
  );
}

/** PoolNote says which UE pools a Wi-Fi registration must come from. */
export function PoolNote({ pools }: { pools: string[] }) {
  return pools.length > 0 ? (
    <>
      A registration that says Wi-Fi is refused unless the phone&apos;s address
      is in a UE (phone) address pool:{" "}
      <span className="mono text-fg">{pools.join(", ")}</span>.
    </>
  ) : (
    <>
      No UE (phone) address pool is declared under{" "}
      <Link to="/network" search={{ tab: "routes" }} className="text-accent hover:underline">
        Network → Routes
      </Link>
      , so Wi-Fi registrations aren&apos;t checked against one.
    </>
  );
}
