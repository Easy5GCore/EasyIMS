// The update run, the update policy and shutdown (System > Host, Operating
// system updates). Reboot and shutdown on the active node of a pair offer the
// switchover first.
import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, PowerOff } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Button, Confirm, ErrorBox, Field, Input, Spinner, Switch } from "@/components/ui";
import { jobDone, jobWords, powerBody } from "@/lib/ossettings";

/** usePowerRole reads this node's HA role (public endpoint). */
export function usePowerRole() {
  return useQuery({ queryKey: ["ha-role"], queryFn: () => unwrap(api.GET("/ha/role")), staleTime: 15_000 });
}

/** SwitchFirst is the choice a reboot or shutdown of the active node of a pair needs. */
export function SwitchFirst({
  role,
  value,
  onChange,
}: {
  role: ReturnType<typeof usePowerRole>["data"];
  value: boolean;
  onChange: (v: boolean) => void;
}) {
  if (!role?.paired || role.role === "standby") return null;
  return (
    <label className="mt-3 flex items-start gap-3 text-[13px]">
      <Switch checked={value} onCheckedChange={onChange} label="Switch the pair over first" />
      <span>
        {value
          ? "Switch over to the other node first, wait until it is active, then act. The service keeps running."
          : "Act at once, without switching over: the service is down until the other node takes over."}
      </span>
    </label>
  );
}

function useJobLine(id: string | undefined) {
  return useQuery({
    queryKey: ["os-job", id],
    enabled: !!id,
    queryFn: () => unwrap(api.GET("/system/os-jobs/{id}", { params: { path: { id: id! } } })),
    refetchInterval: (q) => (q.state.data && jobDone(q.state.data.state) ? false : 3_000),
  });
}

/** UpdateRun is the policy switch and the Install updates now buttons. */
export function UpdateRun() {
  const can = useCan();
  const qc = useQueryClient();
  const write = can("system.write");
  const pol = useQuery({ queryKey: ["os-policy"], queryFn: () => unwrap(api.GET("/system/os-updates/policy")) });
  const [scope, setScope] = useState<"security" | "all" | undefined>();
  const [jobId, setJobId] = useState<string>();
  const job = useJobLine(jobId);
  const setPol = useMutation({
    mutationFn: (v: boolean) => unwrap(api.PUT("/system/os-updates/policy", { body: { security_auto: v } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["os-policy"] }),
  });
  const run = useMutation({
    mutationFn: (s: "security" | "all") => unwrap(api.POST("/system/os-updates/apply", { body: { scope: s, acknowledge: true } })),
    onSuccess: (j) => {
      setScope(undefined);
      setJobId(j.job_id);
    },
  });
  useEffect(() => {
    if (job.data && jobDone(job.data.state)) void qc.invalidateQueries({ queryKey: ["os-updates"] });
  }, [job.data, qc]);
  if (!pol.data) return pol.error ? <ErrorBox error={pol.error} /> : <Spinner />;
  const j = job.data;
  return (
    <div className="space-y-3 border-t border-line/70 pt-3">
      <label className="flex items-center gap-3">
        <Switch
          checked={pol.data.security_auto}
          disabled={!write || setPol.isPending}
          onCheckedChange={(v) => setPol.mutate(v)}
          label="Install security updates automatically"
        />
        Install Ubuntu security updates automatically (the host is never rebooted, and the product's own packages stay held)
      </label>
      <div className="flex flex-wrap items-center gap-3">
        <Button disabled={!write} onClick={() => setScope("security")}>
          <Download className="size-3.5" /> Install security updates now
        </Button>
        <Button disabled={!write} onClick={() => setScope("all")}>
          <Download className="size-3.5" /> Install all updates now
        </Button>
        {j && (
          <span className="text-fg-muted">
            {j.kind}: {jobWords(j)}
            {!jobDone(j.state) && <Spinner />}
          </span>
        )}
      </div>
      <ErrorBox error={setPol.error ?? run.error} />
      <Confirm
        open={scope !== undefined}
        onOpenChange={(v) => !v && setScope(undefined)}
        title={scope === "all" ? "Install all package updates?" : "Install security updates?"}
        confirmLabel="Install"
        loading={run.isPending}
        onConfirm={() => scope && run.mutate(scope)}
      >
        <p>
          Runs apt now, keeping this node's own configuration files. Nothing is restarted and the host is not rebooted;
          the list above shows what then waits for a restart or reboot.
        </p>
      </Confirm>
    </div>
  );
}

/** ShutdownButton powers the host off after a typed confirmation. */
export function ShutdownButton() {
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [reason, setReason] = useState("");
  const [first, setFirst] = useState(true);
  const role = usePowerRole();
  const sd = useMutation({
    mutationFn: () => unwrap(api.POST("/system/shutdown", { body: powerBody(role.data, first, reason) })),
    onSuccess: () => setOpen(false),
  });
  useEffect(() => {
    if (!open) {
      setTyped("");
      setReason("");
      sd.reset();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);
  return (
    <>
      <Button variant="danger" onClick={() => setOpen(true)}>
        <PowerOff className="size-3.5" /> Shut the host down
      </Button>
      <Confirm
        open={open}
        onOpenChange={setOpen}
        title="Shut the host down?"
        confirmLabel="Shut down now"
        danger
        loading={sd.isPending}
        confirmDisabled={typed.trim().toLowerCase() !== "shutdown"}
        onConfirm={() => sd.mutate()}
      >
        <p className="font-medium text-warn">
          The host stays off until the hypervisor starts it again: EasyManager's provider can, a shell on this host
          cannot. Every active call ends and every phone must register again.
        </p>
        <SwitchFirst role={role.data} value={first} onChange={setFirst} />
        <div className="mt-3 space-y-3">
          <Field label="Reason (optional)" hint="Recorded in the audit log.">
            <Input value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} />
          </Field>
          <Field label="Type shutdown to confirm">
            <Input value={typed} autoComplete="off" onChange={(e) => setTyped(e.target.value)} />
          </Field>
        </div>
        <ErrorBox error={sd.error} className="mt-3" />
      </Confirm>
    </>
  );
}
