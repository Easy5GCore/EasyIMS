import { useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { PackageCheck, Power, RefreshCw } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import {
  osPolicyWarning,
  osUpdatePending,
  osUpdateSummary,
  rebootReason,
  restartableCount,
} from "@/lib/osupdates";
import {
  REBOOT_POLL_MS,
  nextRebootPoll,
  rebootConfirmed,
  rebootPending,
  rebootPollMessage,
  startRebootPoll,
  type RebootPoll,
} from "@/lib/reboot";
import { useImsOverview } from "@/components/overview/ImsTraffic";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  ErrorBox,
  Field,
  Input,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { withBase } from "@/lib/env";
import { ShutdownButton, SwitchFirst, UpdateRun, usePowerRole } from "@/components/system/OSPower";
import { powerBody } from "@/lib/ossettings";

/** useOSUpdates reads GET /system/os-updates (needs system.read). */
export function useOSUpdates() {
  const can = useCan();
  return useQuery({
    queryKey: ["os-updates"],
    queryFn: () => unwrap(api.GET("/system/os-updates")),
    enabled: can("system.read"),
    staleTime: 60_000,
    refetchInterval: 300_000,
  });
}

/**
 * OSUpdatesBanner is the Overview's one-line notice; nothing when the host
 * has nothing pending.
 */
export function OSUpdatesBanner() {
  const can = useCan();
  const q = useOSUpdates();
  if (!q.data) return null;
  const warn = osPolicyWarning(q.data);
  if (!osUpdatePending(q.data) && !warn) return null;
  return (
    <Callout tone="warn" title="Operating system updates are waiting for you" className="mb-4">
      {osUpdatePending(q.data) && (
        <p>
          Ubuntu installed updates on its own, and EasyIMS holds back every restart so no call ends at a random
          hour: {osUpdateSummary(q.data)}.{" "}
          <Link to="/system" className="text-accent hover:underline">
            Choose when on System
          </Link>
          .
        </p>
      )}
      {rebootPending(q.data) && can("system.power") && (
        <p>
          A reboot is pending.{" "}
          <Link to="/system" className="text-accent hover:underline">
            Reboot the host from Operating system updates on System
          </Link>
          .
        </p>
      )}
      {warn && <p>{warn}</p>}
    </Callout>
  );
}

/**
 * OSUpdatesCard (System, Host) shows what waits for a restart or reboot and
 * restarts the affected services when the operator says so.
 */
export function OSUpdatesCard() {
  const can = useCan();
  const qc = useQueryClient();
  const q = useOSUpdates();
  const [confirm, setConfirm] = useState(false);
  const [jobId, setJobId] = useState<number>();
  const restart = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/system/os-updates/restart", {
          body: { acknowledge: true, reason: "Operator restarted services on outdated libraries" },
        }),
      ),
    onSuccess: (r) => {
      setConfirm(false);
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: ["os-updates"] });
      void qc.invalidateQueries({ queryKey: ["services"] });
    },
  });
  const d = q.data;
  const canRestart = can("services.control");
  const n = d ? restartableCount(d) : 0;
  const warn = d ? osPolicyWarning(d) : "";
  const canPower = can("system.power");
  const pending = d ? rebootPending(d) : false;
  const [rebootOpen, setRebootOpen] = useState(false);
  const [rebooting, setRebooting] = useState(false);
  return (
    <Card>
      <CardHeader
        title="Operating system updates"
        description="Ubuntu installs security updates by itself, but never restarts a service or reboots the host on its own: a restart ends active calls and drops registrations. What an update leaves waiting is listed here, and you choose when to act."
        actions={
          <Button
            title="Run needrestart again now (list only; nothing is restarted)"
            loading={q.isFetching}
            onClick={() => void q.refetch()}
          >
            <RefreshCw className="size-3.5" /> Check now
          </Button>
        }
      />
      <div className="space-y-3 px-4 pb-4 text-[13px]">
        {!d ? (
          q.error ? <ErrorBox error={q.error} /> : <Spinner />
        ) : (
          <>
            {warn && <Callout tone="warn" title="Update policy not in place">{warn}</Callout>}
            {d.needrestart_missing && (
              <Callout tone="warn" title="needrestart is not installed">
                Without it the services on outdated libraries cannot be listed. Run install.sh again.
              </Callout>
            )}
            {d.error && <Callout tone="err" title="The check failed">{d.error}</Callout>}
            {!osUpdatePending(d) && !d.error && !d.needrestart_missing ? (
              <p className="flex items-center gap-2 text-fg-muted">
                <PackageCheck className="size-4 text-ok" /> Nothing is waiting: every service runs the installed
                libraries and no reboot is pending.
              </p>
            ) : (
              <p>{osUpdateSummary(d)}.</p>
            )}
            {d.units.length > 0 && (
              <Table>
                <thead>
                  <tr>
                    <Th>Service</Th>
                    <Th>Why it is listed</Th>
                    <Th>Restart action</Th>
                  </tr>
                </thead>
                <tbody>
                  {d.units.map((u) => (
                    <tr key={u.unit}>
                      <Td className="mono">{u.unit}</Td>
                      <Td className="text-fg-muted">{u.why}</Td>
                      <Td>
                        {u.restartable ? (
                          <Badge tone="warn">included</Badge>
                        ) : (
                          <span className="text-fg-muted">{u.note}</span>
                        )}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
            {pending && (
              <Callout tone="info" title="A reboot is pending">
                {rebootReason(d)}. The host never reboots by itself; reboot it when it suits you. Calls end and
                registrations drop during a reboot.
                {canPower && (
                  <div className="mt-2">
                    <Button variant="danger" onClick={() => setRebootOpen(true)}>
                      <Power className="size-3.5" /> Reboot host
                    </Button>
                  </div>
                )}
              </Callout>
            )}
            {n > 0 && (
              <div className="flex flex-wrap items-center gap-3">
                <Button
                  variant="danger"
                  disabled={!canRestart}
                  title={canRestart ? undefined : "Needs the services.control permission"}
                  onClick={() => setConfirm(true)}
                >
                  Restart affected services now
                </Button>
                <span className="text-fg-muted">
                  Restarts {n} service{n === 1 ? "" : "s"} one by one, databases first, and stops at the first
                  failure. Active calls end and phones must register again.
                </span>
              </div>
            )}
            {jobId && (
              <p className="text-fg-muted">
                Restart started:{" "}
                <Link to="/jobs/$id" params={{ id: String(jobId) }} className="text-accent hover:underline">
                  Job {jobId}
                </Link>
                .
              </p>
            )}
            <ErrorBox error={restart.error} />
            {canPower && !pending && (
              <div className="flex flex-wrap items-center gap-3">
                <Button variant="danger" onClick={() => setRebootOpen(true)}>
                  <Power className="size-3.5" /> Reboot host
                </Button>
                <span className="text-fg-muted">No reboot is pending; you can still reboot the host.</span>
              </div>
            )}
            {can("system.write") || can("system.read") ? <UpdateRun /> : null}
            {canPower && (
              <div className="flex flex-wrap items-center gap-3">
                <ShutdownButton />
                <span className="text-fg-muted">The host stays off until the hypervisor starts it again.</span>
              </div>
            )}
            <p className="text-xs text-fg-muted">
              The policy lives in /etc/needrestart/conf.d/50-easyims.conf and
              /etc/apt/apt.conf.d/52easyims-os-updates; install.sh restores them. Services EasyIMS does not
              manage (dbus, logind) and FRR are listed but left out of the action.
            </p>
          </>
        )}
      </div>
      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title="Restart the affected services?"
        confirmLabel="Restart now"
        danger
        loading={restart.isPending}
        onConfirm={() => restart.mutate()}
      >
        <p>
          This restarts {n} service{n === 1 ? "" : "s"} in dependency order: {d?.restart_order.join(", ")}.
        </p>
        <p className="mt-2 font-medium text-warn">
          Active calls end and every phone loses its registration until it registers again.
        </p>
      </Confirm>
      {canPower && (
        <RebootDialog
          open={rebootOpen}
          onOpenChange={setRebootOpen}
          reason={d && pending ? rebootReason(d) : ""}
          onScheduled={() => {
            setRebootOpen(false);
            setRebooting(true);
          }}
        />
      )}
      {rebooting && <RebootOverlay />}
    </Card>
  );
}

/**
 * RebootDialog asks for confirmation (what will be lost, a reason and the
 * word reboot) and then POSTs /system/reboot.
 */
function RebootDialog({
  open,
  onOpenChange,
  reason: why,
  onScheduled,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  /** Why a reboot is pending ("" when none is). */
  reason: string;
  onScheduled: () => void;
}) {
  const [reason, setReason] = useState("");
  const [typed, setTyped] = useState("");
  const ov = useImsOverview(open);
  const role = usePowerRole();
  const [first, setFirst] = useState(true);
  const reboot = useMutation({
    mutationFn: () => unwrap(api.POST("/system/reboot", { body: powerBody(role.data, first, reason) })),
    onSuccess: () => {
      setTyped("");
      setReason("");
      onScheduled();
    },
  });
  const figure = (c?: { available: boolean; value: number }) => (c?.available ? String(c.value) : "unknown");
  return (
    <Confirm
      open={open}
      onOpenChange={(v) => {
        if (!v) setTyped("");
        onOpenChange(v);
      }}
      title="Reboot the host?"
      confirmLabel="Reboot now"
      danger
      loading={reboot.isPending}
      confirmDisabled={!rebootConfirmed(typed)}
      onConfirm={() => reboot.mutate()}
    >
      <p>{why ? `A reboot is pending: ${why}.` : "No reboot is pending."}</p>
      <ul className="mt-2 list-disc pl-5">
        <li>Active calls: {figure(ov.data?.calls)}</li>
        <li>Registered users: {figure(ov.data?.registered)}</li>
      </ul>
      <p className="mt-2 font-medium text-warn">
        Every active call ends and every phone must register again. The web UI is unavailable until the host is
        back, usually one to two minutes.
      </p>
      <SwitchFirst role={role.data} value={first} onChange={setFirst} />
      <div className="mt-3 space-y-3">
        <Field label="Reason (optional)">
          <Input value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} placeholder="Recorded in the audit log" />
        </Field>
        <Field label="Type reboot to confirm">
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" placeholder="reboot" />
        </Field>
      </div>
      <ErrorBox error={reboot.error} className="mt-3" />
    </Confirm>
  );
}

/**
 * RebootOverlay covers the page while the host reboots: it polls /healthz
 * until it fails (the host went down), then until it answers again, and then
 * reloads the page.
 */
function RebootOverlay() {
  const [poll, setPoll] = useState<RebootPoll>(startRebootPoll);
  const phase = poll.phase;
  useEffect(() => {
    if (phase === "back" || phase === "gave-up") return;
    const id = window.setInterval(() => {
      const ctl = new AbortController();
      const t = window.setTimeout(() => ctl.abort(), REBOOT_POLL_MS - 500);
      fetch(withBase("/healthz"), { cache: "no-store", signal: ctl.signal })
        .then((r) => r.ok)
        .catch(() => false)
        .then((ok) => setPoll((p) => nextRebootPoll(p, ok)))
        .finally(() => window.clearTimeout(t));
    }, REBOOT_POLL_MS);
    return () => window.clearInterval(id);
  }, [phase]);
  useEffect(() => {
    if (phase !== "back") return;
    const id = window.setTimeout(() => window.location.reload(), 1500);
    return () => window.clearTimeout(id);
  }, [phase]);
  return (
    <div role="alertdialog" aria-live="polite" className="fixed inset-0 z-[60] flex items-center justify-center bg-[rgb(2_6_23/0.92)] p-6">
      <div className="max-w-md text-center text-fg">
        <h2 className="text-lg font-semibold">Rebooting the host…</h2>
        <p className="mt-3 text-sm text-fg-muted">{rebootPollMessage(poll)}</p>
        {phase !== "back" && phase !== "gave-up" && <Spinner className="mx-auto mt-4" />}
      </div>
    </div>
  );
}
