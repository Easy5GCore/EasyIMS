import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { isIPv4, settingsReview } from "@/lib/hapage";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox, Field, Input, PageActionBar, Spinner, Switch, Table, Td, Th } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { HelpLabel, Rows } from "@/components/ha/HAStatus";
import { Code } from "@/components/ha/HAActions";
import { RekeyCard } from "@/components/ha/RekeyCard";
import { PRODUCT, ProgressSteps, useHASettings, type HASettings, type Progress } from "@/components/ha/shared";

type Change = { key: "upstream" | "transit_bfd"; label: string; run: (dry: boolean) => Promise<Progress> };

function seconds(v: number): string {
  if (v >= 3600 && v % 3600 === 0) return `${v / 3600} h`;
  if (v >= 60 && v % 60 === 0) return `${v / 60} min`;
  return `${v} s`;
}

/**
 * HASettingsTab is the Settings tab: the pair's identity (read-only once
 * paired), the upstream router and transit BFD (changed through the agent
 * with a reviewed dry run), the heartbeat paths and the pair link, alert
 * delivery, the controller's fixed timers and the files HA writes.
 */
export function HASettingsTab() {
  const q = useHASettings();
  if (!q.data) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  return <SettingsBody s={q.data} />;
}

function SettingsBody({ s }: { s: HASettings }) {
  const qc = useQueryClient();
  const can = useCan();
  const write = can("ha.write");
  const n = s.node;
  const [upstream, setUpstream] = useState(n.upstream_rid);
  const [bfd, setBfd] = useState(n.transit_bfd);
  useEffect(() => setUpstream(n.upstream_rid), [n.upstream_rid]);
  useEffect(() => setBfd(n.transit_bfd), [n.transit_bfd]);
  const changes: Change[] = [];
  if (upstream.trim() !== n.upstream_rid)
    changes.push({
      key: "upstream",
      label: `Upstream router ${n.upstream_rid || "—"} → ${upstream.trim()}`,
      run: (dry) => unwrap(api.PUT("/ha/settings/upstream", { body: { upstream_rid: upstream.trim(), dry_run: dry } })),
    });
  if (bfd !== n.transit_bfd)
    changes.push({
      key: "transit_bfd",
      label: `Transit BFD on this node ${n.transit_bfd ? "on" : "off"} → ${bfd ? "on" : "off"}`,
      run: (dry) => unwrap(api.PUT("/ha/settings/transit-bfd", { body: { enabled: bfd, dry_run: dry } })),
    });
  const upstreamErr = upstream.trim() && !isIPv4(upstream) ? "An IPv4 router ID." : undefined;
  const [review, setReview] = useState(false);
  // The changes the review was opened with: the dialog and Apply work from
  // this snapshot, since the settings refresh after an apply.
  const [reviewed, setReviewed] = useState<Change[]>([]);
  const [plans, setPlans] = useState<Record<string, Progress | Error>>({});
  const [results, setResults] = useState<Record<string, Progress | Error>>({});
  const [busy, setBusy] = useState(false);
  const discard = () => {
    setUpstream(n.upstream_rid);
    setBfd(n.transit_bfd);
  };
  const openReview = async () => {
    const list = changes;
    setReviewed(list);
    setReview(true);
    setResults({});
    setPlans({});
    setBusy(true);
    const out: Record<string, Progress | Error> = {};
    for (const c of list) out[c.key] = await c.run(true).catch((e: Error) => e);
    setPlans(out);
    setBusy(false);
  };
  const apply = async () => {
    setBusy(true);
    const out: Record<string, Progress | Error> = {};
    for (const c of reviewed) {
      out[c.key] = await c.run(false).catch((e: Error) => e);
      setResults({ ...out });
      if (out[c.key] instanceof Error || (out[c.key] as Progress).state === "failed") break;
    }
    setBusy(false);
    void qc.invalidateQueries({ queryKey: ["ha-settings"] });
    void qc.invalidateQueries({ queryKey: ["ha-status"] });
  };
  const { applied, canApply } = settingsReview(reviewed, plans, results, busy);
  const peer = s.peer_reported;
  const upstreamMatch = !peer.known || peer.upstream_rid === n.upstream_rid;
  const idRows: [string, keyof typeof n.self][] = [
    ["Hostname", "hostname"],
    ["Management", "management"],
    ["Transit", "transit"],
    ["Loopback (router ID)", "loopback"],
    ["Pair link address", "link"],
    ["WireGuard public key", "wireguard_public_key"],
  ];
  const nodes = [n.self, n.peer].sort((x, y) => x.id.localeCompare(y.id));
  return (
    <>
      <SystemTabStack>
        <Card>
          <CardHeader title="Pair identity" description="Each node's addresses, from node.yaml. Read-only once paired." actions={<Badge tone="neutral">Read-only</Badge>} />
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>Field</Th>
                  {nodes.map((x) => (
                    <Th key={x.id}>
                      Node {x.id.toUpperCase()}
                      {x.id === n.self.id ? " (this node)" : ""}
                    </Th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {idRows.map(([label, k]) => (
                  <tr key={k}>
                    <Td className="whitespace-nowrap text-fg-muted">
                      <HelpLabel label={label} help={`identity.${k}`} />
                    </Td>
                    {nodes.map((x) => (
                      <Td key={x.id} className="mono text-[12px] break-all">
                        {x[k] || "—"}
                      </Td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
          <div className="px-4 py-3 text-[12px] text-fg-muted">{(s.notes?.identity ?? []).join(" ")}</div>
        </Card>

        <Card>
          <CardHeader
            title={<HelpLabel label="Upstream router" help="upstream_rid" />}
            description="The router both nodes attach to; the controller reads the routers' view through it."
            actions={<Badge tone={upstreamMatch ? "ok" : "err"}>{!peer.known ? "peer not reported" : upstreamMatch ? "same on both nodes" : "differs between the nodes"}</Badge>}
          />
          <div className="space-y-3 px-4 py-3 text-[13px]">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label={`This node (Node ${n.self.id.toUpperCase()})`} error={upstreamErr} hint="Changing it restarts this node's controller (it resumes its role).">
                <Input value={upstream} disabled={!write} onChange={(e) => setUpstream(e.target.value)} className="mono" />
              </Field>
              <Field label={`Node ${n.peer.id.toUpperCase()}, as its heartbeats report it`} hint="Read-only here: set on that node.">
                <Input value={peer.known ? peer.upstream_rid : "not reported"} disabled className="mono" />
              </Field>
            </div>
            {(s.notes?.upstream ?? []).map((t) => (
              <p key={t} className="text-[12px] text-fg-muted">
                {t}
              </p>
            ))}
            <p className="text-[12px] text-fg-muted">
              On the other node, as root: <Code>{`${PRODUCT.agent} ha set-upstream --upstream-rid ${upstream.trim() || "R"}`}</Code>
            </p>
          </div>
        </Card>

        <Card>
          <CardHeader
            title={<HelpLabel label="Transit BFD" help="transit_bfd" />}
            description={`OSPF BFD on the transit interface${s.routing_bfd.interface ? ` (${s.routing_bfd.interface})` : ""}: two switches must both be on.`}
            actions={<Badge tone={s.routing_bfd.effective ? "ok" : "neutral"}>{s.routing_bfd.effective ? "BFD runs" : "BFD off"}</Badge>}
          />
          <div className="flex items-center gap-3 border-b border-line px-4 py-3 text-[13px]">
            <Switch checked={bfd} onCheckedChange={setBfd} disabled={!write} label="Transit BFD on this node" />
            <span>
              This node's switch (node.yaml <span className="mono">transit_bfd</span>)
            </span>
          </div>
          <Rows
            rows={[
              [
                "Routing settings",
                s.routing_bfd.ospf ? (
                  <span>
                    {s.routing_bfd.enabled ? <Badge tone="ok">BFD on</Badge> : <Badge tone="neutral">BFD off</Badge>}{" "}
                    <Link to="/network" search={{ tab: "routing" }} className="text-accent hover:underline">
                      Network › Routing
                    </Link>
                  </span>
                ) : (
                  "OSPF does not run on the transit interface"
                ),
                "routing_bfd.enabled",
              ],
              ["Receive interval", `${s.routing_bfd.rx_ms} ms`, "routing_bfd.rx_ms"],
              ["Transmit interval", `${s.routing_bfd.tx_ms} ms`, "routing_bfd.tx_ms"],
              ["Multiplier", `${s.routing_bfd.multiplier} (detects in ${s.routing_bfd.multiplier * Math.max(s.routing_bfd.rx_ms, s.routing_bfd.tx_ms)} ms)`, "routing_bfd.multiplier"],
              ["Runs on this node", s.routing_bfd.effective ? "yes" : "no", "routing_bfd.effective"],
              [`Node ${n.peer.id.toUpperCase()}'s switch`, peer.known ? (peer.transit_bfd ? "on" : "off") : "not reported", "peer_reported.transit_bfd"],
            ]}
          />
          <div className="px-4 py-3 text-[12px] text-fg-muted">{(s.notes?.transit_bfd ?? []).join(" ")}</div>
        </Card>

        <Card>
          <CardHeader title="Heartbeats and the pair link" description="Fixed by the pair: the ports are the product's, the addresses the identity's." />
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>Path</Th>
                  <Th>Interface</Th>
                  <Th>This node</Th>
                  <Th>Peer</Th>
                  <Th>Port</Th>
                </tr>
              </thead>
              <tbody>
                {s.heartbeat_paths.map((p) => (
                  <tr key={p.id}>
                    <Td>
                      <HelpLabel label={p.label} help={`heartbeat.${p.id}`} />
                    </Td>
                    <Td className="mono text-[12px]">{p.interface}</Td>
                    <Td className="mono text-[12px]">{p.local || "—"}</Td>
                    <Td className="mono text-[12px]">{p.peer || "—"}</Td>
                    <Td className="mono text-[12px]">UDP {p.port}</Td>
                  </tr>
                ))}
                <tr>
                  <Td>
                    <HelpLabel label="Pair link (WireGuard)" help="pair_link.port" />
                  </Td>
                  <Td className="mono text-[12px]">{s.pair_link.interface}</Td>
                  <Td className="mono text-[12px]">{n.self.transit || "—"}</Td>
                  <Td className="mono text-[12px]">{n.peer.transit || "—"}</Td>
                  <Td className="mono text-[12px]">UDP {s.pair_link.port}</Td>
                </tr>
              </tbody>
            </Table>
          </div>
          <div className="px-4 py-3 text-[12px] text-fg-muted">
            <HelpLabel label="Inside the pair link" help="pair_link.carries" />: {s.pair_link.carries}
          </div>
        </Card>

        <RekeyCard self={n.self.id} peer={n.peer.id} />

        <Card>
          <CardHeader title={<HelpLabel label="Alert delivery" help="alert_delivery" />} description="Where the controller's alerts can be read." />
          <div className="space-y-2 px-4 py-3 text-[13px]">
            {s.alert_delivery.channels.length === 0 && <p>No notification channel carries HA alerts in {PRODUCT.name} yet. They can be read:</p>}
            <ul className="list-disc space-y-0.5 pl-5 text-fg-muted">
              {s.alert_delivery.where.map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
          </div>
        </Card>

        <Card>
          <CardHeader title={<HelpLabel label="Fixed timers" help="timers" />} description="The controller's timers, built in: they are part of the failover's safety argument and are not settings." />
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>Timer</Th>
                  <Th>Value</Th>
                  <Th>What it does</Th>
                  <Th>Why it is fixed</Th>
                </tr>
              </thead>
              <tbody>
                {s.timers.map((t) => (
                  <tr key={t.key}>
                    <Td className="whitespace-nowrap">{t.label}</Td>
                    <Td className="mono text-[12px] whitespace-nowrap">{seconds(t.seconds)}</Td>
                    <Td className="min-w-48 text-[12px]">{t.meaning}</Td>
                    <Td className="min-w-48 text-[12px] text-fg-muted">{t.why}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        </Card>

        <Card>
          <CardHeader title={<HelpLabel label="Files" help="files" />} description="What the pairing and the controller write, and whose the file is. Hand edits to live files win except where the controller owns the lines." />
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>Path</Th>
                  <Th>Owner</Th>
                  <Th>Note</Th>
                </tr>
              </thead>
              <tbody>
                {s.files.map((f) => (
                  <tr key={f.path}>
                    <Td className="mono text-[12px] break-all">{f.path}</Td>
                    <Td>
                      <Badge tone={f.owner === "controller" ? "warn" : f.owner === "pairing" ? "info" : "neutral"}>{f.owner}</Badge>
                    </Td>
                    <Td className="min-w-56 text-[12px]">{f.note}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        </Card>
      </SystemTabStack>

      {write && (
        <PageActionBar>
          {changes.length > 0 ? <Badge tone="warn">{changes.length === 1 ? "1 change" : `${changes.length} changes`}</Badge> : <Badge tone="neutral">No changes</Badge>}
          <Button variant="outline" disabled={changes.length === 0} onClick={discard}>
            Discard
          </Button>
          <Button variant="primary" disabled={changes.length === 0 || !!upstreamErr} onClick={() => void openReview()}>
            Review & apply
          </Button>
        </PageActionBar>
      )}

      <Dialog
        open={review}
        onOpenChange={(v) => !busy && setReview(v)}
        title="Review the HA settings"
        description={
          applied || Object.keys(results).length > 0
            ? "Each change ran as root through the agent, exactly as the CLI does. Below: what it did."
            : "Each change runs as root through the agent, exactly as the CLI does. The dry run below lists its steps; nothing has changed yet."
        }
        wide
        footer={
          <>
            <Button variant="outline" disabled={busy} onClick={() => setReview(false)}>
              {applied ? "Close" : "Cancel"}
            </Button>
            {!applied && (
              <Button variant="primary" loading={busy} disabled={!canApply} onClick={() => void apply()}>
                Apply
              </Button>
            )}
          </>
        }
      >
        <div className="space-y-4">
          {reviewed.map((c) => {
            const shown = results[c.key] ?? plans[c.key];
            return (
              <div key={c.key} className="rounded-lg border border-line p-3">
                <div className="mb-2 text-[13px] font-medium">{c.label}</div>
                {!shown ? <Spinner /> : shown instanceof Error ? <ErrorBox error={shown} /> : <ProgressSteps progress={shown} />}
              </div>
            );
          })}
          {applied && <Callout tone="info">Applied on this node. Set the same on Node {n.peer.id.toUpperCase()} if the change is pair-wide.</Callout>}
        </div>
      </Dialog>
    </>
  );
}
