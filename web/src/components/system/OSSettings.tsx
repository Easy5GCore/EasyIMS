// System > Operating system: the host settings that used to need a shell.
// Storage growth, the swap file, kernel parameters, SSH access (with a
// confirm window: it reverts by itself unless confirmed), the update policy
// and the power state of the node. Each change is a root job on the node; the
// page follows the job until it is done.
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { HardDrive, KeyRound, Plus, Trash2 } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtBytes } from "@/lib/utils";
import { useDraftSection } from "@/components/layout/PageDrafts";
import { SystemTabStack } from "@/components/system/SystemTabStack";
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
  Segmented,
  Spinner,
  Switch,
  Textarea,
} from "@/components/ui";
import {
  fmtMB,
  formatSysctl,
  jobDone,
  jobWords,
  keyProblem,
  parseSources,
  parseSysctl,
  secondsLeft,
  type KeyRow,
} from "@/lib/ossettings";

type Job = Schemas["OSJob"];

/** useJob follows a job (GET /system/os-jobs/{id}) every 2 s until it is done. */
function useJob(id: string | undefined) {
  return useQuery({
    queryKey: ["os-job", id],
    enabled: !!id,
    queryFn: () => unwrap(api.GET("/system/os-jobs/{id}", { params: { path: { id: id! } } })),
    refetchInterval: (q) => (q.state.data && jobDone(q.state.data.state) ? false : 2_000),
  });
}

/** JobLine shows where a job is; a job waiting for its confirm gets the countdown and the two buttons. */
function JobLine({ job, onDone }: { job: Job | undefined; onDone?: (j: Job) => void }) {
  const can = useCan();
  const qc = useQueryClient();
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (job?.state !== "awaiting_confirm") return;
    const t = setInterval(() => setNow(Date.now()), 1_000);
    return () => clearInterval(t);
  }, [job?.state]);
  const done = job && jobDone(job.state);
  useEffect(() => {
    if (job && done) onDone?.(job);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [done, job?.job_id]);
  const act = useMutation({
    mutationFn: (a: "confirm" | "revert") =>
      unwrap(
        api.POST(a === "confirm" ? "/system/os-jobs/{id}/confirm" : "/system/os-jobs/{id}/revert", {
          params: { path: { id: job!.job_id } },
        }),
      ),
    onSuccess: (j) => qc.setQueryData(["os-job", j.job_id], j),
  });
  if (!job) return null;
  if (job.state === "awaiting_confirm") {
    const left = secondsLeft(job.confirm_deadline, now);
    return (
      <Callout tone="warn" title={`Confirm within ${left} s or the old settings come back`} className="mx-4 mb-4">
        <p>
          The change is applied. If it cut your way in, do nothing: it reverts by itself at the deadline, and also if the
          node reboots first.
        </p>
        {can("system.write") && (
          <div className="mt-2 flex gap-2">
            <Button variant="primary" loading={act.isPending} onClick={() => act.mutate("confirm")}>
              Keep this change
            </Button>
            <Button onClick={() => act.mutate("revert")}>Revert now</Button>
          </div>
        )}
        <ErrorBox error={act.error} className="mt-2" />
      </Callout>
    );
  }
  const tone = job.state === "failed" ? "err" : job.state === "reverted" ? "warn" : done ? "ok" : "info";
  return (
    <div className="mx-4 mb-4 flex items-center gap-2 text-[13px]">
      <Badge tone={tone}>{job.kind}</Badge>
      <span className="min-w-0 break-words">{jobWords(job)}</span>
      {!done && <Spinner />}
    </div>
  );
}

/* ---------- Storage ---------- */

function StorageCard({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["os-storage"], queryFn: () => unwrap(api.GET("/system/storage")), refetchInterval: 5_000 });
  const [jobId, setJobId] = useState<string>();
  const [open, setOpen] = useState(false);
  const job = useJob(jobId);
  const grow = useMutation({
    mutationFn: () => unwrap(api.POST("/system/storage/grow", { body: { acknowledge: true } })),
    onSuccess: (j) => {
      setOpen(false);
      setJobId(j.job_id);
    },
  });
  const d = q.data;
  return (
    <Card>
      <CardHeader
        title="Storage"
        description="The file systems this node's data lives on. After the virtual disk was made bigger (EasyManager does that through the hypervisor), grow the root file system into it."
      />
      {!d ? (
        q.error ? (
          <ErrorBox error={q.error} className="m-4" />
        ) : (
          <Spinner />
        )
      ) : (
        <div className="space-y-3 px-4 pb-4">
          <ul className="divide-y divide-line/70 text-[13px]">
            {d.filesystems.map((f) => (
              <li key={f.mount} className="grid grid-cols-[10rem_1fr] gap-3 py-2">
                <span className="mono">{f.mount}</span>
                <span>
                  {fmtBytes(f.free_bytes)} free of {fmtBytes(f.total_bytes)}
                </span>
              </li>
            ))}
          </ul>
          {d.grow_plan.length > 0 ? (
            <div>
              <p className="mb-1 text-[13px] text-fg-muted">Growing runs, in this order:</p>
              <pre className="mono rounded-md bg-surface-2 p-2 text-[11.5px]">{d.grow_plan.join("\n")}</pre>
            </div>
          ) : (
            d.grow_error && <Callout tone="info" title="Growing is not offered here">{d.grow_error}</Callout>
          )}
          {write && d.grow_plan.length > 0 && (
            <Button onClick={() => setOpen(true)}>
              <HardDrive className="size-3.5" /> Grow the root file system
            </Button>
          )}
          <ErrorBox error={grow.error} />
        </div>
      )}
      <JobLine job={job.data ?? d?.last_grow} onDone={() => void qc.invalidateQueries({ queryKey: ["os-storage"] })} />
      <Confirm
        open={open}
        onOpenChange={setOpen}
        title="Grow the root file system?"
        confirmLabel="Grow"
        loading={grow.isPending}
        onConfirm={() => grow.mutate()}
      >
        <p>
          The partition table of the root disk is changed so the partition fills the disk, then the file system is
          resized. Nothing happens when it already fills it. Take a snapshot first if the disk holds anything you cannot
          rebuild.
        </p>
      </Confirm>
    </Card>
  );
}

/* ---------- Swap ---------- */

const SWAP_SIZES = [0, 1024, 2048, 4096, 8192];

function SwapCard({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["os-swap"], queryFn: () => unwrap(api.GET("/system/swap")), refetchInterval: 5_000 });
  const [size, setSize] = useState(0);
  const [jobId, setJobId] = useState<string>();
  const job = useJob(jobId);
  useEffect(() => {
    if (q.data) setSize(q.data.size_mb);
  }, [q.data]);
  const save = useMutation({
    mutationFn: (mb: number) => unwrap(api.PUT("/system/swap", { body: { size_mb: mb } })),
    onSuccess: (j) => setJobId(j.job_id),
  });
  const saved = q.data?.size_mb;
  const bad = size !== 0 && (size < 128 || size > 131072);
  useDraftSection(
    "os-swap",
    saved !== undefined
      ? {
          title: "Swap",
          dirty: size !== saved,
          problem: bad ? "Swap is 0 (off) or 128 to 131072 MiB." : undefined,
          saving: save.isPending,
          save: () => save.mutateAsync(size),
          discard: () => setSize(saved),
        }
      : undefined,
  );
  return (
    <Card>
      <CardHeader
        title="Swap"
        description="Off by default: swapping hurts the database and the user plane's latency. Turn it on only as a safety net on a small node."
      />
      {!q.data ? (
        q.error ? (
          <ErrorBox error={q.error} className="m-4" />
        ) : (
          <Spinner />
        )
      ) : (
        <div className="space-y-3 px-4 pb-4">
          <Field
            label="Swap file size (MiB)"
            hint={
              q.data.active
                ? `In use now: ${fmtMB(q.data.total_mb)}, ${fmtMB(q.data.used_mb)} used. A new size replaces the file.`
                : "0 means no swap. The file is /easycore.swapfile, started by a systemd swap unit."
            }
          >
            <div className="flex items-center gap-2">
              <Input
                type="number"
                className="mono w-32"
                min={0}
                value={size}
                disabled={!write}
                onChange={(e) => setSize(Number(e.target.value) || 0)}
              />
              {SWAP_SIZES.map((s) => (
                <Button key={s} disabled={!write} variant={size === s ? "primary" : undefined} onClick={() => setSize(s)}>
                  {s === 0 ? "Off" : fmtMB(s)}
                </Button>
              ))}
            </div>
          </Field>
          <ErrorBox error={save.error} />
        </div>
      )}
      <JobLine job={job.data} onDone={() => void qc.invalidateQueries({ queryKey: ["os-swap"] })} />
    </Card>
  );
}

/* ---------- Kernel parameters ---------- */

function SysctlCard({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["os-sysctl"], queryFn: () => unwrap(api.GET("/system/sysctl")) });
  const [text, setText] = useState("");
  const [jobId, setJobId] = useState<string>();
  const job = useJob(jobId);
  useEffect(() => {
    if (q.data) setText(formatSysctl(q.data.values));
  }, [q.data]);
  const parsed = useMemo(() => parseSysctl(text), [text]);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/system/sysctl", { body: { values: parsed.values } })),
    onSuccess: (j) => setJobId(j.job_id),
  });
  const saved = q.data ? formatSysctl(q.data.values) : undefined;
  useDraftSection(
    "os-sysctl",
    saved !== undefined
      ? {
          title: "Kernel parameters",
          dirty: formatSysctl(parsed.values) !== saved,
          problem: parsed.error,
          saving: save.isPending,
          save: () => save.mutateAsync(),
          discard: () => setText(saved),
        }
      : undefined,
  );
  return (
    <Card>
      <CardHeader
        title="Kernel parameters"
        description="Overrides that load after the plan's own settings. Only networking, memory and file-limit keys are accepted; forwarding and reverse-path filtering belong to the network plan. The kernel command line and CPU isolation are not set here."
      />
      {!q.data ? (
        q.error ? (
          <ErrorBox error={q.error} className="m-4" />
        ) : (
          <Spinner />
        )
      ) : (
        <div className="space-y-3 px-4 pb-4">
          <Field label="Overrides" hint="One per line: key = value. Removing a line stops overriding it; the kernel keeps its value until the next boot.">
            <Textarea
              className="mono text-[12px]"
              rows={6}
              value={text}
              disabled={!write}
              placeholder="net.core.rmem_max = 26214400"
              onChange={(e) => setText(e.target.value)}
            />
          </Field>
          {Object.keys(q.data.effective).length > 0 && (
            <p className="text-[12px] text-fg-muted">
              Now in the kernel:{" "}
              {Object.entries(q.data.effective)
                .map(([k, v]) => `${k} = ${v || "?"}`)
                .join(" · ")}
            </p>
          )}
          <p className="text-[12px] text-fg-muted">Settable prefixes: {q.data.allowed_prefixes.join(", ")}</p>
          <ErrorBox error={save.error} />
        </div>
      )}
      <JobLine job={job.data} onDone={() => void qc.invalidateQueries({ queryKey: ["os-sysctl"] })} />
    </Card>
  );
}

/* ---------- SSH access ---------- */

function AccessCard({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["os-access"], queryFn: () => unwrap(api.GET("/system/access")), refetchInterval: 5_000 });
  const [enabled, setEnabled] = useState(true);
  const [listen, setListen] = useState("mgmt");
  const [password, setPassword] = useState(false);
  const [from, setFrom] = useState("");
  const [keys, setKeys] = useState<KeyRow[]>([]);
  const [jobId, setJobId] = useState<string>();
  const job = useJob(jobId);
  useEffect(() => {
    const d = q.data;
    if (!d) return;
    setEnabled(d.ssh.enabled);
    setListen(d.ssh.listen || "mgmt");
    setPassword(d.ssh.password_auth ?? false);
    setFrom((d.ssh.allow_from ?? []).join("\n"));
    setKeys((d.break_glass_keys ?? []).map((k) => ({ user: k.user, key: k.key, expires: k.expires })));
  }, [q.data]);
  const sources = useMemo(() => parseSources(from), [from]);
  const problem = sources.error ?? keys.map(keyProblem).find(Boolean);
  const body = useMemo(
    () => ({
      ssh: { enabled, listen, password_auth: password, allow_from: sources.list },
      break_glass_keys: keys.map((k) => ({ user: k.user, key: k.key.trim(), expires: k.expires || undefined })),
    }),
    [enabled, listen, password, sources.list, keys],
  );
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/system/access", { body })),
    onSuccess: (j) => {
      setJobId(j.job_id);
      qc.setQueryData(["os-job", j.job_id], j);
    },
  });
  const d = q.data;
  const same =
    !!d &&
    JSON.stringify(body) ===
      JSON.stringify({
        ssh: { enabled: d.ssh.enabled, listen: d.ssh.listen || "mgmt", password_auth: d.ssh.password_auth ?? false, allow_from: d.ssh.allow_from ?? [] },
        break_glass_keys: (d.break_glass_keys ?? []).map((k) => ({ user: k.user, key: k.key.trim(), expires: k.expires || undefined })),
      });
  useDraftSection(
    "os-access",
    d
      ? {
          title: "SSH access",
          dirty: !same,
          problem,
          saving: save.isPending,
          save: () => save.mutateAsync(),
          discard: () => {
            void qc.invalidateQueries({ queryKey: ["os-access"] });
            setFrom((d.ssh.allow_from ?? []).join("\n"));
            setEnabled(d.ssh.enabled);
            setListen(d.ssh.listen || "mgmt");
            setPassword(d.ssh.password_auth ?? false);
            setKeys((d.break_glass_keys ?? []).map((k) => ({ user: k.user, key: k.key, expires: k.expires })));
          },
        }
      : undefined,
  );
  const shown = job.data ?? d?.pending;
  return (
    <Card>
      <CardHeader
        title="SSH access"
        description="The only way into the node's shell besides the hypervisor console. Root never logs in over SSH. A change here can cut your own way in, so it waits for your confirm and reverts by itself if you do not give it."
      />
      {!d ? (
        q.error ? (
          <ErrorBox error={q.error} className="m-4" />
        ) : (
          <Spinner />
        )
      ) : (
        <div className="space-y-4 px-4 pb-4">
          <label className="flex items-center gap-3 text-[13px]">
            <Switch checked={enabled} disabled={!write} onCheckedChange={setEnabled} label="SSH enabled" />
            SSH is {enabled ? "on" : "off (the hypervisor console is then the only shell)"}
          </label>
          {enabled && (
            <>
              <Field label="Listens on" hint={`The management address is ${d.mgmt_address ?? "not known"}.`}>
                <Segmented
                  value={listen === "mgmt" || listen === "all" ? listen : "other"}
                  onChange={(v) => setListen(v === "other" ? "" : v)}
                  options={[
                    { value: "mgmt", label: "Management address" },
                    { value: "all", label: "Every address" },
                    { value: "other", label: "One address" },
                  ]}
                />
                {listen !== "mgmt" && listen !== "all" && (
                  <Input className="mono mt-2 w-64" value={listen} disabled={!write} onChange={(e) => setListen(e.target.value.trim())} />
                )}
              </Field>
              <label className="flex items-center gap-3 text-[13px]">
                <Switch checked={password} disabled={!write} onCheckedChange={setPassword} label="Password login" />
                Allow password logins {password ? "(keys and passwords)" : "(keys only)"}
              </label>
              <Field label="Allowed sources" hint="Networks that may log in, one per line (CIDR). Empty: every source.">
                <Textarea className="mono text-[12px]" rows={3} value={from} disabled={!write} onChange={(e) => setFrom(e.target.value)} />
              </Field>
            </>
          )}
          <div>
            <p className="mb-1 flex items-center gap-1 text-[13px] font-medium">
              <KeyRound className="size-3.5" /> Break-glass keys
            </p>
            <p className="mb-2 text-[12px] text-fg-muted">
              Public keys of local users, for emergencies. A key with an expiry is removed by the node when its time
              passes.
            </p>
            {keys.map((k, i) => (
              <div key={i} className="mb-2 grid grid-cols-[9rem_1fr_13rem_auto] items-start gap-2">
                <Input className="mono" value={k.user} disabled={!write} placeholder="user" onChange={(e) => setKeys(keys.map((x, j) => (j === i ? { ...x, user: e.target.value.trim() } : x)))} />
                <Input className="mono text-[11.5px]" value={k.key} disabled={!write} placeholder="ssh-ed25519 AAAA… comment" onChange={(e) => setKeys(keys.map((x, j) => (j === i ? { ...x, key: e.target.value } : x)))} />
                <Input
                  type="datetime-local"
                  value={k.expires ? k.expires.slice(0, 16) : ""}
                  disabled={!write}
                  onChange={(e) => setKeys(keys.map((x, j) => (j === i ? { ...x, expires: e.target.value ? new Date(e.target.value).toISOString() : undefined } : x)))}
                />
                <Button disabled={!write} onClick={() => setKeys(keys.filter((_, j) => j !== i))} aria-label="Remove key">
                  <Trash2 className="size-3.5" />
                </Button>
                {keyProblem(k) && <p className="col-span-4 text-[12px] text-err">{keyProblem(k)}</p>}
              </div>
            ))}
            {write && (
              <Button onClick={() => setKeys([...keys, { user: "", key: "" }])}>
                <Plus className="size-3.5" /> Add a key
              </Button>
            )}
          </div>
          <ErrorBox error={save.error} />
        </div>
      )}
      <JobLine job={shown} onDone={() => void qc.invalidateQueries({ queryKey: ["os-access"] })} />
    </Card>
  );
}

/** OSSettingsTab is System > Operating system. */
export function OSSettingsTab({ write }: { write: boolean }) {
  return (
    <SystemTabStack>
      <StorageCard write={write} />
      <SwapCard write={write} />
      <SysctlCard write={write} />
      <AccessCard write={write} />
    </SystemTabStack>
  );
}
