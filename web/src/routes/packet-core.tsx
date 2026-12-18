import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  Play,
  Wifi,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative } from "@/lib/utils";
import { epdgLabel, profileBody } from "@/lib/wifipage";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  ErrorBox,
  Field,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import {
  RequirementDiagram,
  specFor,
} from "@/components/packetcore/Diagrams";
import {
  CoreStatusCard,
  useCoreStatus,
} from "@/components/packetcore/CoreStatus";
import { PoolRoutesCard } from "@/components/packetcore/PoolRoutes";
import { CoreLinkCard } from "@/components/packetcore/CoreLinkCard";
import {
  RequirementBody,
  ResultIcon,
  SnippetBlock,
  useCopied,
} from "@/components/packetcore/Requirement";

type State = Schemas["CoreState"];
type Profile = Schemas["CoreProfile"];
type ProfileIn = Omit<Schemas["ProfileInBody"], "$schema">;
type CoreDNS = Schemas["CoreDNSGuide"];

const statusText = {
  ready: { tone: "ok", label: "Ready" },
  degraded: { tone: "warn", label: "Ready, QoS degraded" },
  not_ready: { tone: "err", label: "Not ready" },
} as const;

function Row({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-1.5 text-[13px]">
      <span className="text-fg-muted">{label}</span>
      <span className="mono text-right text-[12.5px] break-all">
        {children}
      </span>
    </div>
  );
}

export function PacketCorePage() {
  const can = useCan();
  const qc = useQueryClient();
  const write = can("config.write");
  const st = useQuery({
    queryKey: ["packet-core"],
    queryFn: () => unwrap(api.GET("/packet-core")),
  });
  const save = useMutation({
    mutationFn: (p: ProfileIn) =>
      unwrap(api.PUT("/packet-core/profile", { body: p })),
    onSuccess: (d) => qc.setQueryData(["packet-core"], d),
  });
  const checks = useMutation({
    mutationFn: () => unwrap(api.POST("/packet-core/checks")),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["packet-core"] }),
  });
  const { copied, copy: doCopy } = useCopied();
  // The requirements start collapsed; open ones are remembered by number.
  const [open, setOpen] = useState<Set<number>>(new Set());
  const toggle = (id: number) =>
    setOpen((o) => {
      const n = new Set(o);
      if (!n.delete(id)) n.add(id);
      return n;
    });
  const status = useCoreStatus(true);

  const d: State | undefined = st.data;
  const result = checks.data ?? d?.checks;
  // Wi-Fi calling (vowifi, epdg) is set on the Wi-Fi Calling page; the
  // profile PUT carries it through unchanged.
  const update = (
    patch: Partial<Pick<Profile, "core" | "version" | "volte" | "vonr">>,
  ) => {
    if (!d) return;
    const p = d.profile;
    save.mutate({
      ...profileBody(p),
      core: patch.core ?? p.core,
      version: patch.version ?? p.version,
      volte: patch.volte ?? p.volte,
      vonr: patch.vonr ?? p.vonr,
    });
  };
  const download = () => {
    if (!d) return;
    const url = URL.createObjectURL(
      new Blob([d.markdown], { type: "text/markdown" }),
    );
    const a = document.createElement("a");
    a.href = url;
    a.download = `core-requirements-${d.site.domain}.md`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <Page wide>
      <PageHeader
        title="Packet core"
        description="Connect EasyIMS to the packet core. EasyIMS never changes the core: it tells you what to set there, and checks what it can from here."
        actions={<HistoryButton kind="packetcore" />}
      />
      <ErrorBox error={st.error ?? save.error ?? checks.error} />
      {st.isPending && <Spinner />}
      {d && (
        <div className="space-y-5">
          <div className="space-y-5">
            <CoreStatusCard
              status={status.data}
              metrics={d.profile.metrics ?? []}
              canWrite={write}
              saving={save.isPending}
              error={save.error ? String(save.error.message ?? save.error) : undefined}
              onSave={(metrics) => {
                save.mutate(profileBody(d.profile, { metrics }), {
                  onSuccess: () =>
                    qc.invalidateQueries({ queryKey: ["packet-core-status"] }),
                });
              }}
            />
            <Card>
              <CardHeader title="Core" />
              <div className="space-y-4 px-4 py-4">
                <Field label="Core type">
                  <Segmented
                    value={d.profile.core}
                    onChange={(v) => write && update({ core: v })}
                    options={[
                      { value: "open5gs", label: "Open5GS" },
                      { value: "generic", label: "Generic EPC/5GC" },
                    ]}
                  />
                </Field>
                {d.profile.core === "open5gs" && (
                  <Field
                    label="Open5GS release"
                    hint="The snippets follow this release's configuration syntax."
                  >
                    <Select
                      value={d.profile.version}
                      disabled={!write}
                      onChange={(e) =>
                        update({
                          version: e.target.value as Profile["version"],
                        })
                      }
                    >
                      <option value="2.8">2.8.x</option>
                      <option value="2.7">2.7.x</option>
                    </Select>
                  </Field>
                )}
                <div className="flex flex-wrap gap-x-6 gap-y-2">
                  <label className="flex items-center gap-2 text-[13px]">
                    <Switch
                      checked={d.profile.volte}
                      disabled={!write}
                      onCheckedChange={(v) => update({ volte: v })}
                      label="VoLTE (EPC)"
                    />
                    VoLTE (EPC)
                  </label>
                  <label className="flex items-center gap-2 text-[13px]">
                    <Switch
                      checked={d.profile.vonr}
                      disabled={!write}
                      onCheckedChange={(v) => update({ vonr: v })}
                      label="VoNR (5GC)"
                    />
                    VoNR (5GC)
                  </label>
                </div>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-md border border-line bg-surface-2 px-3 py-2 text-[13px]">
                  <Wifi className="size-3.5 text-fg-muted" aria-hidden />
                  <span>Wi-Fi calling (VoWiFi)</span>
                  {d.profile.vowifi ? (
                    <Badge tone="accent">
                      on · {epdgLabel(d.profile.epdg)}
                    </Badge>
                  ) : (
                    <Badge>off</Badge>
                  )}
                  <span className="text-[12.5px] text-fg-muted">
                    Turned on, with the ePDG the requirements are written for,
                    on the{" "}
                    <Link
                      to="/wifi"
                      search={{ section: "core" }}
                      className="text-accent hover:underline"
                    >
                      Wi-Fi Calling page
                    </Link>
                    , with the IMS settings for phones on Wi-Fi and the setup
                    checklist.
                  </span>
                </div>
              </div>
            </Card>

            <Card>
              <CardHeader
                title="This side of the connection"
                actions={
                  <Link
                    to="/ims"
                    className="text-[12.5px] text-accent hover:underline"
                  >
                    Edit in IMS setup
                  </Link>
                }
              />
              <div className="divide-y divide-line px-4 py-2">
                <Row label="P-CSCF address (for the SMF)">
                  {d.site.pcscf_ip || "—"}
                </Row>
                <Row label="Media address">{d.site.media_ip || "—"}</Row>
                <Row label="P-CSCF Diameter identity">
                  {d.site.diameter_identity}:{d.site.diameter_port}
                </Row>
                <Row label="Rx peer (PCRF)">
                  {d.site.rx_enabled
                    ? `${d.site.rx_peer} · ${d.site.rx_peer_ip || "no address"}:${d.site.rx_port}`
                    : "off"}
                </Row>
                {d.site.rx_enabled && (
                  <Row label="Rx realm">{d.site.rx_realm}</Row>
                )}
                <Row label="N5 (SCP)">
                  {d.site.n5_enabled ? d.site.scp : "off"}
                </Row>
                <Row label="UE IMS pools">
                  {d.ue_pools.length ? (
                    d.ue_pools.join(", ")
                  ) : (
                    <Link
                      to="/network"
                      search={{ tab: "routes" }}
                      className="text-accent hover:underline"
                    >
                      none declared
                    </Link>
                  )}
                </Row>
              </div>
            </Card>

            <Card>
              <CardHeader
                title="Checks"
                description={
                  result
                    ? `Last run ${fmtRelative(result.at)}`
                    : d.profile.vowifi
                      ? "Routes, addresses, an Rx capabilities exchange with the PCRF, PCF discovery through the SCP and, for Wi-Fi calling, the IMS pool's IP version, refused Wi-Fi registrations and the ePDG."
                      : "Routes, addresses, an Rx capabilities exchange with the PCRF and PCF discovery through the SCP."
                }
                actions={
                  <div className="flex items-center gap-2">
                    {result && (
                      <Badge tone={statusText[result.status].tone}>
                        {statusText[result.status].label}
                      </Badge>
                    )}
                    <Button
                      size="sm"
                      variant="primary"
                      loading={checks.isPending}
                      onClick={() => checks.mutate()}
                    >
                      <Play className="size-3.5" /> Run checks
                    </Button>
                  </div>
                }
              />
              {result ? (
                <ul className="divide-y divide-line">
                  {result.items.map((c) => {
                    const ack = c.id.startsWith("ack_")
                      ? c.id.slice(4)
                      : undefined;
                    const acks = Object.keys(d.profile.acks ?? {});
                    return (
                      <li key={c.id} className="flex gap-3 px-4 py-2.5">
                        <ResultIcon r={c.result} />
                        <div className="min-w-0 flex-1">
                          <p className="text-[13px] font-medium">{c.title}</p>
                          <p className="text-[12.5px] text-fg-muted">
                            {c.detail}
                          </p>
                          {c.fix && c.result !== "pass" && (
                            <p className="mt-0.5 text-[12.5px] text-fg">
                              {c.fix}
                            </p>
                          )}
                        </div>
                        {ack && write && (
                          <Button
                            size="sm"
                            variant={acks.includes(ack) ? "ghost" : "secondary"}
                            loading={save.isPending}
                            onClick={() => {
                              const next = acks.includes(ack)
                                ? acks.filter((a) => a !== ack)
                                : [...acks, ack];
                              save.mutate(
                                profileBody(d.profile, { acks: next }),
                                {
                                  onSuccess: () => checks.mutate(),
                                },
                              );
                            }}
                          >
                            {acks.includes(ack) ? "Undo" : "Confirm"}
                          </Button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p className="px-4 py-4 text-[13px] text-fg-muted">
                  Not run yet.
                </p>
              )}
            </Card>
          </div>

          <CoreLinkCard />

          <PoolRoutesCard />

          <DNSCard dns={d.dns} copied={copied} onCopy={doCopy} />

          <Card>
            <CardHeader
              title="Core requirements"
              description={
                d.profile.core === "open5gs"
                  ? `What the core needs, as Open5GS ${d.profile.version}.x settings filled in with this installation's values. Hand it to whoever runs the core.`
                  : "What the core needs, filled in with this installation's values. Hand it to whoever runs the core."
              }
              actions={
                <div className="flex gap-2">
                  <Button
                    size="sm"
                    onClick={() =>
                      setOpen(
                        open.size === d.sheet.length
                          ? new Set()
                          : new Set(d.sheet.map((r) => r.id)),
                      )
                    }
                  >
                    {open.size === d.sheet.length
                      ? "Collapse all"
                      : "Expand all"}
                  </Button>
                  <Button size="sm" onClick={() => doCopy("md", d.markdown)}>
                    <Copy className="size-3.5" />
                    {copied === "md" ? "Copied" : "Copy as Markdown"}
                  </Button>
                  <Button size="sm" onClick={download}>
                    <Download className="size-3.5" /> Download
                  </Button>
                </div>
              }
            />
            {d.ue_pools.length === 0 && (
              <Callout tone="warn" className="mx-4 mt-4">
                The UE IMS pool isn't declared, so the snippets show a
                placeholder. Add it in Network → Routes → UE pool routing.
              </Callout>
            )}
            <ol className="divide-y divide-line">
              {d.sheet.map((r) => {
                const isOpen = open.has(r.id);
                const hasDiagram = !!specFor(r.key, d);
                return (
                <li key={r.id}>
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    aria-controls={`req-${r.id}`}
                    onClick={() => toggle(r.id)}
                    className="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-surface-2/60"
                  >
                    {isOpen ? (
                      <ChevronDown className="size-4 shrink-0 text-fg-subtle" aria-hidden />
                    ) : (
                      <ChevronRight className="size-4 shrink-0 text-fg-subtle" aria-hidden />
                    )}
                    <span className="text-[12px] font-semibold tabular-nums text-fg-subtle">
                      {r.id}
                    </span>
                    <h4 className="min-w-0 flex-1 text-[13.5px] font-semibold">
                      {r.title}
                    </h4>
                    {hasDiagram && <Badge tone="neutral">diagram</Badge>}
                  </button>
                  {isOpen && (
                  <div id={`req-${r.id}`} className="space-y-3 px-4 pb-4 pl-10">
                  <RequirementDiagram k={r.key} d={d} />
                  <RequirementBody
                    r={r}
                    copied={copied}
                    onCopy={doCopy}
                    extra={
                      r.key?.startsWith("wifi_") && (
                        <>
                          {" "}
                          The{" "}
                          <Link
                            to="/wifi"
                            search={{ section: "checklist" }}
                            className="text-accent hover:underline"
                          >
                            Wi-Fi Calling page
                          </Link>{" "}
                          lists it in its setup checklist, with the live checks.
                        </>
                      )
                    }
                  />
                  </div>
                  )}
                </li>
                );
              })}
            </ol>
          </Card>
        </div>
      )}
    </Page>
  );
}

/** DNSCard shows what the packet core's own DNS server needs so the core
 * can use this installation's 3GPP names instead of IP addresses. */
function DNSCard({
  dns,
  copied,
  onCopy,
}: {
  dns: CoreDNS;
  copied?: string;
  onCopy: (key: string, text: string) => void;
}) {
  const canAsk = dns.servers.length > 0;
  const [how, setHow] = useState<"delegate" | "forward" | "copy">(
    canAsk ? "delegate" : "copy",
  );
  const [fwd, setFwd] = useState(0);
  const names = (xs: string[]) =>
    xs.map((x, i) => (
      <span key={x}>
        {i > 0 && (i === xs.length - 1 ? " and " : ", ")}
        <span className="mono">{x}</span>
      </span>
    ));
  const parents = [...new Set(dns.parents)];
  return (
    <Card>
      <CardHeader
        title="DNS on the packet core"
        description={`If the core runs its own DNS server, let it resolve ${dns.zone} so its settings can use names (pcscf.${dns.zone}) instead of IP addresses.`}
      />
      <div className="space-y-4 p-4">
        {canAsk ? (
          <p className="text-[12.5px] text-fg-muted">
            EasyIMS answers for{" "}
            <span className="text-fg">{names(dns.zones)}</span> on{" "}
            <span className="mono text-fg">{dns.servers.join(", ")}</span>.
          </p>
        ) : (
          <Callout tone="warn">
            {dns.notes[0]}{" "}
            <Link to="/ims" className="text-accent hover:underline">
              Open IMS setup
            </Link>
          </Callout>
        )}
        <Segmented
          value={how}
          onChange={(v) => setHow(v as typeof how)}
          options={[
            {
              value: "delegate",
              label: "Delegate the zone",
              disabled: !canAsk,
            },
            { value: "forward", label: "Forward the zone", disabled: !canAsk },
            { value: "copy", label: "Copy the records" },
          ]}
        />
        {how === "delegate" && canAsk && (
          <>
            <p className="text-[12.5px] text-fg-muted">
              Recommended when the core's DNS hosts {names(parents)}: add these
              records there and every IMS name is answered by EasyIMS.
            </p>
            <SnippetBlock
              id="dns-delegate"
              title={`Zone ${parents.join(", ")}`}
              text={dns.delegation}
              copied={copied}
              onCopy={onCopy}
            />
          </>
        )}
        {how === "forward" && canAsk && (
          <>
            <p className="text-[12.5px] text-fg-muted">
              When the core's DNS doesn't host {names(parents)}, forward{" "}
              {names(dns.zones)} to EasyIMS.
            </p>
            <Segmented
              value={String(fwd)}
              onChange={(v) => setFwd(Number(v))}
              options={dns.forward.map((f, i) => ({
                value: String(i),
                label: f.server,
              }))}
            />
            {dns.forward[fwd] && (
              <SnippetBlock
                id={`dns-fwd-${fwd}`}
                title={dns.forward[fwd].server}
                file={dns.forward[fwd].file}
                text={dns.forward[fwd].text}
                copied={copied}
                onCopy={onCopy}
              />
            )}
          </>
        )}
        {how === "copy" && (
          <>
            <p className="text-[12.5px] text-fg-muted">
              Only if the core's DNS hosts {names(dns.zones)} itself. You'll
              need to update these by hand when IMS setup changes.
            </p>
            <Table>
              <thead>
                <tr>
                  <Th>Name</Th>
                  <Th>Type</Th>
                  <Th>Value</Th>
                  <Th>Used for</Th>
                </tr>
              </thead>
              <tbody>
                {dns.records.map((r) => (
                  <tr key={r.name + r.type}>
                    <Td className="mono text-[12.5px]">{r.name}</Td>
                    <Td>{r.type}</Td>
                    <Td className="mono text-[12.5px]">{r.value}</Td>
                    <Td className="text-fg-muted">{r.why}</Td>
                  </tr>
                ))}
                {dns.records.length === 0 && (
                  <tr>
                    <Td colSpan={4} className="text-fg-muted">
                      The P-CSCF has no address other hosts can reach yet.
                    </Td>
                  </tr>
                )}
              </tbody>
            </Table>
            {dns.records.length > 0 && (
              <SnippetBlock
                id="dns-records"
                title="As zone-file lines"
                text={dns.records_zone}
                copied={copied}
                onCopy={onCopy}
              />
            )}
          </>
        )}
        {dns.core_names.length > 0 && (
          <div className="space-y-2">
            <h4 className="text-[13px] font-semibold">
              Names EasyIMS uses for the core
            </h4>
            <Table>
              <thead>
                <tr>
                  <Th>Name</Th>
                  <Th>Type</Th>
                  <Th>Address</Th>
                  <Th>Function</Th>
                </tr>
              </thead>
              <tbody>
                {dns.core_names.map((r) => (
                  <tr key={r.name}>
                    <Td className="mono text-[12.5px]">{r.name}</Td>
                    <Td>{r.type}</Td>
                    <Td className="mono text-[12.5px]">{r.value}</Td>
                    <Td className="text-fg-muted">{r.why}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        )}
        <ul className="list-disc space-y-1 pl-5 text-[12.5px] text-fg-muted">
          {dns.notes.slice(canAsk ? 0 : 1).map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      </div>
    </Card>
  );
}
