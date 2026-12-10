import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  CheckCircle2,
  CircleAlert,
  CircleX,
  Copy,
  Download,
  MinusCircle,
  Play,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative } from "@/lib/utils";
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
} from "@/components/ui";

type State = Schemas["CoreState"];
type Profile = Schemas["CoreProfile"];
type Check = Schemas["CoreCheck"];

const statusText = {
  ready: { tone: "ok", label: "Ready" },
  degraded: { tone: "warn", label: "Ready, QoS degraded" },
  not_ready: { tone: "err", label: "Not ready" },
} as const;

function ResultIcon({ r }: { r: Check["result"] }) {
  if (r === "pass") return <CheckCircle2 className="size-4 shrink-0 text-ok" />;
  if (r === "warn")
    return <CircleAlert className="size-4 shrink-0 text-warn" />;
  if (r === "fail") return <CircleX className="size-4 shrink-0 text-err" />;
  return <MinusCircle className="size-4 shrink-0 text-fg-subtle" />;
}

function copy(text: string) {
  void navigator.clipboard?.writeText(text);
}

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
    mutationFn: (p: {
      core: Profile["core"];
      version: Profile["version"];
      volte: boolean;
      vonr: boolean;
      acks: string[];
    }) => unwrap(api.PUT("/packet-core/profile", { body: p })),
    onSuccess: (d) => qc.setQueryData(["packet-core"], d),
  });
  const checks = useMutation({
    mutationFn: () => unwrap(api.POST("/packet-core/checks")),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["packet-core"] }),
  });
  const [copied, setCopied] = useState<string>();

  const d: State | undefined = st.data;
  const result = checks.data ?? d?.checks;
  const update = (patch: Partial<Profile> & { acks?: string[] }) => {
    if (!d) return;
    const p = d.profile;
    save.mutate({
      core: patch.core ?? p.core,
      version: patch.version ?? p.version,
      volte: patch.volte ?? p.volte,
      vonr: patch.vonr ?? p.vonr,
      acks: patch.acks ?? Object.keys(p.acks ?? {}),
    });
  };
  const doCopy = (key: string, text: string) => {
    copy(text);
    setCopied(key);
    setTimeout(() => setCopied(undefined), 1500);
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
      />
      <ErrorBox error={st.error ?? save.error ?? checks.error} />
      {st.isPending && <Spinner />}
      {d && (
        <div className="grid gap-5 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.35fr)]">
          <div className="space-y-5">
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
                <div className="flex gap-6">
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
                    <Link to="/network" className="text-accent hover:underline">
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
                                {
                                  core: d.profile.core,
                                  version: d.profile.version,
                                  volte: d.profile.volte,
                                  vonr: d.profile.vonr,
                                  acks: next,
                                },
                                { onSuccess: () => checks.mutate() },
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
                placeholder. Add it in Network → Firewall → UE pools.
              </Callout>
            )}
            <ol className="divide-y divide-line">
              {d.sheet.map((r) => (
                <li key={r.id} className="space-y-2 px-4 py-4">
                  <div className="flex items-baseline gap-2">
                    <span className="text-[12px] font-semibold tabular-nums text-fg-subtle">
                      {r.id}
                    </span>
                    <h4 className="text-[13.5px] font-semibold">{r.title}</h4>
                  </div>
                  <p className="text-[12.5px] text-fg-muted">
                    <Badge tone="neutral" className="mr-2">
                      {r.needed_for}
                    </Badge>
                    {r.why}
                  </p>
                  {r.snippets.map((s, i) => (
                    <div
                      key={i}
                      className="overflow-hidden rounded-md border border-line"
                    >
                      <div className="flex items-center justify-between gap-2 border-b border-line bg-surface-2 px-3 py-1.5">
                        <span className="text-[12px]">
                          {s.title}
                          {s.file && (
                            <span className="mono ml-2 text-fg-muted">
                              {s.file}
                            </span>
                          )}
                        </span>
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => doCopy(`${r.id}-${i}`, s.text)}
                        >
                          <Copy className="size-3.5" />
                          {copied === `${r.id}-${i}` ? "Copied" : "Copy"}
                        </Button>
                      </div>
                      <pre className="mono overflow-x-auto bg-surface px-3 py-2 text-[12px] leading-relaxed">
                        {s.text}
                      </pre>
                    </div>
                  ))}
                  {r.notes.length > 0 && (
                    <ul className="list-disc space-y-1 pl-5 text-[12.5px] text-fg-muted">
                      {r.notes.map((n) => (
                        <li key={n}>{n}</li>
                      ))}
                    </ul>
                  )}
                </li>
              ))}
            </ol>
          </Card>
        </div>
      )}
    </Page>
  );
}
