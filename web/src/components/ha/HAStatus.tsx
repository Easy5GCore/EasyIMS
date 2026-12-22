import { type CSSProperties, type ReactNode, useEffect, useState } from "react";
import { Info } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtTime } from "@/lib/utils";
import { Badge, Callout, Card, CardHeader, Tip } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { useHASettings } from "@/components/ha/shared";
import { CoreViewDiagram, useCoreDiagram } from "./CoreViewDiagram";
import { PairDiagram } from "@/components/ha/PairDiagram";
import {
  ageText,
  alertTone,
  healthText,
  heartbeatTone,
  holdersText,
  positionText,
  replicationText,
  roleView,
  routingText,
  termText,
  transitionText,
  watchdogText,
  type HAStatusLike,
  type Tone,
} from "@/lib/ha";
import { alignRows, alertHelp, coreModel, coreName, durationText, fieldHelp, fileSyncView, nodeName, nodeRoles, takeoverView, transitInfo, type CoreBodyLike, type CoreModel, type FileSyncLike } from "@/lib/hapage";

export type HAStatusBody = Schemas["HAStatusBody"];

/** useNow re-renders every second so the ages stay current. */
export function useNow(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  return now;
}

/** HelpLabel is a field's label with its explanation on hover or focus. */
export function HelpLabel({ label, help }: { label: ReactNode; help?: string }) {
  const text = help ? fieldHelp(help) || help : "";
  if (!text) return <>{label}</>;
  return (
    <span className="inline-flex items-center gap-1">
      {label}
      <Tip content={<span className="block max-w-xs">{text}</span>}>
        <button type="button" className="text-fg-subtle hover:text-fg" aria-label={`About ${typeof label === "string" ? label : "this field"}`}>
          <Info className="size-3" />
        </button>
      </Tip>
    </span>
  );
}

/** A row: label, value, and the key of its explanation. */
export type Row = [string, ReactNode, string?];

export function Rows({ rows, labelWidth = "9.5rem" }: { rows: Row[]; labelWidth?: string }) {
  return (
    <dl className="divide-y divide-line/70">
      {rows.map(([k, v, help]) => (
        <div key={k} className="grid gap-x-3 gap-y-0.5 px-4 py-2 text-[13px] sm:grid-cols-[var(--lw)_1fr]" style={{ "--lw": labelWidth } as CSSProperties}>
          <dt className="text-fg-muted">
            <HelpLabel label={k} help={help} />
          </dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

const yesNo = (ok: boolean, yes: string, no: string) => <Badge tone={ok ? "ok" : "err"}>{ok ? yes : no}</Badge>;
const toned = (v: { text: string; tone: Tone }) => <Badge tone={v.tone}>{v.text}</Badge>;
const mono = (v: ReactNode) => <span className="mono text-[12px]">{v}</span>;

/** NodePanel is one node's column in the Nodes card. */
function NodePanel({ title, role, rows, self }: { title: string; role: string; rows: Row[]; self?: boolean }) {
  const v = roleView(role);
  return (
    <div className="h-full min-w-0 rounded-lg border border-line">
      <div className="flex items-center justify-between gap-2 border-b border-line px-4 py-2">
        <div className="text-[13px] font-semibold">
          {title} <span className="ml-1 font-normal text-fg-muted">{self ? "This Node" : "Peer, as Last Heard"}</span>
        </div>
        <Badge tone={v.tone}>{v.word}</Badge>
      </div>
      <Rows rows={rows} labelWidth="8.5rem" />
    </div>
  );
}

/** CoreCard is the "Packet core" section: the linked core's nodes and every IMS node's BGP sessions to them, with the warnings. */
export function CoreCard({ m }: { m: CoreModel }) {
  return (
    <Card>
      <CardHeader
        title="EasyOpen5GS Link"
        description="The packet core this IMS is linked to and each IMS node's BGP sessions to it: every IMS node peers with every core node, so a core switchover finds the sessions already up."
        actions={<Badge tone={!m.linked ? "neutral" : m.warnings.some((w) => w.tone === "err") ? "err" : m.warnings.length ? "warn" : "ok"}>{!m.linked ? "Not Linked" : m.warnings.length ? "Attention" : "Healthy"}</Badge>}
      />
      {m.warnings.length > 0 && (
        <div className="space-y-2 px-4 py-3">
          {m.warnings.map((w) => (
            <Callout key={w.text} tone={w.tone === "err" ? "err" : "warn"}>
              {w.text}
            </Callout>
          ))}
        </div>
      )}
      {!m.linked ? (
        <div className="px-4 py-3 text-[13px] text-fg-muted">No packet core is linked. Link one on the Packet core page; its nodes and the BGP sessions to both IMS nodes appear here.</div>
      ) : (
        <>
          <Rows
            rows={[
              ["Core API", mono(m.url || "—"), "core.link"],
              ...(m.asn ? ([["Core AS", mono(m.asn), "core.session"]] as Row[]) : []),
              ...m.nodes.map(
                (n): Row => [
                  m.pair ? `Core Node ${n.node.toUpperCase()}` : "Core",
                  <span key={n.node} className="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
                    {n.role && <Badge tone={roleView(n.role).tone}>{roleView(n.role).word}</Badge>}
                    {(n.serving || n.answeredLast) && <Badge tone="ok">Serving the IMS Link</Badge>}
                                        {n.bgp && <span className="mono text-[12px]">{n.bgp}</span>}
                  </span>,
                  "core.node",
                ],
              ),
              ...(m.pairView
                ? m.pairView.lines.map((l): Row => [`Core ${l.title.replace(/:.*$/, "")}`, <Badge key={l.key} tone={l.tone}>{[l.title.includes(":") ? l.title.replace(/^[^:]*: /, "") : "", l.detail || (l.tone === "ok" ? "Up" : "")].filter(Boolean).join(", ")}</Badge>, "core.pair"])
                : []),
              ...(m.pairView ? ([["Core Service /32s", mono(m.pairView.cards.flatMap((c) => c.service.map((a) => `${a} (${c.title})`)).join(", ") || m.pairView.cards[0]?.serviceNote || "—"), "core.pair"]] as Row[]) : []),
            ]}
          />
          {m.rows.length > 0 && (
            <div className="overflow-x-auto border-t border-line">
              <table className="w-full text-[13px]">
                <thead>
                  <tr className="text-left text-fg-muted">
                    <th className="px-4 py-2 font-medium">IMS Node</th>
                    <th className="px-2 py-2 font-medium">Core Node</th>
                    <th className="px-2 py-2 font-medium">Neighbor</th>
                    <th className="px-2 py-2 font-medium">AS</th>
                    <th className="px-2 py-2 font-medium">State</th>
                    <th className="px-2 py-2 font-medium">Up</th>
                    <th className="px-2 py-2 font-medium"><HelpLabel label="Sent" help="core.prefixes" /></th>
                    <th className="px-2 py-2 font-medium">Received</th>
                    <th className="px-4 py-2 font-medium">Last reset</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line/70">
                  {m.rows.map((r) => (
                    <tr key={`${r.ims}-${r.s.address}`}>
                      <td className="px-4 py-1.5">{nodeName(r.ims)}</td>
                      <td className="px-2 py-1.5">{r.s.core_node ? coreName(r.s.core_node) : "—"}</td>
                      <td className="mono px-2 py-1.5 text-[12px]">{r.s.address}</td>
                      <td className="px-2 py-1.5">{r.s.remote_as}</td>
                      <td className="px-2 py-1.5">
                        <Badge tone={r.wire.tone}>{r.s.state}</Badge>
                      </td>
                      <td className="px-2 py-1.5">{r.wire.up ? durationText(r.s.up_seconds) : "—"}</td>
                      <td className="px-2 py-1.5">{r.s.sent}</td>
                      <td className="px-2 py-1.5">{r.s.received}</td>
                      <td className="px-4 py-1.5 text-fg-muted">{r.s.reset_cause || "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </Card>
  );
}

/**
 * HAStatusView is the pair's state as this node reads it: a picture of who
 * holds the service addresses, the two nodes side by side, the OSPF reading,
 * the heartbeats, the replication, whether the standby can take over, and the
 * alerts with what they mean. Read-only: the High availability page's
 * Overview and the standby page both use it. Its cards stack in one column.
 */
export function HAStatusView({ body, maintenanceReason, core, files, drawCore }: { body: HAStatusBody; maintenanceReason?: string; core?: CoreBodyLike | null; files?: Record<string, FileSyncLike | null | undefined>; drawCore?: boolean }) {
  const now = useNow();
  const settings = useHASettings();
  const idents = settings.data ? [settings.data.node.self, settings.data.node.peer] : undefined;
  const s = body.status as unknown as HAStatusLike;
  const peerName = s.peer.node || (s.node === "a" ? "b" : "a");
  const r = s.routing ?? { known: false, attached: false, upstream: "", exclusive: false, peer_routed: false, peer_holds: false };
  const take = takeoverView(s, now);
  const coreM = coreModel(core, nodeRoles(s));
  // The core's own diagram (the same on every host of both pairs); this pair's drawing until it answers.
  const coreView = useCoreDiagram(core !== undefined || !!drawCore);
  // The transit's OSPF area and subnet for the drawing (needs network.read; unknown without it).
  const routing = useQuery({ queryKey: ["ha-transit-routing"], queryFn: () => unwrap(api.GET("/network/routing/status")), refetchInterval: 60_000, retry: false });
  const transit = transitInfo(routing.data, s.routing?.upstream ?? "");
  const selfRows: Row[] = [
    ["Term", termText(s.term, s.cost), "status.term"],
    ["Data Term", s.data_term === s.term || s.role !== "active" ? s.data_term : <Badge tone="warn">{s.data_term} (behind its term)</Badge>, "status.data_term"],
    ["Health", <span className={s.health.ok ? "" : "text-err"}>{healthText(s.health)}</span>, "status.health"],
    ["Attached (Its View)", s.isolated ? <Badge tone="err">Not attached: this node's API refuses writes</Badge> : yesNo(r.attached, "Attached", "Not attached"), "status.routing.attached"],
    ["Same Pair Settings", yesNo(s.peer.identity_ok, "Yes", "No: the identities differ"), "identity.id"],
    ["Management", mono(settings.data?.node.self.management || "—"), "identity.management"],
    ["Watchdog", s.watchdog ? toned(watchdogText(s.watchdog)) : "—", "status.watchdog"],
    ["Maintenance", s.maintenance ? <Badge tone="warn">{maintenanceReason ? `On: ${maintenanceReason}` : "On"}</Badge> : "Off", "status.maintenance"],
    ["Doing", s.action ? `${s.action.kind}: ${s.action.reason} (deadline ${fmtTime(s.action.deadline)})` : s.detail || "nothing in progress", "status.action"],
  ];
  if (s.max_stall_s !== undefined) selfRows.push(["Longest Stall", `${s.max_stall_s.toFixed(2)} s since the controller started`]);
  const peerRows: Row[] = [
    ["Term", s.peer.term, "status.term"],
    ["Data Term", s.peer.data_term, "status.data_term"],
    ["Health", <span className={s.peer.health.ok ? "" : "text-err"}>{healthText(s.peer.health)}</span>, "status.health"],
    ["Attached (Its View)", yesNo(s.peer.attached, "Attached", "Not attached"), "status.routing.attached"],
    ["Same Pair Settings", yesNo(s.peer.identity_ok, "Yes", "No: the identities differ"), "identity.id"],
    ["Management", mono(s.peer.management || "—"), "identity.management"],
  ];
  const syncRows = (node: string, role: string): Row[] => {
    const v = fileSyncView(files?.[node], now);
    if (!v) return role === "standby" ? [["File sync", <Badge key="fs" tone="neutral">no pass reported yet</Badge>, "files.sync"]] : [];
    return [
      ["File sync", <Badge key="fs" tone={v.tone}>{v.text}</Badge>, "files.sync"],
      ...v.rows.map(([k, val]): Row => [k, k === "Refused trees" || k === "Error" ? <span key={k} className={v.tone === "err" || k === "Refused trees" ? "text-err" : ""}>{val}</span> : val]),
    ];
  };
  selfRows.push(...syncRows(s.node || "", s.role));
  peerRows.push(...syncRows(peerName, s.peer.role));
  const [selfAligned, peerAligned] = alignRows(selfRows, peerRows, <span className="text-fg-muted">Not Reported</span>);
  const self = <NodePanel key="self" title={nodeName(s.node || "?")} role={s.role} rows={selfAligned} self />;
  const peer = <NodePanel key="peer" title={nodeName(peerName)} role={s.peer.role} rows={peerAligned} />;
  return (
    <SystemTabStack>
      {body.stale && (
        <Callout tone="warn">
          {body.detail || "The HA controller is not answering; these figures may be old."} Last update {ageText(s.updated, now)}.
        </Callout>
      )}
      {(s.alerts ?? []).map((a) => (
        <Callout key={a.key} tone={alertTone(a.level)}>
          <div className="font-medium">
            {a.text} <span className="font-normal text-fg-muted">(since {ageText(a.since, now)})</span>
          </div>
          {alertHelp(a.key) && <div className="mt-1 text-[12px] text-fg-muted">{alertHelp(a.key)}</div>}
        </Callout>
      ))}
      <Card>
        <CardHeader title="The pair at a glance" description="The upstream router, the two nodes with their figures, the node that announces the service addresses, and the pair link, heartbeat and replication between them, as this node reads it." />
        <div className="p-4">
          {coreView.data?.available ? (
            <CoreViewDiagram data={coreView.data} now={now} node={s.node} />
          ) : (
            <PairDiagram status={s} now={now} identities={idents} core={coreM} area={transit.area} subnet={transit.subnet} />
          )}
        </div>
      </Card>
      {coreM && <CoreCard m={coreM} />}
      <Card>
        <CardHeader title="Nodes" description="Both nodes side by side: this node's own figures, the peer's from its last heartbeat." />
        <div className="grid items-stretch gap-4 p-4 lg:grid-cols-2">{s.node === "b" ? [peer, self] : [self, peer]}</div>
      </Card>
      <Card>
        <CardHeader
          title="Can the standby take over?"
          description="All of it must hold for a failover or a switchover; the controller checks again before it acts."
          actions={<Badge tone={take.ok ? "ok" : s.maintenance ? "warn" : "err"}>{take.ok ? "Yes" : "No"}</Badge>}
        />
        <div className="px-4 py-3 text-[13px]">
          <p>{take.text}</p>
          {take.reasons.length > 0 && (
            <ul className="mt-1.5 list-disc space-y-0.5 pl-5 text-fg-muted">
              {take.reasons.map((x) => (
                <li key={x}>{x}</li>
              ))}
            </ul>
          )}
        </div>
      </Card>
      <Card>
        <CardHeader title="Routing (OSPF)" description="This node's reading of the routers' link-state database: the walk from the upstream router." />
        <Rows
          rows={[
            ["Attached", toned(routingText(r)), "status.routing.attached"],
            ["Upstream router", mono(r.upstream || "—"), "upstream_rid"],
            ["Designated router", r.dr ? mono(r.dr) : "—", "status.routing.dr"],
            ["Service addresses", toned(holdersText(s)), "status.routing.holders"],
            ["This node's cost", r.own_cost ? mono(r.own_cost) : "not announcing", "status.term"],
            ["Peer's cost", r.peer_holds ? mono(r.peer_cost ?? "?") : r.known ? (r.peer_routed ? "routed, not announcing" : "not routed") : "unknown", "status.term"],
            ["Exclusive", r.exclusive ? "yes: no other holder" : "no", "status.routing.exclusive"],
            ...(r.foreign && r.foreign.length > 0 ? ([["Outside the pair", <Badge tone="err">{r.foreign.join(", ")}</Badge>]] as Row[]) : []),
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Heartbeats" description="The last valid heartbeat from the peer on each path." />
        <Rows
          rows={[
            ["Pair link (ha0)", <Badge tone={heartbeatTone(s.peer.seen_link, now)}>{ageText(s.peer.seen_link, now)}</Badge>, "heartbeat.link"],
            ["Management", <Badge tone={heartbeatTone(s.peer.seen_mgmt, now)}>{ageText(s.peer.seen_mgmt, now)}</Badge>, "heartbeat.management"],
            ["Authentication", s.peer.bad_mac ? <Badge tone="err">Heartbeats arrive but fail authentication</Badge> : "accepted", "heartbeat.port"],
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Replication" description="Where each node's databases are; the standby follows the active node." />
        <Rows
          rows={[
            [`Node ${s.node || "?"} (this node)`, mono(positionText(s.position, now)), "status.replication"],
            [`Node ${peerName}`, mono(positionText(s.peer.position, now)), "status.replication"],
            ["Lag", replicationText(s.position, s.peer.position), "status.replication"],
            ["Caught up", s.peer.role === "active" ? "—" : yesNo(s.peer.caught_up, "The standby is caught up", "The standby is behind")],
            ["Newest served term", s.served_term, "status.term"],
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Last role change" />
        <Rows
          rows={[
            ["Change", transitionText(s.last_transition, now), "status.role"],
            ["Status updated", s.updated ? `${fmtTime(s.updated)} (${ageText(s.updated, now)})` : "—"],
          ]}
        />
      </Card>
    </SystemTabStack>
  );
}
