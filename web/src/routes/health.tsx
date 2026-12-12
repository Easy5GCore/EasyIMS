import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { RefreshCw } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtBytes, fmtDuration, fmtRelative, fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dot,
  Empty,
  ErrorBox,
  PageHeader,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import {
  AccessBadge,
  LastCell,
  OutsidePools,
  When,
  WrongAPNPanel,
} from "@/components/wifi/access";

type NF = Schemas["NFHealth"];
type WiFiHealth = Schemas["WiFiHealth"];
type EPDGResult = Schemas["EPDGProbeResult"];
type IKEPing = Schemas["IKEPing"];

const statusTone = {
  ok: "ok",
  warn: "warn",
  down: "err",
  off: "neutral",
} as const;
const statusLabel = {
  ok: "Healthy",
  warn: "Needs attention",
  down: "Down",
  off: "Not running",
} as const;

export function useHealth(enabled = true) {
  return useQuery({
    queryKey: ["ims-health"],
    queryFn: () => unwrap(api.GET("/ims/health")),
    refetchInterval: 10_000,
    enabled,
  });
}

function FunctionCard({ f }: { f: NF }) {
  const tone = statusTone[f.status];
  return (
    <Card className="flex flex-col">
      <div className="flex items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <Dot tone={tone} pulse={f.status === "ok"} />
            <h3 className="text-sm font-semibold">{f.name}</h3>
          </div>
          {f.fqdn && (
            <p className="mono mt-0.5 truncate text-[11.5px] text-fg-muted">
              {f.fqdn}
            </p>
          )}
        </div>
        <Badge tone={tone}>{statusLabel[f.status]}</Badge>
      </div>
      <div className="flex-1 space-y-3 px-4 py-3">
        {f.problems.length > 0 && (
          <ul className="space-y-1">
            {f.problems.map((p) => (
              <li
                key={p}
                className={
                  f.status === "down"
                    ? "text-[12.5px] text-err"
                    : "text-[12.5px] text-warn"
                }
              >
                {p}
              </li>
            ))}
          </ul>
        )}
        {f.metrics.length > 0 && (
          <dl className="grid grid-cols-2 gap-x-4 gap-y-2">
            {f.metrics.map((m) => (
              <div key={m.label} className="min-w-0">
                <dt className="truncate text-[11.5px] text-fg-muted">
                  {m.label}
                </dt>
                <dd
                  className={
                    m.tone === "err"
                      ? "text-[15px] font-semibold tabular-nums text-err"
                      : m.tone === "warn"
                        ? "text-[15px] font-semibold tabular-nums text-warn"
                        : "text-[15px] font-semibold tabular-nums"
                  }
                >
                  {m.value}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </div>
      <div className="space-y-1 border-t border-border px-4 py-2.5 text-[11.5px] text-fg-muted">
        {(f.version || f.uptime) && (
          <div>
            {f.version}
            {f.version && f.uptime ? " · " : ""}
            {f.uptime ? `up ${fmtDuration(f.uptime)}` : ""}
          </div>
        )}
        {f.units.map((u) => (
          <div key={u.name} className="flex items-center gap-2">
            <Dot
              tone={
                u.active === "active"
                  ? "ok"
                  : u.active === "failed"
                    ? "err"
                    : "neutral"
              }
            />
            <span className="mono truncate">{u.name}</span>
            <span className="ml-auto shrink-0 tabular-nums">
              {u.active === "active" ? fmtBytes(u.memory) : u.sub}
              {u.restarts > 0 && ` · ${u.restarts} restarts`}
            </span>
          </div>
        ))}
        <Link
          to="/config/$component"
          params={{ component: f.component }}
          className="inline-block pt-1 text-accent hover:underline"
        >
          Configuration
        </Link>
      </div>
    </Card>
  );
}

/* ---------- Wi-Fi calling (ADR-0028) ---------- */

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
    label: "unreachable",
    tone: "err",
    title: "This host has no route to that address, or the network refused the packet.",
  },
  bad_reply: {
    label: "unreadable reply",
    tone: "err",
    title: "Something answered on UDP port 500, but not with a valid IKEv2 reply.",
  },
};

const epdgStatus = {
  ok: { tone: "ok", label: "Reachable" },
  warn: { tone: "warn", label: "Partly reachable" },
  fail: { tone: "err", label: "Not reachable" },
} as const;

/** EPDGCheck shows the read-only ePDG check: the DNS answer and one
 * IKE_SA_INIT per address. */
function EPDGCheck({ r }: { r: EPDGResult }) {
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
            : "the address set in IMS setup"}{" "}
          · checked <span title={fmtTime(r.checked_at)}>{fmtRelative(r.checked_at)}</span>
        </span>
      </div>
      <Callout tone={st.tone}>{r.summary}</Callout>
      {r.dns && (
        <dl className="grid grid-cols-[minmax(110px,max-content)_1fr] gap-x-6 gap-y-1.5 text-[13px]">
          <dt className="text-fg-muted">DNS lookup</dt>
          <dd className="min-w-0 break-words">
            <span className="mono">{r.dns.name}</span>
            <span className="text-fg-muted">
              {" "}
              through{" "}
              {r.dns.resolver ? (
                <span className="mono text-fg">{r.dns.resolver}</span>
              ) : (
                "this host's resolver"
              )}
            </span>
          </dd>
          <dt className="text-fg-muted">Answer</dt>
          <dd className="min-w-0 break-words">
            {r.dns.addresses.length > 0 ? (
              <span className="mono">{r.dns.addresses.join(", ")}</span>
            ) : (
              <span className="text-err">{r.dns.error || "no address"}</span>
            )}
          </dd>
        </dl>
      )}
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
                const answered = !["no_answer", "unreachable"].includes(p.result);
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

/** WiFiSection is Wi-Fi calling on the Health page: phones by access, the
 * registrations refused for the wrong APN and the ePDG check. */
function WiFiSection({ w, deployed }: { w: WiFiHealth; deployed: boolean }) {
  const a = w.access;
  const counts = [
    { label: "LTE", n: a.lte, hint: "4G radio" },
    { label: "5G NR", n: a.nr, hint: "New Radio" },
    { label: "Wi-Fi", n: a.wifi, hint: "through the ePDG" },
  ];
  return (
    <Card id="wifi" className="scroll-mt-4">
      <CardHeader
        title="Wi-Fi calling"
        description="Phones on Wi-Fi reach the packet core through its ePDG (evolved Packet Data Gateway): an encrypted tunnel over the internet. They then register with the P-CSCF as on LTE. Phones and counts come from the P-CSCF's own tables."
        actions={
          <Badge
            tone="neutral"
            title="Whether calls on Wi-Fi get a voice bearer of their own (QoS, quality of service), set in IMS setup"
          >
            Call QoS on Wi-Fi:{" "}
            {a.wifi_qos === "cellular" ? "same as cellular" : "off"}
          </Badge>
        }
      />
      <div className="grid grid-cols-3 divide-x divide-line border-b border-line">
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
      {!a.available ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          Phones by access aren&apos;t known right now
          {a.reason ? `: ${a.reason}` : ""}.
        </p>
      ) : a.ues.length === 0 ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          No phone is registered at the P-CSCF.
        </p>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Access</Th>
              <Th>Public identity</Th>
              <Th>Phone&apos;s IP</Th>
              <Th title="For Wi-Fi: the access point's hardware (MAC) address and the last mobile cell the phone saw">
                Access point (AP) / cell
              </Th>
              <Th>Last registered</Th>
            </tr>
          </thead>
          <tbody>
            {a.ues.map((u) => (
              <tr key={u.ue_ip + u.impu}>
                <Td>
                  <AccessBadge access={u.access} />
                </Td>
                <Td className="mono max-w-80 truncate text-[12.5px]" title={u.impu}>
                  {u.impu}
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
      )}
      {a.wrong_apn.length > 0 && (
        <div className="border-t border-line p-4">
          <WrongAPNPanel entries={a.wrong_apn} help={a.wrong_apn_help} />
        </div>
      )}
      <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
        {a.ue_pools.length > 0 ? (
          <>
            A registration that says Wi-Fi is refused unless the phone&apos;s
            address is in a UE (phone) address pool:{" "}
            <span className="mono text-fg">{a.ue_pools.join(", ")}</span>.
          </>
        ) : (
          <>
            No UE (phone) address pool is declared under{" "}
            <Link to="/network" search={{ tab: "routes" }} className="text-accent hover:underline">
              Network → Routes
            </Link>
            , so Wi-Fi registrations aren&apos;t checked against one.
          </>
        )}
      </p>
      {w.epdg ? (
        <div className="border-t border-line">
          <EPDGCheck r={w.epdg} />
        </div>
      ) : (
        deployed && (
          <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
            The ePDG check is off. Turn it on in{" "}
            <Link to="/ims" className="text-accent hover:underline">
              IMS setup
            </Link>{" "}
            → Packet core → Wi-Fi calling to see whether phones can find and
            reach the ePDG.
          </p>
        )
      )}
    </Card>
  );
}

export function HealthPage() {
  const h = useHealth();
  const d = h.data;
  return (
    <Page wide>
      <PageHeader
        title="Health"
        description="Live state of every IMS function, read from the daemons themselves every 10 seconds."
        actions={
          <Button onClick={() => h.refetch()} loading={h.isFetching}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        }
      />
      <ErrorBox error={h.error} />
      {h.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Asking the IMS functions…
        </Card>
      )}
      {d && (
        <div className="space-y-5">
          {!d.deployed && (
            <Card>
              <Empty title="The IMS core isn't deployed yet">
                Run{" "}
                <Link to="/ims" className="text-accent hover:underline">
                  IMS setup
                </Link>{" "}
                to configure and start it.
              </Empty>
            </Card>
          )}
          <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
            {d.functions.map((f) => (
              <FunctionCard key={f.key} f={f} />
            ))}
          </div>
          <Card>
            <CardHeader
              title="Diameter peers"
              description="Each CSCF's Diameter connections (Cx to the HSS, Rx to the PCRF, Ro to the OCS) and the applications the peer advertises."
            />
            {d.peers.length === 0 ? (
              <p className="px-4 py-4 text-[13px] text-fg-muted">
                No Diameter peers reported.
              </p>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>From</Th>
                    <Th>Peer</Th>
                    <Th>State</Th>
                    <Th>Applications</Th>
                  </tr>
                </thead>
                <tbody>
                  {d.peers.map((p) => (
                    <tr key={p.from + p.peer}>
                      <Td>{p.from}</Td>
                      <Td className="mono text-[12.5px]">{p.peer}</Td>
                      <Td>
                        <Badge
                          tone={p.disabled ? "neutral" : p.up ? "ok" : "err"}
                        >
                          {p.disabled ? "disabled" : p.state}
                        </Badge>
                      </Td>
                      <Td className="text-[12.5px] text-fg-muted">
                        {p.apps.join(", ") || "—"}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Card>
          {d.wifi && <WiFiSection w={d.wifi} deployed={d.deployed} />}
          <Card>
            <CardHeader
              title="DNS names"
              description="Every IMS name resolved the way the IMS functions resolve it."
            />
            <Table>
              <thead>
                <tr>
                  <Th>Name</Th>
                  <Th>Expected</Th>
                  <Th>Resolves to</Th>
                  <Th />
                </tr>
              </thead>
              <tbody>
                {d.dns.map((c) => (
                  <tr key={c.name}>
                    <Td className="mono text-[12.5px]">{c.name}</Td>
                    <Td className="mono text-[12.5px]">{c.expect}</Td>
                    <Td className="mono text-[12.5px]">
                      {c.error ? (
                        <span className="text-err">{c.error}</span>
                      ) : (
                        c.got.join(", ")
                      )}
                    </Td>
                    <Td>
                      <Badge tone={c.ok ? "ok" : "err"}>
                        {c.ok ? "ok" : "wrong"}
                      </Badge>
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </Card>
          <p className="text-[12px] text-fg-muted">
            Checked {fmtRelative(d.checked_at)}.
          </p>
        </div>
      )}
    </Page>
  );
}
