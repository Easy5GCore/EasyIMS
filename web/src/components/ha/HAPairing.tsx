import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Copy, KeyRound, Link2, Play, RefreshCw, ShieldCheck, X } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtTime } from "@/lib/utils";
import {
  ADDR_KEYS,
  STAGE_TEXT,
  blockingCheck,
  countdown,
  fingerprintsMatch,
  formatCode,
  liveJoin,
  normCode,
  normFingerprint,
  offerStateText,
  pairFormErrors,
  type AddrSet,
  type PairForm,
} from "@/lib/hapage";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Segmented, Spinner, Tip } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { HelpLabel, useNow } from "@/components/ha/HAStatus";
import { Code } from "@/components/ha/HAActions";
import { PRODUCT, ProgressSteps, useHAPairing, type HAPairing } from "@/components/ha/shared";

type Session = Schemas["HAPairSession"];
type Offer = Schemas["HAOffer"];
type Local = Schemas["HALocal"];

const LABELS: Record<keyof AddrSet, string> = { management: "Management", transit: "Transit", loopback: "Loopback (router ID)", link: "Pair link address" };

function CopyButton({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <Tip content={done ? "Copied" : `Copy ${label}`}>
      <Button
        size="icon"
        variant="ghost"
        aria-label={`Copy ${label}`}
        onClick={() => {
          void navigator.clipboard?.writeText(text).then(() => {
            setDone(true);
            setTimeout(() => setDone(false), 1500);
          });
        }}
      >
        <Copy className="size-3.5" />
      </Button>
    </Tip>
  );
}

/** Fingerprint shows a SHA-256 fingerprint in two readable lines. */
export function Fingerprint({ fp }: { fp: string }) {
  const n = normFingerprint(fp) || fp;
  const parts = n.split(":");
  const half = Math.ceil(parts.length / 2);
  return (
    <span className="mono inline-block text-[12px] leading-5 break-all">
      {parts.slice(0, half).join(":")}
      <br />
      {parts.slice(half).join(":")}
    </span>
  );
}

function Value({ label, help, children }: { label: string; help?: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <div className="text-[12px] text-fg-muted">
        <HelpLabel label={label} help={help} />
      </div>
      <div className="mt-0.5 flex min-w-0 items-start gap-1">{children}</div>
    </div>
  );
}

/**
 * HAPairingTab pairs two nodes from the web UI. On a single node: "Make a
 * pair" (this node becomes node a) or "Join a pair as standby" (this node,
 * freshly installed, becomes node b). On the active node of a pair: replace a
 * failed peer. A running or failed session shows its progress on both sides
 * and resumes from where it stopped.
 */
export function HAPairingTab({ paired, role, mode: initial }: { paired: boolean; role: string; mode?: "make" | "join" }) {
  const q = useHAPairing(2_000);
  // The chosen side; until a choice, an open join code shows the joining side.
  const [chosen, setMode] = useState<"make" | "join" | undefined>(initial);
  if (!q.data) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  const p = q.data;
  const joining = !!p.offer || liveJoin(p.join) !== "";
  const mode = chosen ?? (joining ? "join" : "make");
  return (
    <SystemTabStack>
      {p.session && <SessionView session={p.session} />}
      {!p.session && !paired && (
        <>
          <div className="flex justify-center">
            <Segmented
              value={mode}
              onChange={setMode}
              options={[
                { value: "make", label: "Make a pair (this node is node a)" },
                { value: "join", label: "Join a pair as standby (node b)" },
              ]}
            />
          </div>
          {mode === "make" ? <MakePair local={p.local} mode="pair" /> : <JoinPanel p={p} />}
        </>
      )}
      {!p.session && paired && role === "active" && <MakePair local={p.local} mode="replace" />}
      {!p.session && paired && role !== "active" && <Callout tone="info">This node is part of a pair. Pairing actions run on the active node.</Callout>}
      <Card>
        <CardHeader title="From the command line" description="The same steps without the web UI, as root on each node (see the guide)." />
        <div className="space-y-1.5 px-4 py-3 text-[12px] text-fg-muted">
          <div>
            1. Node b: <Code>{`${PRODUCT.agent} ha keygen`}</Code>
          </div>
          <div>
            2. Node a: <Code>{`${PRODUCT.agent} ha adopt --dry-run ...`}</Code> then without <Code>--dry-run</Code>
          </div>
          <div>
            3. Node a: <Code>{`${PRODUCT.agent} ha bundle --out pair.yaml`}</Code>; copy it to node b with scp, then delete it
          </div>
          <div>
            4. Node b: <Code>{`${PRODUCT.agent} ha join --bundle pair.yaml`}</Code>
          </div>
        </div>
      </Card>
    </SystemTabStack>
  );
}

/* ------------------------------------------------------------ joining side */

function JoinPanel({ p }: { p: HAPairing }) {
  const qc = useQueryClient();
  const can = useCan();
  const write = can("ha.write");
  const now = useNow();
  const [code, setCode] = useState<{ id: string; code: string } | null>(null);
  const make = useMutation({
    mutationFn: () => unwrap(api.POST("/ha/pairing/offer")),
    onSuccess: (o) => {
      setCode({ id: o.id, code: o.code ?? "" });
      void qc.invalidateQueries({ queryKey: ["ha-pairing"] });
    },
  });
  const cancel = useMutation({
    mutationFn: () => unwrap(api.DELETE("/ha/pairing/offer")),
    onSuccess: () => {
      setCode(null);
      void qc.invalidateQueries({ queryKey: ["ha-pairing"] });
    },
  });
  const o: Offer | undefined = p.offer;
  const st = o ? offerStateText(o.state) : null;
  const live = o && (o.state === "waiting" || o.state === "contacted");
  const shown = code && o && code.id === o.id && live ? code.code : "";
  const fp = o?.fingerprint || p.local.fingerprint;
  const wg = o?.wireguard_public_key || p.local.wireguard_public_key;
  const joinRunning = liveJoin(p.join) !== "";
  return (
    <>
      <Card>
        <CardHeader
          title="Join a pair as standby"
          description="For a freshly installed node: it becomes node b, the standby of the node the pair is made from. Its own configuration and data are replaced by the pair's."
          actions={o && st ? <Badge tone={st.tone}>{st.text}</Badge> : undefined}
        />
        <div className="space-y-4 px-4 py-3 text-[13px]">
          <div className="grid gap-4 sm:grid-cols-2">
            <Value label="This node's certificate fingerprint (SHA-256)" help="fingerprint">
              {fp ? <Fingerprint fp={fp} /> : <span className="text-fg-muted">no HTTPS certificate</span>}
              {fp && <CopyButton text={fp} label="the fingerprint" />}
            </Value>
            <Value label="This node's WireGuard public key" help="identity.wireguard_public_key">
              {wg ? <span className="mono text-[12px] break-all">{wg}</span> : <span className="text-fg-muted">made with the join code</span>}
              {wg && <CopyButton text={wg} label="the WireGuard key" />}
            </Value>
          </div>
          {shown ? (
            <div className="rounded-lg border-2 border-accent/50 bg-accent-soft/40 p-4 text-center">
              <div className="text-[12px] text-fg-muted">
                <HelpLabel label="One-time join code" help="code" />
              </div>
              <div className="mono mt-1 text-xl font-semibold tracking-wider break-all sm:text-2xl">{formatCode(shown)}</div>
              <div className="mt-1 text-[12px] text-fg-muted">
                Expires in <span className="mono">{countdown(o!.expires, now)}</span> · shown once: enter it on the other node's Pairing tab
              </div>
              <div className="mt-2 flex justify-center">
                <CopyButton text={formatCode(shown)} label="the code" />
              </div>
            </div>
          ) : o && live ? (
            <Callout tone="info">
              A join code is open (expires in <span className="mono">{countdown(o.expires, now)}</span>). It was shown once when it was made; make a new one if it is
              lost.
            </Callout>
          ) : null}
          {o?.hello_from && (
            <p>
              Contacted by <span className="mono">{o.hello_from.hostname}</span> ({o.hello_from.management || "?"}) at {fmtTime(o.hello_at)}.
            </p>
          )}
          {o && o.failures > 0 && <Callout tone="warn">{o.failures} wrong attempt{o.failures > 1 ? "s" : ""} with this code (five burn it).</Callout>}
          <ul className="list-disc space-y-0.5 pl-5 text-[12px] text-fg-muted">
            <li>On the node the pair is made from, open High availability › Pairing › Make a pair and enter this node's address, the fingerprint above and the code.</li>
            <li>Compare the fingerprint there with the one here, character by character: it is what keeps a third machine out.</li>
            <li>The code never crosses the network; it is valid 15 minutes, once, and burnt after five wrong attempts.</li>
          </ul>
          {write && !joinRunning && (
            <div className="flex flex-wrap gap-2">
              <Button variant="primary" loading={make.isPending} onClick={() => make.mutate()}>
                <KeyRound className="size-3.5" /> {o && live ? "Make a new code" : "Make a join code"}
              </Button>
              {o && (
                <Button variant="outline" loading={cancel.isPending} onClick={() => cancel.mutate()}>
                  <X className="size-3.5" /> Cancel the code
                </Button>
              )}
            </div>
          )}
          <ErrorBox error={make.error ?? cancel.error} />
        </div>
      </Card>
      {p.join && liveJoin(p.join) !== "" && (
        <Card>
          <CardHeader
            title="Joining the pair"
            description="The steps of ha join on this node. Its web UI restarts into the standby page at the end; the node the pair was made from follows the join too."
          />
          <div className="px-4 py-3">
            <ProgressSteps progress={p.join} />
            {p.join.state === "failed" && <p className="mt-2 text-[13px] text-fg-muted">Resume it from the other node's Pairing tab (Retry): the join runs again from where it stopped.</p>}
          </div>
        </Card>
      )}
    </>
  );
}

/* ------------------------------------------------------------ making side */

const emptyAddr = (): AddrSet => ({ management: "", transit: "", loopback: "", link: "" });

function AddrFields({ side, value, onChange, errors, interfaces }: { side: "own" | "peer"; value: AddrSet; onChange: (v: AddrSet) => void; errors: Record<string, string>; interfaces?: Local["interfaces"] }) {
  const listId = `ha-${side}-addrs`;
  return (
    <div className="grid gap-3 sm:grid-cols-2">
      {ADDR_KEYS.map((k) => (
        <Field key={k} label={LABELS[k]} error={errors[`${side}.${k}`]}>
          <div className="flex items-center gap-1">
            <Input className="mono" value={value[k]} list={interfaces ? listId : undefined} onChange={(e) => onChange({ ...value, [k]: e.target.value })} />
            <HelpLabel label="" help={`${side}.${k}`} />
          </div>
        </Field>
      ))}
      {interfaces && (
        <datalist id={listId}>
          {interfaces.flatMap((i) => (i.addresses ?? []).map((a) => <option key={`${i.name}-${a}`} value={a}>{`${a} (${i.name})`}</option>))}
        </datalist>
      )}
    </div>
  );
}

function MakePair({ local, mode }: { local: Local; mode: "pair" | "replace" }) {
  const qc = useQueryClient();
  const can = useCan();
  const write = can("ha.write");
  const [step, setStep] = useState(0);
  const [f, setF] = useState<PairForm>(() => ({
    peer_address: "",
    fingerprint: "",
    code: "",
    upstream_rid: "",
    own: { ...emptyAddr(), management: local.management },
    peer: emptyAddr(),
  }));
  useEffect(() => {
    // The joining node's management address defaults to the one typed.
    const host = f.peer_address.trim();
    if (mode === "pair" && host && !f.peer.management) setF((x) => ({ ...x, peer: { ...x.peer, management: host } }));
  }, [step]);
  const errors = useMemo(() => pairFormErrors(f, mode), [f, mode]);
  const cert = useMutation({
    mutationFn: () => unwrap(api.GET("/ha/pairing/peer-certificate", { params: { query: { address: f.peer_address.trim() } } })),
  });
  const read = cert.data?.fingerprint ?? "";
  const typedOk = !!normFingerprint(f.fingerprint);
  const matches = read && typedOk ? fingerprintsMatch(read, f.fingerprint) : null;
  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/ha/pairing/session", {
          body: {
            mode,
            peer_address: f.peer_address.trim(),
            fingerprint: normFingerprint(f.fingerprint),
            code: normCode(f.code),
            ...(mode === "pair"
              ? {
                  upstream_rid: f.upstream_rid.trim(),
                  own: { id: "", hostname: "", ...trimAll(f.own) },
                  peer: { id: "", hostname: "", ...trimAll(f.peer) },
                }
              : {}),
          },
        }),
      ),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["ha-pairing"] }),
  });
  const step1Ok = !errors.peer_address && !errors.fingerprint && !errors.code && matches !== false;
  const step2Ok = mode === "replace" || Object.keys(errors).length === 0;
  const steps = mode === "pair" ? ["The joining node", "Addresses", "Check"] : ["The replacement node", "Check"];
  const last = steps.length - 1;
  return (
    <Card>
      <CardHeader
        title={mode === "pair" ? "Make a pair" : "Replace the failed peer"}
        description={
          mode === "pair"
            ? `This node becomes node a and keeps serving; the joining node becomes its standby. Nothing changes until you confirm the checked plan.`
            : `A freshly installed node takes the failed node's place, addresses and identity. This node keeps serving; power the failed node off first.`
        }
      />
      <div className="border-b border-line px-4 py-2">
        <ol className="flex flex-wrap gap-x-4 gap-y-1 text-[12px]">
          {steps.map((s, i) => (
            <li key={s} className={i === step ? "font-semibold text-fg" : "text-fg-muted"}>
              {i + 1}. {s}
            </li>
          ))}
        </ol>
      </div>
      <div className="space-y-4 px-4 py-4 text-[13px]">
        {step === 0 && (
          <>
            <p className="text-fg-muted">
              On the joining node: High availability › Pairing › Join a pair as standby › Make a join code. It shows its fingerprint and the code.
            </p>
            <Field label="The joining node's management address" error={f.peer_address ? errors.peer_address : undefined} hint="Its IPv4 address. The node connects on this product's web UI port, for the TLS handshake only.">
              <div className="flex gap-2">
                <Input className="mono" value={f.peer_address} placeholder="198.51.100.11" onChange={(e) => setF({ ...f, peer_address: e.target.value })} />
                <Button variant="outline" disabled={!f.peer_address.trim() || !!errors.peer_address} loading={cert.isPending} onClick={() => cert.mutate()}>
                  <ShieldCheck className="size-3.5" /> Read its certificate
                </Button>
              </div>
            </Field>
            <ErrorBox error={cert.error} />
            {read && (
              <div className="rounded-md border border-line p-3">
                <div className="text-[12px] text-fg-muted">
                  Fingerprint of the certificate at {f.peer_address.trim()} ({cert.data?.subject || "no subject"}):
                </div>
                <Fingerprint fp={read} />
              </div>
            )}
            <Field label="Fingerprint shown on the joining node" error={f.fingerprint ? errors.fingerprint : undefined} hint={<HelpLabel label="Paste it from the joining node's page, then compare." help="fingerprint" />}>
              <Input className="mono" value={f.fingerprint} onChange={(e) => setF({ ...f, fingerprint: e.target.value })} />
            </Field>
            {matches === true && <Callout tone="ok">The certificate at that address has the fingerprint the joining node shows.</Callout>}
            {matches === false && (
              <Callout tone="err">
                The certificate at that address does not have the fingerprint the joining node shows. Do not go on: another machine may answer at that address.
              </Callout>
            )}
            <Field label="Join code" error={f.code ? errors.code : undefined} hint={<HelpLabel label="20 letters and digits; dashes optional." help="code" />}>
              <Input className="mono tracking-wider" value={f.code} autoComplete="off" onChange={(e) => setF({ ...f, code: e.target.value })} />
            </Field>
          </>
        )}
        {mode === "pair" && step === 1 && (
          <>
            <Field label="Upstream router ID" error={f.upstream_rid ? errors.upstream_rid : undefined} hint={<HelpLabel label="The router both nodes attach to." help="upstream_rid" />}>
              <Input className="mono" value={f.upstream_rid} placeholder="198.51.100.1" onChange={(e) => setF({ ...f, upstream_rid: e.target.value })} />
            </Field>
            <div>
              <div className="mb-2 font-medium">This node (node a)</div>
              <AddrFields side="own" value={f.own} onChange={(v) => setF({ ...f, own: v })} errors={errors} interfaces={local.interfaces} />
            </div>
            <div>
              <div className="mb-2 font-medium">The joining node (node b)</div>
              <AddrFields side="peer" value={f.peer} onChange={(v) => setF({ ...f, peer: v })} errors={errors} />
            </div>
          </>
        )}
        {step === last && (
          <>
            <p>
              The check greets the joining node over HTTPS pinned to the fingerprint, proves the code without sending it, compares product, version and interfaces,
              and runs every step as a dry run. Nothing changes on either node.
            </p>
            <dl className="grid gap-x-4 gap-y-1 text-[12px] sm:grid-cols-[10rem_1fr]">
              <dt className="text-fg-muted">Joining node</dt>
              <dd className="mono">{f.peer_address}</dd>
              <dt className="text-fg-muted">Fingerprint</dt>
              <dd>
                <Fingerprint fp={f.fingerprint} />
              </dd>
              {mode === "pair" && (
                <>
                  <dt className="text-fg-muted">Upstream router</dt>
                  <dd className="mono">{f.upstream_rid}</dd>
                </>
              )}
            </dl>
            <ErrorBox error={start.error} />
          </>
        )}
        {write ? (
          <div className="flex flex-wrap justify-between gap-2 border-t border-line pt-3">
            <Button variant="outline" disabled={step === 0} onClick={() => setStep(step - 1)}>
              Back
            </Button>
            {step < last ? (
              <Button variant="primary" disabled={(step === 0 && !step1Ok) || (step === 1 && !step2Ok)} onClick={() => setStep(step + 1)}>
                Next
              </Button>
            ) : (
              <Button variant="primary" loading={start.isPending} disabled={!step1Ok || !step2Ok} onClick={() => start.mutate()}>
                <Link2 className="size-3.5" /> Check the pairing
              </Button>
            )}
          </div>
        ) : (
          <p className="text-fg-muted">Pairing needs the ha.write permission (admin role).</p>
        )}
      </div>
    </Card>
  );
}

function trimAll(a: AddrSet): AddrSet {
  return { management: a.management.trim(), transit: a.transit.trim(), loopback: a.loopback.trim(), link: a.link.trim() };
}

/* ------------------------------------------------------------ session */

function SessionView({ session: s }: { session: Session }) {
  const qc = useQueryClient();
  const can = useCan();
  const write = can("ha.write");
  const [confirm, setConfirm] = useState(false);
  const done = () => void qc.invalidateQueries({ queryKey: ["ha-pairing"] });
  const run = useMutation({ mutationFn: () => unwrap(api.POST("/ha/pairing/session/confirm")), onSuccess: done });
  const retry = useMutation({ mutationFn: () => unwrap(api.POST("/ha/pairing/session/retry")), onSuccess: done });
  const cancel = useMutation({ mutationFn: () => unwrap(api.DELETE("/ha/pairing/session")), onSuccess: done });
  const block = blockingCheck(s.checks);
  const title = s.mode === "replace" ? "Replacing the failed peer" : "Making the pair";
  const phaseTone = s.phase === "done" ? "ok" : s.phase === "failed" ? "err" : s.phase === "running" ? "info" : "neutral";
  return (
    <>
      <Card>
        <CardHeader
          title={title}
          description={
            <>
              With <span className="mono">{s.peer.hostname || s.peer_address}</span> at <span className="mono">{s.peer_address}</span>
              {s.peer.version ? ` (${s.peer.product} ${s.peer.version})` : ""}.
            </>
          }
          actions={<Badge tone={phaseTone}>{s.phase === "checked" ? "checked, not started" : s.phase}</Badge>}
        />
        <div className="space-y-4 px-4 py-3 text-[13px]">
          {s.phase === "running" && s.stage && <p>Now: {STAGE_TEXT[s.stage] ?? s.stage}.</p>}
          {s.phase === "failed" && (
            <Callout tone="err">
              Stopped while {STAGE_TEXT[s.stage ?? ""] ?? s.stage}: {s.error}. Fix the cause and retry: it goes on from there, and each step is safe to run again.
            </Callout>
          )}
          {s.phase === "done" && (
            <Callout tone="ok">
              The pair is made: Node {s.peer_identity.id.toUpperCase()} is the standby. Its page now shows the standby page. Overview shows both nodes within a few seconds.
            </Callout>
          )}
          {s.phase === "checked" && (
            <div>
              <div className="mb-1.5 font-medium">Pre-checks</div>
              <ul className="space-y-1">
                {s.checks.map((c) => (
                  <li key={c.name} className="flex gap-2">
                    <Badge tone={c.ok ? "ok" : c.warning ? "warn" : "err"}>{c.ok ? "ok" : c.warning ? "warning" : "failed"}</Badge>
                    <span className="min-w-0">
                      {c.name}
                      {c.detail && <span className="block text-[12px] break-words text-fg-muted">{c.detail}</span>}
                    </span>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {s.phase === "checked" && <ProgressSteps progress={s.plan} title="What will run (dry run)" />}
          {s.phase !== "checked" && s.local && <ProgressSteps progress={s.local} title="On this node" />}
          {s.phase !== "checked" && s.remote && <ProgressSteps progress={s.remote} title={`On Node ${s.peer_identity.id.toUpperCase()} (the joining node)`} compact />}
          <ErrorBox error={run.error ?? retry.error ?? cancel.error} />
          {write && (
            <div className="flex flex-wrap gap-2 border-t border-line pt-3">
              {s.phase === "checked" && (
                <Tip content={block ? `${block.name}: ${block.detail ?? ""}` : "Run the checked plan"}>
                  <span>
                    <Button variant="primary" disabled={!!block} onClick={() => setConfirm(true)}>
                      <Play className="size-3.5" /> Start
                    </Button>
                  </span>
                </Tip>
              )}
              {s.phase === "failed" && (
                <Button variant="primary" loading={retry.isPending} onClick={() => retry.mutate()}>
                  <RefreshCw className="size-3.5" /> Retry
                </Button>
              )}
              {s.phase !== "running" && (
                <Button variant="outline" loading={cancel.isPending} onClick={() => cancel.mutate()}>
                  {s.phase === "done" ? "Close" : "Cancel"}
                </Button>
              )}
            </div>
          )}
        </div>
      </Card>
      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title={s.mode === "replace" ? "Replace the failed peer?" : "Make the pair?"}
        confirmLabel="Start"
        loading={run.isPending}
        onConfirm={() => run.mutate(undefined, { onSuccess: () => setConfirm(false) })}
      >
        <p>
          This node keeps serving: registrations and calls stay up. It {s.mode === "replace" ? "points the pair link at the replacement" : "becomes node a (adopt) and redeploys the IMS for the pair"}, then
          sends the pair bundle to <span className="mono">{s.peer_address}</span>, sealed with the join code. That node's configuration and data are replaced by the
          pair's and it becomes the standby.
        </p>
        <p className="mt-2 text-fg-muted">If a step fails, the pairing stops there and Retry goes on from it.</p>
      </Confirm>
    </>
  );
}
