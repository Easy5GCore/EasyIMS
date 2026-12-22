import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Link2, ServerCog, UserPlus } from "lucide-react";
import { useCan } from "@/lib/auth";
import type { HAStatusLike } from "@/lib/ha";
import { api, unwrap } from "@/lib/api";
import { ACTION_TEXT, HA_TAB_LABELS, coreModel, haTabs, maintenanceReason, unfinishedTakeOut, type CoreModel, type HATab } from "@/lib/hapage";
import type { AuditEntry, AuditGroup } from "@/lib/audithistory";
import { Page } from "@/components/layout/AppShell";
import { Button, Callout, Card, CardHeader, Confirm, ErrorBox, PageHeader, Segmented, Spinner } from "@/components/ui";
import { AuditHistoryButton } from "@/components/history/AuditHistory";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { useHARole } from "@/components/ha/HighAvailability";
import { SingleNodeDiagram } from "@/components/ha/PairDiagram";
import { HAStatusView } from "@/components/ha/HAStatus";
import { HAActions } from "@/components/ha/HAActions";
import { HASettingsTab } from "@/components/ha/HASettings";
import { HAPairingTab } from "@/components/ha/HAPairing";
import { HAEvents } from "@/components/ha/HAEvents";
import { PRODUCT, ProgressSteps, useHACore, useHAEvents, useHAStatus } from "@/components/ha/shared";

/** The History button's groups: the audit log's HA actions. */
export const haHistoryGroups: AuditGroup[] = [
  { key: "actions", label: "Switchover & maintenance", actions: ["ha.switchover", "ha.maintenance", "ha.reseed", "ha.force_release"] },
  { key: "settings", label: "Settings", actions: ["ha.settings."] },
  { key: "pairing", label: "Pairing", actions: ["ha.pairing.", "ha.dissolve", "ha.leave"] },
];

function describeHAChange(r: AuditEntry): { what: string; detail: string } {
  const d = (r.details ?? {}) as Record<string, unknown>;
  const detail = Object.entries(d)
    .filter(([, v]) => v !== "" && v !== undefined && v !== null)
    .map(([k, v]) => `${k}: ${typeof v === "object" ? JSON.stringify(v) : String(v)}`)
    .join(" · ");
  return { what: ACTION_TEXT[r.action] ?? r.action, detail };
}

/**
 * Unfinished shows a dissolve or a leave that stopped after it took the
 * identity off the node: the node already reads as a single node, but the
 * HA units, the databases' settings or the redeploy may be missing. Run
 * again, the operation goes on from where it stopped.
 */
function Unfinished() {
  const can = useCan();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const op = useQuery({ queryKey: ["ha-operation"], queryFn: () => unwrap(api.GET("/ha/operation")), refetchInterval: (q) => (q.state.data?.state === "running" ? 2_000 : 30_000) });
  const archives = useQuery({ queryKey: ["ha-archives"], queryFn: () => unwrap(api.GET("/ha/archives")), refetchInterval: 10_000 });
  const finish = useMutation({
    mutationFn: (kind: "dissolve" | "leave") =>
      kind === "dissolve" ? unwrap(api.POST("/ha/dissolve", { body: { dry_run: false, confirm: "dissolve the pair" } })) : unwrap(api.POST("/ha/leave/finish")),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["ha-operation"] });
      void qc.invalidateQueries({ queryKey: ["ha-archives"] });
    },
  });
  const kind = unfinishedTakeOut(archives.data?.archives);
  if (op.data?.state === "running" && (op.data.kind === "dissolve" || op.data.kind === "leave"))
    return (
      <Card>
        <CardHeader title={op.data.kind === "dissolve" ? "Dissolving" : "Leaving the pair"} />
        <div className="px-4 py-3">
          <ProgressSteps progress={op.data} />
        </div>
      </Card>
    );
  if (!kind) return null;
  return (
    <Card className="border-warn/50">
      <CardHeader
        title={kind === "dissolve" ? "The dissolve stopped half-way" : "The leave stopped half-way"}
        description="The identity is already off this node, so it reads as a single node, but not every step ran. Run it again: it goes on from where it stopped."
        actions={
          can("ha.write") && (
            <Button variant="primary" onClick={() => setOpen(true)}>
              {kind === "dissolve" ? "Finish the dissolve" : "Finish the leave"}
            </Button>
          )
        }
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        <p className="text-fg-muted">
          The same as <span className="mono">{PRODUCT.agent} ha {kind}</span> as root on this node.
        </p>
        {op.data?.kind === kind && <ProgressSteps progress={op.data} title="The last run" />}
        <ErrorBox error={finish.error} />
      </div>
      <Confirm
        open={open}
        onOpenChange={setOpen}
        title={kind === "dissolve" ? "Finish the dissolve?" : "Finish the leave?"}
        confirmLabel="Finish"
        loading={finish.isPending}
        onConfirm={() => finish.mutate(kind, { onSuccess: () => setOpen(false) })}
      >
        <p>
          {kind === "dissolve"
            ? "The remaining steps run: this node keeps serving; the redeploy restarts the web UI (about 5 s)."
            : "The remaining steps run; the other node is not asked again. The IMS stays stopped and nothing is redeployed."}
        </p>
      </Confirm>
    </Card>
  );
}

function SingleNode({ onPair, core }: { onPair: (mode: "make" | "join") => void; core: CoreModel | null }) {
  return (
    <SystemTabStack>
      <Unfinished />
      <Card>
        <CardHeader title="This node is a single node" description="It is not part of a high-availability pair." />
        <div className="px-4 pt-4">
          <SingleNodeDiagram core={core} />
        </div>
        <div className="space-y-3 px-4 py-3 text-[13px]">
          <p>
            A pair is two nodes: the active node serves {PRODUCT.what}; the standby keeps a live copy of its configuration and data and takes over within seconds
            when the active node fails, or on a switchover. The upstream router's OSPF view decides which node may serve, so the two are never active together.
          </p>
          <p className="text-fg-muted">
            To make a pair, install {PRODUCT.name} on a second machine with the same interface names, on the same transit network. Then make a join code on that
            node and the pair from this one.
          </p>
          <div className="flex flex-wrap gap-2">
            <Button variant="primary" onClick={() => onPair("make")}>
              <Link2 className="size-3.5" /> Make a pair from this node
            </Button>
            <Button onClick={() => onPair("join")}>
              <UserPlus className="size-3.5" /> Join a pair as standby
            </Button>
          </div>
        </div>
      </Card>
    </SystemTabStack>
  );
}

/**
 * HAPage is the High availability page: Overview (the pair's live state),
 * Settings, Actions, Pairing and History. On a single node it offers to make
 * or join a pair. A node that is not active never shows it: it serves the
 * standby page (routes/standby.tsx) with the same status.
 */
export function HAPage() {
  const can = useCan();
  const search = useSearch({ strict: false }) as { tab?: HATab };
  const navigate = useNavigate();
  const role = useHARole();
  const paired = role.data?.paired === true;
  const tabs = haTabs(paired);
  const tab: HATab = search.tab && tabs.includes(search.tab) ? search.tab : "overview";
  const [pairMode, setPairMode] = useState<"make" | "join" | undefined>();
  const setTab = (t: HATab) => void navigate({ to: "/ha", search: t === "overview" ? {} : { tab: t }, replace: true });
  const status = useHAStatus(paired ? 2_000 : 30_000);
  const events = useHAEvents("action", 30);
  const reason = maintenanceReason(events.data?.events ?? []);
  const coreQ = useHACore(tab === "overview", paired ? 5_000 : 15_000);
  const files = Object.fromEntries((coreQ.data?.nodes ?? []).map((n) => [n.node, n.files]));
  const s = status.data?.paired ? (status.data.status as unknown as HAStatusLike) : null;
  return (
    <Page wide>
      <PageHeader
        icon={<ServerCog className="size-4.5" />}
        title="High availability"
        description="Two IMS nodes, one active and one standby, and the packet core they are linked to: the pair's live state, the actions on it, pairing from the web UI, its settings and its events. Every setting here is also in easyims-agent ha."
        actions={
          <AuditHistoryButton
            title="High availability history"
            description="Every HA action taken through the web UI or the API, newest first, from the audit log: switchovers, maintenance (with its reason), re-seeds, forced releases, settings, pairing steps and dissolving. The History tab adds the controller's role changes and alerts."
            groups={haHistoryGroups}
            describe={describeHAChange}
          />
        }
      />
      {!can("ha.read") ? (
        <Callout tone="warn">This page needs the ha.read permission.</Callout>
      ) : role.isLoading ? (
        <Spinner />
      ) : (
        <>
          <div className="mb-4 flex justify-center">
            <Segmented value={tab} onChange={setTab} options={tabs.map((t) => ({ value: t, label: HA_TAB_LABELS[t] }))} />
          </div>
          {tab === "overview" &&
            (!paired ? (
              <SingleNode
                core={coreModel(coreQ.data, {})}
                onPair={(m) => {
                  setPairMode(m);
                  setTab("pairing");
                }}
              />
            ) : status.data ? (
              <HAStatusView body={status.data} maintenanceReason={reason} core={coreQ.data} files={files} />
            ) : status.error ? (
              <ErrorBox error={status.error} />
            ) : (
              <Spinner />
            ))}
          {tab === "settings" && <HASettingsTab />}
          {tab === "actions" && (s ? <HAActions status={s} maintenanceReason={reason} onReplace={() => setTab("pairing")} /> : status.error ? <ErrorBox error={status.error} /> : <Spinner />)}
          {tab === "pairing" && <HAPairingTab paired={paired} role={role.data?.role ?? ""} mode={pairMode} />}
          {tab === "history" && <HAEvents />}
        </>
      )}
    </Page>
  );
}
