import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Copy, ExternalLink, KeyRound, Link2, RefreshCw, Trash2, Unlink } from "lucide-react";
import { api, errorMessage } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { CODE_STATE_LABELS, codeTimeLeft, managerUrl, type OwnerCodeInfo, type OwnerNewCode } from "@/lib/owner";
import { Page } from "@/components/layout/AppShell";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, PageHeader, Spinner } from "@/components/ui";
import { ownerKey, useOwner } from "@/components/owner/useOwner";

function useNow(every = 1000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), every);
    return () => clearInterval(t);
  }, [every]);
  return now;
}

/** Facts is a list of "Label: Value" lines. */
function Facts({ items }: { items: [string, React.ReactNode][] }) {
  return (
    <dl className="grid gap-x-4 gap-y-1.5 px-4 py-3 text-sm sm:grid-cols-[11rem_1fr]">
      {items.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-fg-muted">{k}:</dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

function problemOf(error: unknown, status: number): string {
  const e = error as { detail?: string; title?: string } | undefined;
  return e?.detail || e?.title || `HTTP ${status}`;
}

function CodeFacts({ c }: { c: OwnerCodeInfo }) {
  const left = codeTimeLeft(c, useNow());
  const st = CODE_STATE_LABELS[c.state];
  return (
    <Facts
      items={[
        [
          "State",
          <span key="s" className="inline-flex items-center gap-2">
            <Badge tone={st.tone}>{st.label}</Badge>
            {left && <span className="text-fg-muted">{left}</span>}
          </span>,
        ],
        ["Address", <span key="a" className="mono">{c.address}</span>],
        ["Certificate", <span key="f" className="mono text-[12px] break-all">{c.fingerprint}</span>],
        ["Made", <span key="m" title={fmtTime(c.created_at)}>{fmtRelative(c.created_at)}{c.created_by ? ` by ${c.created_by}` : ""}</span>],
        ...(c.contacted_by ? [["Contacted By", <span key="c">EasyManager {c.contacted_by.name}</span>] as [string, React.ReactNode]] : []),
        ...(c.failures ? [["Wrong Attempts", `${c.failures} of 5`] as [string, React.ReactNode]] : []),
      ]}
    />
  );
}

/** The owner code: made here, pasted into EasyManager, shown once. */
function CodeCard({ code }: { code?: OwnerCodeInfo }) {
  const qc = useQueryClient();
  const can = useCan();
  const [made, setMade] = useState<OwnerNewCode>();
  const [address, setAddress] = useState("");
  const [askAddress, setAskAddress] = useState(false);
  const [revoking, setRevoking] = useState(false);
  const refresh = () => void qc.invalidateQueries({ queryKey: ownerKey });
  const make = useMutation({
    mutationFn: async () => {
      const r = await api.POST("/owner/code", { body: address.trim() ? { address: address.trim() } : {} });
      if (!r.response.ok || !r.data) {
        if ((r.error as { code?: string } | undefined)?.code === "owner.address_needed") setAskAddress(true);
        throw new Error(problemOf(r.error, r.response.status));
      }
      return r.data;
    },
    onSuccess: (c) => {
      setMade(c);
      setAskAddress(false);
    },
    onSettled: refresh,
  });
  const revoke = useMutation({
    mutationFn: async () => {
      const r = await api.DELETE("/owner/code");
      if (!r.response.ok) throw new Error(problemOf(r.error, r.response.status));
    },
    onSuccess: () => {
      setMade(undefined);
      setRevoking(false);
      toast.success("The owner code is revoked.");
    },
    onError: (e) => toast.error(`Revoking failed: ${e.message}`),
    onSettled: refresh,
  });
  const live = code ?? made?.info;
  const open = live?.state === "waiting" || live?.state === "contacted";
  const shown = made && live?.id === made.info.id && open ? made.code : "";
  const manage = can("users.manage");
  return (
    <Card>
      <CardHeader
        title="Owner code"
        description="Give this node to an EasyManager: make a code here and paste it into EasyManager's Adopt and Own page. The code names this node's address and certificate and works once, for an hour."
      />
      {shown ? (
        <div className="space-y-2 px-4 pt-3">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12.5px] font-medium">Paste this into EasyManager. It is shown only now.</span>
            <Button
              size="sm"
              variant="outline"
              onClick={() => void navigator.clipboard?.writeText(shown).then(() => toast.success("Code copied"))}
            >
              <Copy className="size-3.5" /> Copy code
            </Button>
          </div>
          <pre className="mono rounded-md border border-line bg-surface-2 px-3 py-2 text-[12.5px] leading-relaxed break-all whitespace-pre-wrap select-all">{shown}</pre>
        </div>
      ) : (
        <p className="px-4 pt-3 text-[12.5px] text-fg-muted">
          {live ? "A code is shown only when it is made. Lost it? Make a new one: it replaces this one." : "No code yet."}
        </p>
      )}
      {live && <CodeFacts c={live} />}
      {askAddress && (
        <div className="px-4 pb-1">
          <Field label="Management Address" hint="The address EasyManager reaches this node on (this page came in on a loopback address).">
            <Input value={address} onChange={(e) => setAddress(e.target.value)} placeholder="192.0.2.10" className="mono max-w-64" />
          </Field>
        </div>
      )}
      <ErrorBox error={make.error} className="mx-4 mb-2" />
      <div className="flex flex-wrap items-center gap-2 border-t border-line px-4 py-3">
        <Button variant={live ? "outline" : "primary"} size="sm" loading={make.isPending} disabled={!manage} onClick={() => make.mutate()}>
          {live ? <RefreshCw className="size-3.5" /> : <KeyRound className="size-3.5" />} {live ? "New Code" : "Make Owner Code"}
        </Button>
        {!askAddress && (
          <Button variant="ghost" size="sm" disabled={!manage} onClick={() => setAskAddress(true)}>
            Other Address
          </Button>
        )}
        {open && (
          <Button variant="ghost" size="sm" disabled={!manage} onClick={() => setRevoking(true)}>
            <Trash2 className="size-3.5" /> Revoke
          </Button>
        )}
        {!manage && <span className="text-xs text-fg-muted">Making a code needs the users.manage permission.</span>}
      </div>
      <Confirm open={revoking} onOpenChange={setRevoking} title="Revoke the owner code?" confirmLabel="Revoke" danger loading={revoke.isPending} onConfirm={() => revoke.mutate()}>
        The code stops working at once. EasyManager can't claim this node with it.
      </Confirm>
    </Card>
  );
}

/** The owner record and Release. */
function OwnedCard() {
  const qc = useQueryClient();
  const can = useCan();
  const { data: me } = useMe();
  const st = useOwner().data;
  const [releasing, setReleasing] = useState(false);
  const release = useMutation({
    mutationFn: async () => {
      const r = await api.POST("/owner/release");
      if (!r.response.ok) throw new Error(problemOf(r.error, r.response.status));
    },
    onSuccess: () => {
      setReleasing(false);
      toast.success("Released: this node runs standalone, every setting stays.");
    },
    onError: (e) => toast.error(`Release failed: ${errorMessage(e)}`),
    onSettled: () => void qc.invalidateQueries({ queryKey: ownerKey }),
  });
  const o = st?.owner;
  if (!o) return null;
  const url = managerUrl(o);
  const canRelease = can("users.manage") && !me?.via_owner;
  return (
    <Card>
      <CardHeader
        title={`Managed by EasyManager: ${o.name}`}
        description="Its configuration is changed in EasyManager. Subscribers, local users, alert acknowledgement, maintenance and the diagnostic tools stay here."
        actions={
          url ? (
            <a href={url} target="_blank" rel="noopener noreferrer">
              <Button size="sm" variant="primary">
                <ExternalLink className="size-3.5" /> Open EasyManager
              </Button>
            </a>
          ) : undefined
        }
      />
      <Facts
        items={[
          ["Name", o.name],
          ["Version", o.version || "—"],
          ["URL", url ? <a key="u" href={url} target="_blank" rel="noopener noreferrer" className="text-accent hover:underline">{url}</a> : "Not set yet (EasyManager sets it)"],
          ...((o.management || o.transit || o.address
            ? [["Addresses", <span key="ip" className="mono">{[o.address && `address ${o.address}`, o.management && `management ${o.management}`, o.transit && `transit ${o.transit}`].filter(Boolean).join(", ")}</span>]]
            : []) as [string, React.ReactNode][]),
          ["Instance", <span key="i" className="mono text-[12px]">{o.instance_id}</span>],
          ["Nodes", <ul key="n" className="space-y-0.5">{(o.nodes ?? []).map((n) => <li key={n.url}><span className="mono">{n.url}</span> <span className="text-fg-muted">{n.name}</span></li>)}</ul>],
          ["Caller Addresses", (o.caller_addresses ?? []).length ? <span key="c" className="mono">{o.caller_addresses.join(", ")}</span> : "Anywhere"],
          ["Claimed", <span key="t" title={fmtTime(o.claimed_at)}>{fmtRelative(o.claimed_at)} from {o.claimed_from}</span>],
          ["Service Account", <span key="a" className="mono">{o.account}</span>],
          ["Owner Token", <span key="p" className="mono">eims_{o.token_prefix}_…</span>],
          ["Owned Areas", (st?.areas ?? []).join(", ")],
        ]}
      />
      <div className="flex flex-wrap items-center gap-2 border-t border-line px-4 py-3">
        <Button variant="danger" size="sm" disabled={!canRelease} onClick={() => setReleasing(true)}>
          <Unlink className="size-3.5" /> Release
        </Button>
        <span className="text-xs text-fg-muted">
          {canRelease ? "Ends the ownership; every setting stays." : "Release needs a local administrator (users.manage), signed in here."}
        </span>
      </div>
      <Confirm open={releasing} onOpenChange={setReleasing} title="Release this node from EasyManager?" confirmLabel="Release" danger loading={release.isPending} onConfirm={() => release.mutate()}>
        <p>
          EasyManager {o.name} stops owning this node: its owner account and token are deleted and its pages here become editable again. Every
          setting stays as it is. EasyManager has to claim the node again to manage it.
        </p>
      </Confirm>
    </Card>
  );
}

export function OwnerPage() {
  const { data: st, isLoading, error } = useOwner();
  return (
    <Page>
      <PageHeader
        icon={<Link2 className="size-4.5" />}
        title="Owner"
        description="An EasyManager can own this node: it then changes the configuration for the whole stack, and this node's own pages are read-only."
      />
      {isLoading ? (
        <Spinner className="m-6" />
      ) : (
        <div className="space-y-4">
          <ErrorBox error={error} />
          {st?.owned ? <OwnedCard /> : (
            <Callout tone="neutral" title="Standalone">
              No EasyManager owns this node: every page here is editable.
            </Callout>
          )}
          {!st?.owned && <CodeCard code={st?.code} />}
        </div>
      )}
    </Page>
  );
}
