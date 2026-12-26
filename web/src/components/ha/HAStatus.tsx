import { type CSSProperties, type ReactNode, useEffect, useState } from "react";
import { Info } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtTime } from "@/lib/utils";
import { Badge, Callout, Card, CardHeader, Tip } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { useHASettings } from "@/components/ha/shared";
import { ClusterDiagram } from "@/components/ha/ClusterDiagram";
import type { ClusterActions, ClusterHAStatusLike, ClusterHere, ClusterModel, ClusterSwitchBody, ClusterSwitchResult } from "@/lib/cluster";
import { imsSwitchCall, imsSwitchCaps } from "@/lib/clusteractions";
import {
  ageText,
  ageTitle,
  alertTone,
  floatingCostText,
  healthText,
  heartbeatTone,
  holdersText,
  positionText,
  replicationText,
  roleView,
  routingText,
  transitionText,
  watchdogText,
  type HAStatusLike,
  type Tone,
} from "@/lib/ha";
import { alignRows, alertHelp, capFirst, coreModel, coreName, durationText, fieldHelp, fileSyncView, nodeName, nodeRoles, takeoverView, type CoreBodyLike, type CoreModel, type FileSyncLike } from "@/lib/hapage";
import { useLiveQuery } from "@/lib/live";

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
/**
 * useCluster polls the whole cluster (GET /ha/cluster, every 3 s): the
 * packet core's cluster view with this pair's own of now, the same model
 * every product's HA page draws.
 */
export function useCluster() {
  return useLiveQuery({ topic: "status:ha-cluster", queryKey: ["ha-cluster"], queryFn: () => unwrap(api.GET("/ha/cluster")), refetchInterval: 3_000, retry: false });
}

/**
 * postClusterSwitch is POST /ha/cluster/switchover through the API client
 * (its CSRF token, and unwrap's problem message on an error). The path is
 * not in the generated client yet: the call is typed here until it is.
 */
const postClusterSwitch = (path: string, body: ClusterSwitchBody): Promise<ClusterSwitchResult> =>
  unwrap((api.POST as unknown as (p: string, init: { body: ClusterSwitchBody }) => Promise<{ data?: ClusterSwitchResult; error?: unknown; response: Response }>)(path, { body }));

/**
 * useClusterActions is EasyIMS's Make Active wiring for the diagram: every
 * pair through this node's POST /ha/cluster/switchover (lib/clusteractions.ts
 * says what stands against it); after a call the cluster view and the HA status are read again.
 */
function useClusterActions(status: ClusterHAStatusLike | null): ClusterActions {
  const can = useCan();
  const qc = useQueryClient();
  const call = imsSwitchCall(postClusterSwitch);
  return {
    caps: imsSwitchCaps(status, can("ha.write")),
    onMakeActive: async (kind, node) => {
      try {
        return await call(kind, node);
      } finally {
        for (const k of ["ha-cluster", "ha-status"]) void qc.invalidateQueries({ queryKey: [k] });
      }
    },
  };
}

/**
 * ClusterCard is the EasyCore cluster at a glance: the same diagram on the
 * HA page of every product (the core, EasyIMS, EasyDNS), drawn live for the
 * node this page is served from (here gets the This Host pill), with each
 * card's Make Active button wired to switch any pair (status: this node's
 * HA status; none on a single node).
 */
export function ClusterCard({ here, status = null }: { here: ClusterHere; status?: ClusterHAStatusLike | null }) {
  const cluster = useCluster();
  const now = useNow();
  const actions = useClusterActions(status);
  return (
    <Card>
      <CardHeader
        title="The Cluster at a Glance"
        description="Every pair of the stack: the packet core, EasyIMS, the ePDG and EasyDNS. Each node with its role and addresses, the floating addresses on the node that holds them, each pair's link, heartbeat and replication, and the pairs' links to the core, as the core reads them (this pair as it reads itself now); this node is marked This Host."
      />
      <div className="p-4">
        <ClusterDiagram model={cluster.data as ClusterModel | undefined} now={now} here={here} actions={actions} />
        {cluster.error && <p className="mt-2 text-[12px] text-fg-muted">The cluster view could not be read: {String((cluster.error as Error).message ?? cluster.error)}</p>}
      </div>
    </Card>
  );
}

export function HAStatusView({ body, maintenanceReason, core, files }: { body: HAStatusBody; maintenanceReason?: string; core?: CoreBodyLike | null; files?: Record<string, FileSyncLike | null | undefined>; drawCore?: boolean }) {
  const now = useNow();
  const settings = useHASettings();
  const idents = settings.data ? [settings.data.node.self, settings.data.node.peer] : undefined;
  const s = body.status as unknown as HAStatusLike;
  const peerName = s.peer.node || (s.node === "a" ? "b" : "a");
  const r = s.routing ?? { known: false, attached: false, upstream: "", exclusive: false, peer_routed: false, peer_holds: false };
  const take = takeoverView(s, now);
  const coreM = coreModel(core, nodeRoles(s));
  const doingText = (a: HAStatusLike["action"], detail: string | undefined) =>
    a ? `${capFirst(a.kind)}: ${capFirst(a.reason)} (Deadline ${fmtTime(a.deadline)})` : detail ? capFirst(detail) : "Nothing in Progress";
  const maintText = (on: boolean, reason?: string) => (on ? <Badge tone="warn">{reason ? `On: ${reason}` : "On"}</Badge> : "Off");
  const stallText = (sec: number) => `${sec.toFixed(2)} s`;
  // A cost is a number (monospaced); "Not Announcing" and "Unknown" are words.
  const costCell = (t: string) => (/^\d+$/.test(t) ? mono(t) : t);
  const selfRows: Row[] = [
    ["Term", s.term, "status.term"],
    ["Floating Cost", costCell(floatingCostText(s.cost)), "status.cost"],
    ["Data Term", s.data_term === s.term || s.role !== "active" ? s.data_term : <Badge tone="warn">{s.data_term} (Behind Its Term)</Badge>, "status.data_term"],
    ["Health", <span className={s.health.ok ? "" : "text-err"}>{healthText(s.health)}</span>, "status.health"],
    ["Attached (Its View)", s.isolated ? <Badge tone="err">Not Attached: This Node's API Refuses Writes</Badge> : yesNo(r.attached, "Attached", "Not Attached"), "status.routing.attached"],
    ["Same Pair Settings", yesNo(s.peer.identity_ok, "Yes", "No: The Identities Differ"), "identity.id"],
    ["Management", mono(idents?.find((i) => i.id === s.node)?.management || "—"), "identity.management"],
    ["Watchdog", s.watchdog ? toned(watchdogText(s.watchdog)) : "—", "status.watchdog"],
    ["Maintenance", maintText(s.maintenance, maintenanceReason), "status.maintenance"],
    ["Doing", doingText(s.action, s.detail), "status.action"],
  ];
  if (s.max_stall_s !== undefined) selfRows.push(["Longest Stall", stallText(s.max_stall_s), "status.max_stall"]);
  const pw = s.peer.watchdog;
  const peerRows: Row[] = [
    ["Term", s.peer.term, "status.term"],
    ["Floating Cost", costCell(r.known ? floatingCostText(r.peer_holds ? r.peer_cost : 0) : "Unknown"), "status.cost"],
    ["Data Term", s.peer.data_term, "status.data_term"],
    ["Health", <span className={s.peer.health.ok ? "" : "text-err"}>{healthText(s.peer.health)}</span>, "status.health"],
    ["Attached (Its View)", yesNo(s.peer.attached, "Attached", "Not Attached"), "status.routing.attached"],
    ["Same Pair Settings", yesNo(s.peer.identity_ok, "Yes", "No: The Identities Differ"), "identity.id"],
    ["Management", mono(s.peer.management || "—"), "identity.management"],
    // An older peer's heartbeat carries no watchdog, action or stall: those rows read Not Reported.
    ...(pw ? ([["Watchdog", toned(watchdogText(pw)), "status.watchdog"]] as Row[]) : []),
    ["Maintenance", maintText(!!s.peer.maintenance), "status.maintenance"],
    ...(pw
      ? ([
          ["Doing", s.peer.doing ? capFirst(s.peer.doing) : "Nothing in Progress", "status.action"],
          ["Longest Stall", stallText(s.peer.max_stall_s ?? 0), "status.max_stall"],
        ] as Row[])
      : []),
  ];
  const syncRows = (node: string, role: string): Row[] => {
    const v = fileSyncView(files?.[node], now);
    if (!v) return role === "standby" ? [["File Sync", <Badge key="fs" tone="neutral">No Pass Reported Yet</Badge>, "files.sync"]] : [];
    return [
      ["File Sync", <Badge key="fs" tone={v.tone}>{v.text}</Badge>, "files.sync"],
      ...v.rows.map(([k, val]): Row => [k, k === "Refused Trees" || k === "Error" ? <span key={k} className={v.tone === "err" || k === "Refused Trees" ? "text-err" : ""}>{val}</span> : val]),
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
      <ClusterCard here={{ kind: "ims", node: s.node || "a" }} status={s} />
      {coreM && <CoreCard m={coreM} />}
      <Card>
        <CardHeader title="Nodes" description="Both nodes side by side: this node's own figures, the peer's from its last heartbeat." />
        <div className="grid items-stretch gap-4 p-4 lg:grid-cols-2">{s.node === "b" ? [peer, self] : [self, peer]}</div>
      </Card>
      <Card>
        <CardHeader
          title="Can the Standby Take Over?"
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
            ["Upstream Router", mono(r.upstream || "—"), "upstream_rid"],
            ["Designated Router", r.dr ? mono(r.dr) : "—", "status.routing.dr"],
            ["Service Addresses", toned(holdersText(s)), "status.routing.holders"],
            ["This Node's Cost", r.own_cost ? mono(r.own_cost) : "Not Announcing", "status.cost"],
            ["Peer's Cost", r.peer_holds ? mono(r.peer_cost ?? "?") : r.known ? (r.peer_routed ? "Routed, Not Announcing" : "Not Routed") : "Unknown", "status.cost"],
            ["Exclusive", r.exclusive ? "Yes: No Other Holder" : "No", "status.routing.exclusive"],
            ...(r.foreign && r.foreign.length > 0 ? ([["Outside the Pair", <Badge tone="err">{r.foreign.join(", ")}</Badge>]] as Row[]) : []),
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Heartbeats" description="The last valid heartbeat from the peer on each path." />
        <Rows
          rows={[
            ["Pair Link (ha0)", <Badge tone={heartbeatTone(s.peer.seen_link, now)}>{ageTitle(s.peer.seen_link, now)}</Badge>, "heartbeat.link"],
            ["Management", <Badge tone={heartbeatTone(s.peer.seen_mgmt, now)}>{ageTitle(s.peer.seen_mgmt, now)}</Badge>, "heartbeat.management"],
            ["Authentication", s.peer.bad_mac ? <Badge tone="err">Heartbeats Arrive but Fail Authentication</Badge> : "Accepted", "heartbeat.port"],
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Replication" description="Where each node's databases are; the standby follows the active node." />
        <Rows
          rows={[
            [`${nodeName(s.node || "?")} (This Node)`, mono(positionText(s.position, now)), "status.replication"],
            [nodeName(peerName), mono(positionText(s.peer.position, now)), "status.replication"],
            ["Lag", replicationText(s.position, s.peer.position), "status.replication"],
            ["Caught Up", s.peer.role === "active" ? "—" : yesNo(s.peer.caught_up, "The Standby Is Caught Up", "The Standby Is Behind")],
            ["Newest Served Term", s.served_term, "status.term"],
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Last Role Change" />
        <Rows
          rows={[
            ["Change", transitionText(s.last_transition, now), "status.role"],
            ["Status Updated", s.updated ? `${fmtTime(s.updated)} (${ageTitle(s.updated, now)})` : "—"],
          ]}
        />
      </Card>
    </SystemTabStack>
  );
}
