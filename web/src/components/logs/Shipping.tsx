import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  CheckCircle2,
  Copy,
  Fingerprint,
  KeyRound,
  MoreHorizontal,
  Pencil,
  PlugZap,
  Plus,
  RefreshCw,
  Send,
  ShieldAlert,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Segmented,
  Select,
  Spinner,
  Switch,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { PRIORITIES, useLogFunctions } from "./common";

type Destination = Schemas["LogDestination"];
type DestinationInput = Schemas["LogDestinationInput"];
type HostKeyInfo = Schemas["LogHostKeyInfo"];
type TestResult = Schemas["LogTestResult"];

const destKey = ["log-destinations"] as const;

const STATE: Record<
  string,
  { label: string; tone: "ok" | "warn" | "err" | "neutral" | "info" }
> = {
  ok: { label: "Shipping", tone: "ok" },
  error: { label: "Failing", tone: "err" },
  needs_host_key: { label: "Host key not accepted", tone: "warn" },
  pending: { label: "Waiting for first run", tone: "info" },
  disabled: { label: "Disabled", tone: "neutral" },
};

const INTERVALS = [
  { s: 60, label: "Every minute" },
  { s: 300, label: "Every 5 minutes" },
  { s: 900, label: "Every 15 minutes" },
  { s: 3600, label: "Every hour" },
  { s: 21600, label: "Every 6 hours" },
  { s: 86400, label: "Every day" },
];

function intervalLabel(s: number) {
  return (
    INTERVALS.find((i) => i.s === s)?.label ??
    `Every ${Math.round(s / 60)} minutes`
  );
}

function CopyBlock({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <div className="relative">
      <pre
        aria-label={label}
        className="mono overflow-x-auto rounded-md border border-line bg-bg p-2.5 pr-10 text-[12px] leading-relaxed whitespace-pre-wrap break-all"
      >
        {text}
      </pre>
      <Button
        variant="ghost"
        size="icon"
        className="absolute top-1 right-1"
        title="Copy"
        aria-label={`Copy ${label}`}
        onClick={() => {
          void navigator.clipboard?.writeText(text);
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        }}
      >
        {done ? (
          <CheckCircle2 className="size-3.5 text-ok" />
        ) : (
          <Copy className="size-3.5" />
        )}
      </Button>
    </div>
  );
}

/** fmtIn formats a future time as "in 4m" (or "due" once it has passed). */
function fmtIn(ts: string) {
  const s = Math.round((new Date(ts).getTime() - Date.now()) / 1000);
  if (isNaN(s)) return "—";
  if (s < 5) return "due";
  if (s < 60) return `in ${s}s`;
  if (s < 3600) return `in ${Math.round(s / 60)}m`;
  if (s < 86400) return `in ${Math.round(s / 3600)}h`;
  return `in ${Math.round(s / 86400)}d`;
}

/* ---------- create / edit ---------- */

function emptyInput(): DestinationInput {
  return {
    name: "",
    host: "",
    port: 22,
    user: "",
    remote_dir: "easyims-logs",
    functions: [],
    max_priority: 6,
    interval_seconds: 300,
    format: "jsonl",
    gzip: true,
    enabled: true,
  };
}

function DestinationDialog({
  dest,
  open,
  onOpenChange,
}: {
  dest?: Destination;
  open: boolean;
  onOpenChange: (v: boolean) => void;
}) {
  const qc = useQueryClient();
  const functions = useLogFunctions();
  const [v, setV] = useState<DestinationInput>(() =>
    dest
      ? {
          name: dest.name,
          host: dest.host,
          port: dest.port,
          user: dest.user,
          remote_dir: dest.remote_dir,
          functions: dest.functions,
          max_priority: dest.max_priority,
          interval_seconds: dest.interval_seconds,
          format: dest.format,
          gzip: dest.gzip,
          enabled: dest.enabled,
        }
      : emptyInput(),
  );
  const up = (patch: Partial<DestinationInput>) =>
    setV((x) => ({ ...x, ...patch }));
  const fns = v.functions ?? [];
  const save = useMutation({
    mutationFn: () =>
      dest
        ? unwrap(
            api.PUT("/logs/destinations/{id}", {
              params: { path: { id: dest.id } },
              body: v,
            }),
          )
        : unwrap(api.POST("/logs/destinations", { body: v })),
    onSuccess: (d) => {
      toast.success(
        dest
          ? "Destination saved"
          : "Destination added: authorize its key on the server next",
      );
      if (dest && dest.host_key && !d.host_key) {
        toast.warning(
          "The host or port changed, so the accepted host key was cleared",
        );
      }
      void qc.invalidateQueries({ queryKey: destKey });
      onOpenChange(false);
    },
  });
  const valid =
    v.name.trim() && v.host.trim() && v.user.trim() && v.remote_dir.trim();
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      wide
      title={dest ? `Edit ${dest.name}` : "New log destination"}
      description="EasyIMS sends batches of log lines to this server over SFTP, with its own SSH key."
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            variant="primary"
            onClick={() => save.mutate()}
            loading={save.isPending}
            disabled={!valid}
          >
            {dest ? "Save" : "Add destination"}
          </Button>
        </>
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Name">
          <Input
            value={v.name}
            onChange={(e) => up({ name: e.target.value })}
            placeholder="Central log server"
          />
        </Field>
        <div className="grid grid-cols-[1fr_96px] gap-2">
          <Field label="Host">
            <Input
              value={v.host}
              onChange={(e) => up({ host: e.target.value })}
              placeholder="logs.example.net"
            />
          </Field>
          <Field label="Port">
            <Input
              type="number"
              min={1}
              max={65535}
              value={v.port}
              onChange={(e) => up({ port: Number(e.target.value) })}
            />
          </Field>
        </div>
        <Field label="User">
          <Input
            value={v.user}
            onChange={(e) => up({ user: e.target.value })}
            placeholder="easyims"
          />
        </Field>
        <Field
          label="Remote directory"
          hint="Absolute, or relative to the user's home. Created if missing."
        >
          <Input
            value={v.remote_dir}
            onChange={(e) => up({ remote_dir: e.target.value })}
          />
        </Field>
        <Field label="Lowest priority to ship">
          <Select
            value={v.max_priority}
            onChange={(e) => up({ max_priority: Number(e.target.value) })}
          >
            {PRIORITIES.map((p) => (
              <option key={p.value} value={p.value}>
                {p.value === 0 ? "Emergency only" : `${p.label} and worse`}
              </option>
            ))}
          </Select>
        </Field>
        <Field
          label="Interval"
          hint="Each run sends everything new since the last one."
        >
          <Select
            value={v.interval_seconds}
            onChange={(e) => up({ interval_seconds: Number(e.target.value) })}
          >
            {!INTERVALS.some((i) => i.s === v.interval_seconds) && (
              <option value={v.interval_seconds}>
                {intervalLabel(v.interval_seconds)}
              </option>
            )}
            {INTERVALS.map((i) => (
              <option key={i.s} value={i.s}>
                {i.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Format">
          <Segmented
            value={v.format}
            onChange={(format) => up({ format })}
            options={[
              { value: "jsonl", label: "JSON lines" },
              { value: "syslog", label: "Syslog-style text" },
            ]}
          />
        </Field>
        <div className="flex flex-col gap-3 pt-1">
          <label className="flex items-center gap-2.5 text-sm">
            <Switch
              checked={!!v.gzip}
              onCheckedChange={(gzip) => up({ gzip })}
              label="Compress"
            />
            Compress files with gzip
          </label>
          <label className="flex items-center gap-2.5 text-sm">
            <Switch
              checked={!!v.enabled}
              onCheckedChange={(enabled) => up({ enabled })}
              label="Enabled"
            />
            Enabled
          </label>
        </div>
        <div className="sm:col-span-2">
          <Field
            label="Functions"
            hint={
              fns.length === 0
                ? "None selected: every function is shipped."
                : undefined
            }
          >
            <div className="flex flex-wrap gap-1.5">
              {(functions.data ?? []).map((f) => {
                const on = fns.includes(f.id);
                return (
                  <button
                    key={f.id}
                    type="button"
                    aria-pressed={on}
                    onClick={() =>
                      up({
                        functions: on
                          ? fns.filter((x) => x !== f.id)
                          : [...fns, f.id],
                      })
                    }
                    className={cn(
                      "rounded-full border px-2.5 py-0.5 text-xs transition-colors",
                      on
                        ? "border-accent bg-accent-soft text-accent"
                        : "border-line text-fg-muted hover:bg-surface-3 hover:text-fg",
                    )}
                  >
                    {f.title}
                  </button>
                );
              })}
            </div>
          </Field>
        </div>
      </div>
      <ErrorBox error={save.error} className="mt-4" />
    </Dialog>
  );
}

/* ---------- host key ---------- */

/** hostKeyFile maps an SSH key type to OpenSSH's host key file name part. */
function hostKeyFile(type: string) {
  if (type.startsWith("ecdsa")) return "ecdsa";
  return type.replace(/^ssh-/, "");
}

function HostKeyDialog({
  dest,
  open,
  onOpenChange,
}: {
  dest: Destination;
  open: boolean;
  onOpenChange: (v: boolean) => void;
}) {
  const qc = useQueryClient();
  const fetchKey = useQuery({
    queryKey: ["log-destination-host-key", dest.id],
    queryFn: () =>
      unwrap(
        api.POST("/logs/destinations/{id}/host-key/fetch", {
          params: { path: { id: dest.id } },
        }),
      ),
    enabled: open,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const info: HostKeyInfo | undefined = fetchKey.data;
  const accept = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/logs/destinations/{id}/host-key/accept", {
          params: { path: { id: dest.id } },
          body: { fingerprint: info?.fingerprint ?? "" },
        }),
      ),
    onSuccess: () => {
      toast.success("Host key accepted");
      void qc.invalidateQueries({ queryKey: destKey });
      onOpenChange(false);
    },
  });
  const changed = !!info && !!info.pinned && !info.matches;
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      wide
      title={`Host key · ${dest.host}:${dest.port}`}
      description="Compare the fingerprint with the server's own before accepting it. EasyIMS refuses to connect if the key changes later."
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            variant="ghost"
            onClick={() => fetchKey.refetch()}
            loading={fetchKey.isFetching}
          >
            <RefreshCw className="size-3.5" /> Fetch again
          </Button>
          <Button
            variant={changed ? "danger" : "primary"}
            disabled={!info || info.matches}
            loading={accept.isPending}
            onClick={() => accept.mutate()}
          >
            <ShieldCheck className="size-3.5" />
            {changed ? "Replace the pinned key" : "Accept this key"}
          </Button>
        </>
      }
    >
      {fetchKey.isLoading ? (
        <div className="grid h-28 place-items-center">
          <Spinner />
        </div>
      ) : fetchKey.error ? (
        <ErrorBox error={fetchKey.error} />
      ) : info ? (
        <div className="space-y-3 text-sm">
          {changed && (
            <Callout
              tone="err"
              title="This is not the key EasyIMS accepted before"
            >
              The server was reinstalled or its keys were replaced, or someone
              is intercepting the connection. Only replace the pinned key if you
              know why it changed.
            </Callout>
          )}
          {info.matches && (
            <Callout tone="ok" title="This is the accepted key">
              The server presents the key EasyIMS already trusts.
            </Callout>
          )}
          <div className="grid grid-cols-[120px_1fr] gap-y-1.5">
            <span className="text-fg-muted">Fingerprint</span>
            <span className="mono break-all">{info.fingerprint}</span>
            <span className="text-fg-muted">Key type</span>
            <span className="mono">{info.type}</span>
            {info.pinned && (
              <>
                <span className="text-fg-muted">Accepted key</span>
                <span className="mono break-all">{info.pinned}</span>
              </>
            )}
          </div>
          <div>
            <p className="mb-1.5 text-fg-muted">
              On the server, this shows the fingerprint to compare:
            </p>
            <CopyBlock
              label="fingerprint command"
              text={`ssh-keygen -lf /etc/ssh/ssh_host_${hostKeyFile(info.type)}_key.pub`}
            />
          </div>
        </div>
      ) : null}
      <ErrorBox error={accept.error} className="mt-3" />
    </Dialog>
  );
}

/* ---------- one destination ---------- */

function Stat({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div className="min-w-0">
      <div className="text-xs text-fg-muted">{label}</div>
      <div className="truncate text-sm">{children}</div>
    </div>
  );
}

function DestinationCard({
  dest,
  functionTitles,
}: {
  dest: Destination;
  functionTitles: Map<string, string>;
}) {
  const qc = useQueryClient();
  const can = useCan();
  const admin = can("system.write");
  const [edit, setEdit] = useState(false);
  const [hostKey, setHostKey] = useState(false);
  const [rotate, setRotate] = useState(false);
  const [del, setDel] = useState(false);
  const [test, setTest] = useState<TestResult | null>(null);
  const path = { params: { path: { id: dest.id } } };
  const refresh = () => qc.invalidateQueries({ queryKey: destKey });

  const testM = useMutation({
    mutationFn: () => unwrap(api.POST("/logs/destinations/{id}/test", path)),
    onSuccess: setTest,
    onError: (e) =>
      setTest({ ok: false, message: errorMessage(e), duration_ms: 0 }),
  });
  const ship = useMutation({
    mutationFn: () => unwrap(api.POST("/logs/destinations/{id}/ship", path)),
    onSuccess: () => {
      toast.success(`Shipping to ${dest.name} started`);
      void refresh();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const rotateM = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/logs/destinations/{id}/rotate-key", path)),
    onSuccess: () => {
      toast.success(
        "New key generated: replace the old line in the server's authorized_keys",
      );
      setRotate(false);
      void refresh();
    },
  });
  const delM = useMutation({
    mutationFn: () => unwrap(api.DELETE("/logs/destinations/{id}", path)),
    onSuccess: () => {
      toast.success(`${dest.name} removed`);
      setDel(false);
      void refresh();
    },
  });

  const st = dest.status;
  const state = STATE[st.state] ?? STATE.pending;
  const fns =
    dest.functions.length === 0
      ? "All functions"
      : dest.functions.map((f) => functionTitles.get(f) ?? f).join(", ");
  const prio = PRIORITIES[dest.max_priority];

  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            {dest.name}
            <Badge tone={state.tone}>
              {st.running ? "Shipping now…" : state.label}
            </Badge>
          </span>
        }
        description={
          <span className="mono">
            {dest.user}@{dest.host}:{dest.port} → {dest.remote_dir}
          </span>
        }
        actions={
          admin && (
            <>
              <Button
                size="sm"
                onClick={() => testM.mutate()}
                loading={testM.isPending}
                disabled={!dest.host_key}
                title={dest.host_key ? undefined : "Accept the host key first"}
              >
                <PlugZap className="size-3.5" /> Test connection
              </Button>
              <Button
                size="sm"
                onClick={() => ship.mutate()}
                loading={ship.isPending}
                disabled={!dest.host_key || st.running}
              >
                <Send className="size-3.5" /> Ship now
              </Button>
              <Menu
                trigger={
                  <Button size="icon" variant="ghost" aria-label="More actions">
                    <MoreHorizontal className="size-4" />
                  </Button>
                }
              >
                <MenuItem onSelect={() => setEdit(true)}>
                  <Pencil className="size-3.5" /> Edit
                </MenuItem>
                <MenuItem onSelect={() => setHostKey(true)}>
                  <Fingerprint className="size-3.5" /> Fetch host key
                </MenuItem>
                <MenuItem onSelect={() => setRotate(true)}>
                  <KeyRound className="size-3.5" /> Rotate SSH key
                </MenuItem>
                <MenuSeparator />
                <MenuItem danger onSelect={() => setDel(true)}>
                  <Trash2 className="size-3.5" /> Delete
                </MenuItem>
              </Menu>
            </>
          )
        }
      />
      <div className="space-y-4 p-4">
        {st.state === "error" && st.last_error && (
          <Callout
            tone="err"
            title={
              st.last_error.startsWith("HOST KEY MISMATCH")
                ? "Host key mismatch: shipping stopped"
                : "The last run failed"
            }
          >
            <span className="break-words">{st.last_error}</span>
            {st.last_error_at && (
              <span className="text-fg-muted">
                {" "}
                ({fmtRelative(st.last_error_at)})
              </span>
            )}
          </Callout>
        )}
        {test && (
          <Callout
            tone={test.ok ? "ok" : "err"}
            title={test.ok ? "Connection works" : "Connection test failed"}
          >
            {test.message}
          </Callout>
        )}
        <div className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-4">
          <Stat label="Last success">
            {st.last_success_at ? fmtRelative(st.last_success_at) : "Never"}
          </Stat>
          <Stat label="Shipped through">
            <span title={fmtTime(st.shipped_through)}>
              {st.shipped_through ? fmtTime(st.shipped_through) : "—"}
            </span>
          </Stat>
          <Stat label="Backlog">
            {st.backlog.toLocaleString()}
            {st.backlog_capped && "+"} {st.backlog === 1 ? "line" : "lines"}
          </Stat>
          <Stat label="Next run">
            {dest.enabled && st.next_run_at ? fmtIn(st.next_run_at) : "—"}
          </Stat>
          <Stat label="Shipped">
            {st.shipped_lines.toLocaleString()}{" "}
            {st.shipped_lines === 1 ? "line" : "lines"} in{" "}
            {st.shipped_files.toLocaleString()}{" "}
            {st.shipped_files === 1 ? "file" : "files"}
          </Stat>
          <Stat label="Last file">
            <span className="mono text-[12px]" title={st.last_file}>
              {st.last_file || "—"}
            </span>
          </Stat>
          <Stat label="What">
            <span title={fns}>{fns}</span>
          </Stat>
          <Stat label="How">
            {prio
              ? dest.max_priority === 7
                ? "All priorities"
                : `${prio.label} and worse`
              : ""}{" "}
            · {dest.format === "jsonl" ? "JSON lines" : "syslog text"}
            {dest.gzip && ", gzip"} ·{" "}
            {intervalLabel(dest.interval_seconds).toLowerCase()}
          </Stat>
        </div>

        <div className="grid gap-4 lg:grid-cols-2">
          <div>
            <div className="mb-1.5 flex items-center gap-2 text-sm font-medium">
              <KeyRound className="size-3.5 text-fg-muted" /> 1. Authorize
              EasyIMS on the server
            </div>
            <p className="mb-1.5 text-xs text-fg-muted">
              Add this line to{" "}
              <span className="mono">~{dest.user}/.ssh/authorized_keys</span> on{" "}
              {dest.host}. The private key stays encrypted in EasyIMS.
            </p>
            <CopyBlock
              label="authorized_keys line"
              text={dest.authorized_keys_line}
            />
            <p className="mono mt-1 text-[11px] text-fg-subtle">
              {dest.public_key_fingerprint}
            </p>
          </div>
          <div>
            <div className="mb-1.5 flex items-center gap-2 text-sm font-medium">
              {dest.host_key ? (
                <ShieldCheck className="size-3.5 text-ok" />
              ) : (
                <ShieldAlert className="size-3.5 text-warn" />
              )}
              2. Verify the server
            </div>
            {dest.host_key ? (
              <div className="space-y-1 text-xs text-fg-muted">
                <p>
                  Accepted host key
                  {dest.host_key_accepted_at &&
                    ` (${fmtTime(dest.host_key_accepted_at)})`}
                  :
                </p>
                <p className="mono text-[12px] break-all text-fg">
                  {dest.host_key_fingerprint}
                </p>
                {admin && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="-ml-2.5"
                    onClick={() => setHostKey(true)}
                  >
                    <Fingerprint className="size-3.5" /> Check again
                  </Button>
                )}
              </div>
            ) : (
              <div className="space-y-2 text-xs text-fg-muted">
                <p>
                  EasyIMS doesn't connect until you accept the server's SSH host
                  key. Fetch it and compare the fingerprint with the one on the
                  server.
                </p>
                {admin && (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => setHostKey(true)}
                  >
                    <Fingerprint className="size-3.5" /> Fetch host key
                  </Button>
                )}
              </div>
            )}
          </div>
        </div>
      </div>

      {edit && (
        <DestinationDialog dest={dest} open={edit} onOpenChange={setEdit} />
      )}
      {hostKey && (
        <HostKeyDialog dest={dest} open={hostKey} onOpenChange={setHostKey} />
      )}
      <Confirm
        open={rotate}
        onOpenChange={setRotate}
        title={`Rotate the SSH key of ${dest.name}?`}
        confirmLabel="Rotate key"
        loading={rotateM.isPending}
        onConfirm={() => rotateM.mutate()}
      >
        EasyIMS generates a new key pair and forgets the old private key.
        Shipping fails until you replace the old line in the server's
        authorized_keys with the new one.
        <ErrorBox error={rotateM.error} className="mt-3" />
      </Confirm>
      <Confirm
        open={del}
        onOpenChange={setDel}
        title={`Delete ${dest.name}?`}
        confirmLabel="Delete"
        danger
        loading={delM.isPending}
        onConfirm={() => delM.mutate()}
      >
        Shipping stops and the destination's private key is deleted. Files
        already on the server stay there.
        <ErrorBox error={delM.error} className="mt-3" />
      </Confirm>
    </Card>
  );
}

/* ---------- the panel ---------- */

export function ShippingPanel() {
  const can = useCan();
  const [adding, setAdding] = useState(false);
  const functions = useLogFunctions();
  const dests = useQuery({
    queryKey: destKey,
    queryFn: () => unwrap(api.GET("/logs/destinations")),
    refetchInterval: (q) =>
      q.state.data?.some((d) => d.status.running) ? 2_000 : 10_000,
  });
  const titles = new Map((functions.data ?? []).map((f) => [f.id, f.title]));
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="max-w-3xl text-sm text-fg-muted">
          Copy the central log to other servers over SSH. Each destination gets
          its own key; files are written under a temporary name and renamed when
          complete, and EasyIMS remembers its place in the journal, so nothing
          is sent twice or skipped across restarts.
        </p>
        <div className="flex items-center gap-2">
          <HistoryButton kind="logship" />
          {can("system.write") && (
            <Button variant="primary" onClick={() => setAdding(true)}>
              <Plus className="size-3.5" /> Add destination
            </Button>
          )}
        </div>
      </div>
      <ErrorBox error={dests.error} />
      {dests.isLoading ? (
        <div className="grid h-40 place-items-center">
          <Spinner />
        </div>
      ) : (dests.data ?? []).length === 0 ? (
        <Card>
          <Empty icon={<Send className="size-6" />} title="No destinations">
            Add a server to receive the logs: an SFTP account and a directory is
            all it needs.
          </Empty>
        </Card>
      ) : (
        (dests.data ?? []).map((d) => (
          <DestinationCard key={d.id} dest={d} functionTitles={titles} />
        ))
      )}
      {adding && <DestinationDialog open={adding} onOpenChange={setAdding} />}
    </div>
  );
}
