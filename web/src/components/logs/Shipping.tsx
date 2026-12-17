import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  MoreHorizontal,
  Pencil,
  PlugZap,
  Plus,
  Send,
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
  Textarea,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { PRIORITIES, useLogFunctions } from "./common";

type Destination = Schemas["LogDestination"];
type DestinationInput = Schemas["LogDestinationInput"];
type TestResult = Schemas["LogTestMessageResult"];

const destKey = ["log-destinations"] as const;

const STATE: Record<
  string,
  { label: string; tone: "ok" | "warn" | "err" | "neutral" | "info" }
> = {
  ok: { label: "Sending", tone: "ok" },
  error: { label: "Failing", tone: "err" },
  needs_reconfiguration: { label: "Needs reconfiguration", tone: "warn" },
  pending: { label: "Waiting for first message", tone: "info" },
  disabled: { label: "Disabled", tone: "neutral" },
};

const TRANSPORTS = [
  { value: "udp", label: "UDP" },
  { value: "tcp", label: "TCP" },
  { value: "tls", label: "TLS" },
];

const FORMATS = [
  { value: "rfc5424", label: "RFC 5424" },
  { value: "rfc3164", label: "RFC 3164" },
  { value: "json", label: "JSON" },
];

const FACILITIES = [
  "kern",
  "user",
  "mail",
  "daemon",
  "auth",
  "syslog",
  "lpr",
  "news",
  "uucp",
  "cron",
  "authpriv",
  "ftp",
  "ntp",
  "audit",
  "alert",
  "clock",
  "local0",
  "local1",
  "local2",
  "local3",
  "local4",
  "local5",
  "local6",
  "local7",
];

const DEFAULT_PORT: Record<string, number> = { udp: 514, tcp: 514, tls: 6514 };

const transportLabel = (t: string) => t.toUpperCase();
const formatLabel = (f: string) =>
  FORMATS.find((x) => x.value === f)?.label ?? f;

/* ---------- create / edit ---------- */

function emptyInput(): DestinationInput {
  return {
    name: "",
    host: "",
    port: 514,
    transport: "tcp",
    format: "rfc5424",
    facility: 16,
    app_name: "",
    hostname: "",
    functions: [],
    units: [],
    max_priority: 6,
    tls_server_name: "",
    tls_verify: true,
    max_backlog: 200000,
    enabled: true,
    ca_pem: "",
    client_cert_pem: "",
    client_key_pem: "",
    clear_ca: false,
    clear_client_cert: false,
  };
}

function Chips({
  items,
  selected,
  onToggle,
}: {
  items: { id: string; title: string }[];
  selected: string[];
  onToggle: (id: string) => void;
}) {
  return (
    <div className="flex flex-wrap gap-1.5">
      {items.map((f) => {
        const on = selected.includes(f.id);
        return (
          <button
            key={f.id}
            type="button"
            aria-pressed={on}
            onClick={() => onToggle(f.id)}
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
  );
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
          ...emptyInput(),
          name: dest.name,
          host: dest.host,
          port: dest.port,
          transport: dest.transport,
          format: dest.format,
          facility: dest.facility,
          app_name: dest.app_name,
          hostname: dest.hostname,
          functions: dest.functions,
          units: dest.units,
          max_priority: dest.max_priority,
          tls_server_name: dest.tls_server_name,
          tls_verify: dest.tls_verify,
          max_backlog: dest.max_backlog,
          // A migrated destination is enabled by saving it.
          enabled: dest.needs_reconfiguration ? true : dest.enabled,
        }
      : emptyInput(),
  );
  const up = (patch: Partial<DestinationInput>) =>
    setV((x) => ({ ...x, ...patch }));
  const fns = v.functions ?? [];
  const units = v.units ?? [];
  const tls = v.transport === "tls";
  const toggle = (key: "functions" | "units", list: string[], id: string) =>
    up({
      [key]: list.includes(id) ? list.filter((x) => x !== id) : [...list, id],
    });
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
    onSuccess: () => {
      toast.success(dest ? "Destination saved" : "Destination added");
      void qc.invalidateQueries({ queryKey: destKey });
      void qc.invalidateQueries({ queryKey: ["secrets"] });
      onOpenChange(false);
    },
  });
  const valid = v.name.trim() && v.host.trim();
  const certMismatch = !!v.client_cert_pem !== !!v.client_key_pem;
  const unitItems = (functions.data ?? [])
    .filter((f) => !f.kernel)
    .flatMap((f) => f.units.map((u) => ({ id: u, title: u })));
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      wide
      title={dest ? `Edit ${dest.name}` : "New syslog destination"}
      description="EasyIMS sends each log line to this syslog receiver as it is logged."
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            variant="primary"
            onClick={() => save.mutate()}
            loading={save.isPending}
            disabled={!valid || certMismatch}
          >
            {dest ? "Save" : "Add destination"}
          </Button>
        </>
      }
    >
      {dest?.needs_reconfiguration && (
        <Callout
          tone="warn"
          title="Migrated from SFTP shipping"
          className="mb-4"
        >
          Log shipping now uses syslog. This destination kept its name and
          filters but is disabled: choose the receiver's address, transport and
          message style, then save.
        </Callout>
      )}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Name">
          <Input
            value={v.name}
            onChange={(e) => up({ name: e.target.value })}
            placeholder="Central syslog"
          />
        </Field>
        <Field label="Transport">
          <Segmented
            value={v.transport ?? "tcp"}
            onChange={(t) => {
              const transport = t as DestinationInput["transport"];
              up({
                transport,
                port:
                  v.port === DEFAULT_PORT[v.transport ?? "tcp"]
                    ? DEFAULT_PORT[t]
                    : v.port,
              });
            }}
            options={TRANSPORTS}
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
        <Field
          label="Message style"
          hint={
            v.format === "json"
              ? "One JSON object per message: timestamp, host, app, component, unit, severity, facility, message and fields."
              : v.format === "rfc3164"
                ? "Classic BSD syslog. The time has no zone and is sent in UTC."
                : "Modern syslog with a time zone, the component and unit as structured data."
          }
        >
          <Segmented
            value={v.format ?? "rfc5424"}
            onChange={(format) => up({ format: format as DestinationInput["format"] })}
            options={FORMATS}
          />
        </Field>
        <Field
          label="Facility"
          hint="What the receiver files the messages under."
        >
          <Select
            value={v.facility}
            onChange={(e) => up({ facility: Number(e.target.value) })}
          >
            <option value={-1}>As logged (each entry's own)</option>
            {FACILITIES.map((f, i) => (
              <option key={f} value={i}>
                {f} ({i})
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Minimum severity">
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
          label="App name"
          hint="Empty: each message names its own program."
        >
          <Input
            value={v.app_name ?? ""}
            onChange={(e) => up({ app_name: e.target.value })}
            placeholder="easyims"
            maxLength={48}
          />
        </Field>
        <Field
          label="Host name"
          hint="Empty: this appliance's own name."
        >
          <Input
            value={v.hostname ?? ""}
            onChange={(e) => up({ hostname: e.target.value })}
            maxLength={255}
          />
        </Field>
        <Field
          label="Backlog limit"
          hint="Entries kept waiting while the receiver is unreachable. Beyond that the oldest are dropped and counted."
        >
          <Input
            type="number"
            min={1000}
            max={5000000}
            step={1000}
            value={v.max_backlog}
            onChange={(e) => up({ max_backlog: Number(e.target.value) })}
          />
        </Field>
        <div className="flex flex-col justify-center gap-3 pt-1">
          <label className="flex items-center gap-2.5 text-sm">
            <Switch
              checked={!!v.enabled}
              onCheckedChange={(enabled) => up({ enabled })}
              label="Enabled"
            />
            Enabled
          </label>
        </div>

        {tls && (
          <div className="space-y-4 sm:col-span-2">
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="Server name"
                hint="The name the receiver's certificate must carry. Empty: the host."
              >
                <Input
                  value={v.tls_server_name ?? ""}
                  onChange={(e) => up({ tls_server_name: e.target.value })}
                />
              </Field>
              <div className="flex flex-col justify-center gap-1 pt-1">
                <label className="flex items-center gap-2.5 text-sm">
                  <Switch
                    checked={!!v.tls_verify}
                    onCheckedChange={(tls_verify) => up({ tls_verify })}
                    label="Verify the server certificate"
                  />
                  Verify the server certificate and name
                </label>
              </div>
            </div>
            {!v.tls_verify && (
              <Callout tone="warn" title="Verification is off">
                Anyone who can intercept the connection can read the logs. Turn
                this off for testing only.
              </Callout>
            )}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="CA bundle (PEM)"
                hint={
                  dest?.has_ca && !v.clear_ca
                    ? "A CA bundle is stored (never shown). Paste a new one to replace it."
                    : "Certificates the server's must chain to. Empty: the system's CAs."
                }
              >
                <Textarea
                  rows={4}
                  className="mono text-[12px]"
                  value={v.ca_pem ?? ""}
                  onChange={(e) => up({ ca_pem: e.target.value })}
                  placeholder="-----BEGIN CERTIFICATE-----"
                  spellCheck={false}
                />
                {dest?.has_ca && (
                  <label className="mt-1 flex items-center gap-2 text-xs text-fg-muted">
                    <input
                      type="checkbox"
                      checked={!!v.clear_ca}
                      onChange={(e) => up({ clear_ca: e.target.checked })}
                    />
                    Remove the stored CA bundle
                  </label>
                )}
              </Field>
              <div className="space-y-2">
                <Field
                  label="Client certificate (PEM, optional)"
                  hint={
                    dest?.has_client_cert && !v.clear_client_cert
                      ? "A client certificate and key are stored (never shown). Paste both to replace them."
                      : "For receivers that require mutual TLS."
                  }
                  error={
                    certMismatch
                      ? "Give the certificate and its private key together."
                      : undefined
                  }
                >
                  <Textarea
                    rows={3}
                    className="mono text-[12px]"
                    value={v.client_cert_pem ?? ""}
                    onChange={(e) => up({ client_cert_pem: e.target.value })}
                    placeholder="-----BEGIN CERTIFICATE-----"
                    spellCheck={false}
                  />
                </Field>
                <Field label="Client private key (PEM)">
                  <Textarea
                    rows={3}
                    className="mono text-[12px]"
                    value={v.client_key_pem ?? ""}
                    onChange={(e) => up({ client_key_pem: e.target.value })}
                    placeholder="-----BEGIN PRIVATE KEY-----"
                    spellCheck={false}
                    autoComplete="off"
                  />
                </Field>
                {dest?.has_client_cert && (
                  <label className="flex items-center gap-2 text-xs text-fg-muted">
                    <input
                      type="checkbox"
                      checked={!!v.clear_client_cert}
                      onChange={(e) =>
                        up({ clear_client_cert: e.target.checked })
                      }
                    />
                    Remove the stored client certificate and key
                  </label>
                )}
              </div>
            </div>
          </div>
        )}

        <div className="sm:col-span-2">
          <Field
            label="Components"
            hint={
              fns.length === 0 && units.length === 0
                ? "None selected: every component is sent, including the firewall log."
                : undefined
            }
          >
            <Chips
              items={functions.data ?? []}
              selected={fns}
              onToggle={(id) => toggle("functions", fns, id)}
            />
          </Field>
        </div>
        <div className="sm:col-span-2">
          <details>
            <summary className="cursor-pointer text-xs font-medium text-fg-muted">
              Individual units{units.length ? ` (${units.length})` : ""}
            </summary>
            <div className="mt-2">
              <Chips
                items={unitItems}
                selected={units}
                onToggle={(id) => toggle("units", units, id)}
              />
            </div>
          </details>
        </div>
      </div>
      <ErrorBox error={save.error} className="mt-4" />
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
  const [del, setDel] = useState(false);
  const [test, setTest] = useState<TestResult | null>(null);
  const path = { params: { path: { id: dest.id } } };

  const testM = useMutation({
    mutationFn: () => unwrap(api.POST("/logs/destinations/{id}/test", path)),
    onSuccess: setTest,
    onError: (e) =>
      setTest({ ok: false, message: errorMessage(e), duration_ms: 0 }),
  });
  const delM = useMutation({
    mutationFn: () => unwrap(api.DELETE("/logs/destinations/{id}", path)),
    onSuccess: () => {
      toast.success(`${dest.name} removed`);
      setDel(false);
      void qc.invalidateQueries({ queryKey: destKey });
      void qc.invalidateQueries({ queryKey: ["secrets"] });
    },
  });

  const st = dest.status;
  const state = STATE[st.state] ?? STATE.pending;
  const parts = [
    ...(dest.functions ?? []).map((f) => functionTitles.get(f) ?? f),
    ...(dest.units ?? []),
  ];
  const what = parts.length === 0 ? "All components" : parts.join(", ");
  const prio = PRIORITIES[dest.max_priority];

  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            {dest.name}
            <Badge tone={state.tone}>{state.label}</Badge>
          </span>
        }
        description={
          <span className="mono">
            {transportLabel(dest.transport)} · {dest.host}:{dest.port}
          </span>
        }
        actions={
          admin && (
            <>
              <Button
                size="sm"
                onClick={() => testM.mutate()}
                loading={testM.isPending}
                disabled={dest.needs_reconfiguration}
                title={
                  dest.needs_reconfiguration
                    ? "Edit and save the destination first"
                    : undefined
                }
              >
                <PlugZap className="size-3.5" /> Send test message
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
        {dest.needs_reconfiguration && (
          <Callout tone="warn" title="Migrated from SFTP shipping">
            Log shipping now uses syslog. This destination kept its name and
            filters but is disabled until you choose the receiver's transport,
            port and message style.
            {admin && (
              <Button
                size="sm"
                variant="primary"
                className="mt-2"
                onClick={() => setEdit(true)}
              >
                <Pencil className="size-3.5" /> Reconfigure
              </Button>
            )}
          </Callout>
        )}
        {st.state === "error" && st.last_error && (
          <Callout tone="err" title="Delivery is failing">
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
            title={test.ok ? "Test message sent" : "Test message failed"}
          >
            {test.message}
            {test.sample && (
              <pre className="mono mt-2 overflow-x-auto rounded-md border border-line bg-bg p-2 text-[12px] whitespace-pre-wrap break-all">
                {test.sample}
              </pre>
            )}
          </Callout>
        )}
        <div className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-4">
          <Stat label="Last success">
            {st.last_success_at ? fmtRelative(st.last_success_at) : "Never"}
          </Stat>
          <Stat label="Sent through">
            <span title={fmtTime(st.sent_through)}>
              {st.sent_through ? fmtTime(st.sent_through) : "—"}
            </span>
          </Stat>
          <Stat label="Backlog">
            {st.backlog.toLocaleString()}
            {st.backlog_capped && "+"} {st.backlog === 1 ? "line" : "lines"}
          </Stat>
          <Stat label="Dropped">
            <span className={st.dropped > 0 ? "text-warn" : undefined}>
              {st.dropped.toLocaleString()}{" "}
              {st.dropped === 1 ? "line" : "lines"}
            </span>
          </Stat>
          <Stat label="Sent">
            {st.sent_messages.toLocaleString()}{" "}
            {st.sent_messages === 1 ? "message" : "messages"}
          </Stat>
          <Stat label="Style">
            {formatLabel(dest.format)} ·{" "}
            {dest.facility < 0
              ? "facility as logged"
              : FACILITIES[dest.facility]}
          </Stat>
          <Stat label="Severity">
            {prio
              ? dest.max_priority === 7
                ? "All"
                : `${prio.label} and worse`
              : ""}
          </Stat>
          <Stat label="What">
            <span title={what}>{what}</span>
          </Stat>
        </div>
        {dest.transport === "tls" && (
          <p className="text-xs text-fg-muted">
            {dest.tls_verify
              ? "Server certificate verified"
              : "Server certificate NOT verified"}
            {dest.tls_server_name && ` as ${dest.tls_server_name}`}
            {dest.has_ca ? " against the stored CA bundle" : ""}
            {dest.has_client_cert ? " · client certificate stored" : ""}.
          </p>
        )}
      </div>

      {edit && (
        <DestinationDialog dest={dest} open={edit} onOpenChange={setEdit} />
      )}
      <Confirm
        open={del}
        onOpenChange={setDel}
        title={`Delete ${dest.name}?`}
        confirmLabel="Delete"
        danger
        loading={delM.isPending}
        onConfirm={() => delM.mutate()}
      >
        Sending stops and the destination's stored certificates and keys are
        deleted. Messages already delivered stay on the receiver.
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
    refetchInterval: 5_000,
  });
  const titles = new Map((functions.data ?? []).map((f) => [f.id, f.title]));
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="max-w-3xl text-sm text-fg-muted">
          Forward the central log to syslog receivers over UDP, TCP or TLS, as
          RFC 5424, RFC 3164 or JSON messages. EasyIMS remembers its place in
          the journal for each destination, so an outage or a restart skips
          nothing (at most one batch is repeated), and a dead destination never
          slows the system down.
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
            Add a syslog receiver (rsyslog, syslog-ng, a SIEM or a log
            collector) to send the logs to.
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
