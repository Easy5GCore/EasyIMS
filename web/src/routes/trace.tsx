import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Download,
  Waypoints,
  Play,
  Settings2,
  Square,
  Trash2,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { socket } from "@/lib/ws";
import { useCan } from "@/lib/auth";
import { Page } from "@/components/layout/AppShell";
import { WhyButton } from "@/components/trace/Diagnosis";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Dot,
  Empty,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { AccessFilter, DialogAccess } from "@/components/trace/Access";
import { DeviceLabel } from "@/components/DeviceLabel";
import { formatAccessParam, parseAccessParam } from "@/lib/access";
import { patchTraceSearch, type TraceSearch } from "@/lib/tracesearch";
import { withBase } from "@/lib/env";
import { useLiveQuery } from "@/lib/live";

export type TraceDialog = Schemas["TraceDialog"];
type TraceStatus = Schemas["TraceStatus"];

const kindLabel: Record<string, string> = {
  call: "Call",
  registration: "Registration",
  message: "Message",
  subscription: "Subscription",
  other: "Other",
  diameter: "Diameter",
};

export function stateTone(state: string, failed: boolean) {
  if (failed) return "err" as const;
  switch (state) {
    case "answered":
    case "registered":
    case "ended":
    case "ok":
    case "deregistered":
      return "ok" as const;
    case "challenged":
    case "trying":
    case "proceeding":
    case "ringing":
      return "warn" as const;
  }
  return "neutral" as const;
}

export function fmtTime(ts: string) {
  const d = new Date(ts);
  return (
    d.toLocaleTimeString(undefined, { hour12: false }) +
    "." +
    String(d.getMilliseconds()).padStart(3, "0")
  );
}

export function fmtDuration(ms: number) {
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
  return `${Math.floor(ms / 60000)} m ${Math.round((ms % 60000) / 1000)} s`;
}

export function useTraceLive(onUpdate: () => void) {
  useEffect(
    () =>
      socket.subscribe("trace", (e) => {
        if (e.type === "update") onUpdate();
      }),
    [onUpdate],
  );
}

export function useTraceStatus() {
  return useLiveQuery({
    topic: "status:trace",
    queryKey: ["trace", "status"],
    queryFn: () => unwrap(api.GET("/trace/status")),
    refetchInterval: 5000,
  });
}

export function TracePage() {
  const qc = useQueryClient();
  const can = useCan();
  const navigate = useNavigate();
  const [q, setQ] = useState("");
  // Kind, outcome and access are in the URL (router validateTraceSearch):
  // a link (the Overview's cards, a shared view) opens the list filtered.
  const search = useSearch({ strict: false }) as TraceSearch;
  const kind = search.kind ?? "";
  const status = search.status ?? "";
  const access = useMemo(
    () => parseAccessParam(search.access),
    [search.access],
  );
  const setSearch = useCallback(
    (patch: TraceSearch) =>
      navigate({
        to: "/trace",
        search: (prev: TraceSearch) => patchTraceSearch(prev, patch),
        replace: true,
      }),
    [navigate],
  );
  // OPTIONS keepalives (dispatcher pings every few seconds) would bury
  // everything else, so they're hidden until asked for.
  const [method, setMethod] = useState("!OPTIONS");
  const [startOpen, setStartOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const st = useTraceStatus();

  const query = useMemo(
    () => ({
      q: q.trim() || undefined,
      kind: (kind || undefined) as
        | "call"
        | "registration"
        | "message"
        | "subscription"
        | "other"
        | "diameter"
        | undefined,
      status: status || undefined,
      method: method || undefined,
      // Filtered by the server (either side's UE), so the 300 newest
      // dialogs shown all match.
      access: access.length ? access : undefined,
      limit: 300,
    }),
    [q, kind, status, method, access],
  );
  const dialogs = useQuery({
    queryKey: ["trace", "dialogs", query],
    queryFn: () => unwrap(api.GET("/trace/dialogs", { params: { query } })),
    placeholderData: (prev) => prev,
  });
  const refresh = useMemo(
    () => () => void qc.invalidateQueries({ queryKey: ["trace"] }),
    [qc],
  );
  useTraceLive(refresh);

  const stop = useMutation({
    mutationFn: () => unwrap(api.POST("/trace/stop")),
    onSuccess: (d) => {
      qc.setQueryData(["trace", "status"], d);
      refresh();
    },
  });

  const sess = st.data?.session;
  const list = dialogs.data?.dialogs ?? [];
  const filtered = !!(q.trim() || kind || status || access.length);

  return (
    <Page wide>
      <PageHeader
        icon={<Waypoints className="size-4.5" />}
        title="SIP trace"
        description="Calls and registrations through the IMS, from Kamailio siptrace and packet captures, with Diameter alongside. Keys and authentication vectors are never stored."
        actions={
          <>
            {can("system.write") && (
              <Button onClick={() => setSettingsOpen(true)}>
                <Settings2 className="size-3.5" /> Retention
              </Button>
            )}
            <HistoryButton kind="tracing" label="Retention history" />
            {can("services.control") &&
              (sess?.active ? (
                <Button
                  variant="danger"
                  loading={stop.isPending}
                  onClick={() => stop.mutate()}
                >
                  <Square className="size-3.5" /> Stop tracing
                </Button>
              ) : (
                <Button variant="primary" onClick={() => setStartOpen(true)}>
                  <Play className="size-3.5" /> Start tracing
                </Button>
              ))}
          </>
        }
      />
      <ErrorBox error={st.error ?? stop.error} className="mb-3" />
      {st.data && <StatusStrip st={st.data} />}

      <div className="mb-3 flex flex-wrap items-center gap-2">
        <Input
          placeholder="Number, IMPU, IMSI, IP, Call-ID…"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          className="w-80"
        />
        <Select
          aria-label="Kind"
          value={kind}
          onChange={(e) => setSearch({ kind: e.target.value })}
        >
          <option value="">All kinds</option>
          {Object.entries(kindLabel).map(([k, v]) => (
            <option key={k} value={k}>
              {v}
            </option>
          ))}
        </Select>
        <Select value={method} onChange={(e) => setMethod(e.target.value)}>
          <option value="!OPTIONS">Any method but OPTIONS</option>
          <option value="">Any method</option>
          {[
            "INVITE",
            "REGISTER",
            "MESSAGE",
            "SUBSCRIBE",
            "NOTIFY",
            "OPTIONS",
            "UAR",
            "MAR",
            "SAR",
            "LIR",
            "AAR",
            "CCR",
            "UDR",
          ].map((m) => (
            <option key={m}>{m}</option>
          ))}
        </Select>
        <Select
          aria-label="Outcome"
          value={status}
          onChange={(e) => setSearch({ status: e.target.value })}
        >
          <option value="">Any outcome</option>
          <option value="failed">Failed</option>
          <option value="incomplete">No final response</option>
          <option value="ok">Succeeded</option>
          {[401, 403, 404, 408, 480, 486, 488, 500, 503, 504, 580].map((c) => (
            <option key={c} value={String(c)}>
              {c}
            </option>
          ))}
        </Select>
        <AccessFilter
          value={access}
          onChange={(v) => setSearch({ access: formatAccessParam(v) ?? "" })}
        />
        <div className="ml-auto text-[12px] text-fg-subtle">
          {dialogs.isFetching && <Spinner className="mr-2 inline size-3" />}
          {list.length} shown · {st.data?.messages ?? 0} messages stored
        </div>
      </div>
      <ErrorBox error={dialogs.error} className="mb-3" />
      <Card className="overflow-hidden">
        {dialogs.isLoading ? (
          <div className="grid place-items-center py-10">
            <Spinner />
          </div>
        ) : list.length === 0 && filtered ? (
          <Empty
            icon={<Waypoints className="size-6" />}
            title="Nothing matches"
          >
            No stored dialog matches these filters.
            {access.length > 0 &&
              " The access filter needs a UE that said its access (P-Access-Network-Info): dialogs between network functions match none."}
          </Empty>
        ) : list.length === 0 ? (
          <Empty icon={<Waypoints className="size-6" />} title="Nothing traced">
            {sess?.active
              ? "Tracing is on: make a call or register a UE and it appears here."
              : "Start tracing, then make the call or registration you want to look at."}
          </Empty>
        ) : (
          // Fixed columns: From and To share what is left and truncate, so
          // the result stays in the card. Below 2xl the year and the
          // message count give way, below xl the date and duration (the
          // call's page has them all).
          <Table className="min-w-[720px] table-fixed">
            <thead>
              <tr>
                <Th className="w-28 xl:w-[9.75rem] 2xl:w-[11.75rem]">Time</Th>
                <Th className="w-28 2xl:w-48">Kind</Th>
                <Th>From</Th>
                <Th>To</Th>
                <Th
                  className="w-36"
                  title="VoLTE, VoNR or VoWiFi: the originating side's access, then the terminating side's"
                >
                  Access
                </Th>
                <Th className="w-48 xl:w-56 2xl:w-72">Result</Th>
                <Th className="hidden w-16 text-right 2xl:table-cell">Msgs</Th>
                <Th className="hidden w-24 text-right xl:table-cell">
                  Duration
                </Th>
              </tr>
            </thead>
            <tbody>
              {list.map((d) => (
                <tr
                  key={d.id}
                  className="cursor-pointer hover:bg-surface-2/60"
                  onClick={() =>
                    navigate({
                      to: "/trace/$id",
                      params: { id: String(d.id) },
                    })
                  }
                >
                  <Td
                    className="mono text-[12px] whitespace-nowrap text-fg-muted"
                    title={new Date(d.first_ts).toLocaleString()}
                  >
                    <span className="hidden xl:inline 2xl:hidden">
                      {new Date(d.first_ts).toLocaleDateString(undefined, {
                        month: "2-digit",
                        day: "2-digit",
                      })}{" "}
                    </span>
                    <span className="hidden 2xl:inline">
                      {new Date(d.first_ts).toLocaleDateString()}{" "}
                    </span>
                    {fmtTime(d.first_ts)}
                  </Td>
                  <Td className="truncate" title={kindLabel[d.kind] ?? d.kind}>
                    <span className="font-medium">{d.method}</span>{" "}
                    {d.video && (
                      <Badge
                        tone="info"
                        className="mr-1"
                        title="A video stream was offered and accepted in this call's SDP"
                      >
                        Video
                      </Badge>
                    )}
                    <span className="hidden text-[12px] text-fg-subtle 2xl:inline">
                      {kindLabel[d.kind] ?? d.kind}
                    </span>
                  </Td>
                  <Td className="truncate" title={d.from}>
                    <div className="mono truncate text-[12px]">{d.from}</div>
                    <DeviceLabel ids={[d.from]} className="block truncate" />
                  </Td>
                  <Td className="truncate" title={d.to}>
                    <div className="mono truncate text-[12px]">{d.to}</div>
                    <DeviceLabel ids={[d.to]} className="block truncate" />
                  </Td>
                  <Td>
                    <DialogAccess
                      mo={d.access_mo}
                      mt={d.access_mt}
                      kind={d.kind}
                    />
                  </Td>
                  <Td>
                    <div className="flex min-w-0 items-center gap-1.5">
                      <Badge
                        tone={stateTone(d.state, d.failed)}
                        className="shrink-0"
                      >
                        {d.state || "—"}
                      </Badge>
                      {d.final_status > 0 && (
                        <span
                          className="min-w-0 truncate text-[12px] text-fg-muted"
                          title={`${d.final_status} ${d.final_reason}`}
                        >
                          {d.final_status} {d.final_reason}
                        </span>
                      )}
                      <span className="shrink-0">
                        <WhyButton id={d.id} d={d} fmt={fmtTime} />
                      </span>
                    </div>
                  </Td>
                  <Td className="hidden text-right tabular-nums 2xl:table-cell">
                    {d.messages}
                  </Td>
                  <Td className="hidden text-right whitespace-nowrap tabular-nums text-fg-muted xl:table-cell">
                    {fmtDuration(d.duration_ms)}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      {st.data && st.data.captures.length > 0 && <Captures st={st.data} />}
      {startOpen && st.data && (
        <StartDialog
          st={st.data}
          onClose={() => setStartOpen(false)}
          onStarted={(d) => {
            qc.setQueryData(["trace", "status"], d);
            setStartOpen(false);
          }}
        />
      )}
      {settingsOpen && st.data && (
        <SettingsDialog st={st.data} onClose={() => setSettingsOpen(false)} />
      )}
    </Page>
  );
}

function StatusStrip({ st }: { st: TraceStatus }) {
  const s = st.session;
  const capture = st.captures.find((c) => c.id === s.capture_id);
  return (
    <Card className="mb-3 flex flex-wrap items-center gap-x-6 gap-y-2 px-4 py-3 text-[13px]">
      <div className="flex items-center gap-2">
        <Dot tone={s.active ? "ok" : "neutral"} pulse={s.active} />
        <span className="font-medium">
          {s.active ? "Tracing" : "Not tracing"}
        </span>
        {s.active && (
          <span className="text-fg-muted">
            {s.until
              ? `until ${new Date(s.until).toLocaleTimeString(undefined, { hour12: false })}`
              : "until stopped"}
            {s.scope !== "all" && ` · only ${s.scope} ${s.value}`}
          </span>
        )}
      </div>
      <div className="flex items-center gap-1.5">
        <span className="text-fg-subtle">siptrace</span>
        {st.roles.map((r) => (
          <Badge
            key={r.role}
            tone={r.error ? "warn" : r.enabled ? "ok" : "neutral"}
            title={
              r.error || (r.enabled ? "mirroring to the collector" : "off")
            }
          >
            {r.label}
          </Badge>
        ))}
      </div>
      <div className="flex items-center gap-1.5 text-fg-muted">
        <span className="text-fg-subtle">collector</span>
        {st.collector.listening ? (
          <span title={`HEP on ${st.collector.address}`}>
            {st.collector.received} received · {st.collector.duplicates}{" "}
            duplicates
            {st.collector.dropped > 0 && ` · ${st.collector.dropped} dropped`}
          </span>
        ) : (
          <Badge tone="err" title={st.collector.error}>
            not listening
          </Badge>
        )}
      </div>
      {s.active && s.sources.includes("capture") && (
        <div className="flex items-center gap-1.5 text-fg-muted">
          <span className="text-fg-subtle">capture</span>
          {capture ? (
            <span>
              {capture.state} on {capture.interfaces.join(", ")} ·{" "}
              {capture.frames} frames · {(capture.bytes / 1048576).toFixed(1)}{" "}
              MiB
            </span>
          ) : (
            "—"
          )}
        </div>
      )}
      {st.agent_error && (
        <Badge tone="warn" title={st.agent_error}>
          agent unavailable
        </Badge>
      )}
    </Card>
  );
}

function Captures({ st }: { st: TraceStatus }) {
  return (
    <Card className="mt-4 overflow-hidden">
      <CardHeader
        title="Packet captures"
        description="Kept by the agent (the last five). Keys and authentication vectors were removed from every frame before it was written."
      />
      <Table>
        <thead>
          <tr>
            <Th>Started</Th>
            <Th>Interfaces</Th>
            <Th>State</Th>
            <Th className="text-right">Frames</Th>
            <Th className="text-right">Masked</Th>
            <Th className="text-right">Size</Th>
            <Th />
          </tr>
        </thead>
        <tbody>
          {st.captures.map((c) => (
            <tr key={c.id}>
              <Td className="text-[12px] whitespace-nowrap">
                {new Date(c.started).toLocaleString()}
              </Td>
              <Td className="mono text-[12px]">{c.interfaces.join(", ")}</Td>
              <Td>
                <Badge
                  tone={
                    c.state === "running"
                      ? "info"
                      : c.state === "failed"
                        ? "err"
                        : "neutral"
                  }
                  title={c.reason}
                >
                  {c.state}
                </Badge>{" "}
                <span className="text-[12px] text-fg-subtle">{c.reason}</span>
                {c.dropped > 0 && (
                  <span className="ml-1 text-[12px] text-warn">
                    {c.dropped} dropped
                  </span>
                )}
              </Td>
              <Td className="text-right tabular-nums">{c.frames}</Td>
              <Td className="text-right tabular-nums">{c.masked}</Td>
              <Td className="text-right tabular-nums">
                {(c.bytes / 1048576).toFixed(1)} MiB
              </Td>
              <Td className="text-right">
                <a
                  href={withBase(`/api/v1/trace/captures/${c.id}/pcap`)}
                  className="inline-flex items-center gap-1 text-[12px] text-accent hover:underline"
                >
                  <Download className="size-3.5" /> pcap
                </a>
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </Card>
  );
}

const durations = [
  { v: 15, l: "15 minutes" },
  { v: 60, l: "1 hour" },
  { v: 240, l: "4 hours" },
  { v: 1440, l: "24 hours" },
  { v: 0, l: "Until stopped" },
];

function StartDialog({
  st,
  onClose,
  onStarted,
}: {
  st: TraceStatus;
  onClose: () => void;
  onStarted: (s: TraceStatus) => void;
}) {
  const [siptrace, setSiptrace] = useState(true);
  const [capture, setCapture] = useState(false);
  const [roles, setRoles] = useState<string[]>(st.roles.map((r) => r.role));
  const [ifaces, setIfaces] = useState<string[]>(
    st.interfaces.filter((i) => i.suggested).map((i) => i.name),
  );
  const [scope, setScope] = useState<"all" | "user" | "callid" | "ip">("all");
  const [value, setValue] = useState("");
  const [duration, setDuration] = useState(15);
  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/trace/start", {
          body: {
            sources: [
              ...(siptrace ? ["siptrace"] : []),
              ...(capture ? ["capture"] : []),
            ],
            roles,
            interfaces: capture ? ifaces : [],
            scope,
            value: scope === "all" ? "" : value,
            duration_min: duration,
          },
        }),
      ),
    onSuccess: onStarted,
  });
  const toggle = (list: string[], v: string) =>
    list.includes(v) ? list.filter((x) => x !== v) : [...list, v];

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Start tracing"
      description="Switching siptrace on and off is a runtime change on the CSCFs: nothing restarts and registered UEs are not affected."
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            loading={start.isPending}
            disabled={
              (!siptrace && !capture) ||
              (capture && ifaces.length === 0) ||
              (siptrace && roles.length === 0) ||
              (scope !== "all" && !value.trim())
            }
            onClick={() => start.mutate()}
          >
            <Play className="size-3.5" /> Start
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <ErrorBox error={start.error} />
        <div className="flex flex-col gap-2">
          <Switch
            checked={siptrace}
            onCheckedChange={setSiptrace}
            label="Mirrored SIP — every SIP message each CSCF (siptrace) and the PSTN gateway (HEP) sends and receives, including IPsec-protected traffic at the P-CSCF and the carrier side of PSTN calls"
          />
          {siptrace && (
            <div className="ml-11 flex gap-3">
              {st.roles.map((r) => (
                <label
                  key={r.role}
                  className="flex items-center gap-1.5 text-sm"
                >
                  <input
                    type="checkbox"
                    checked={roles.includes(r.role)}
                    onChange={() => setRoles(toggle(roles, r.role))}
                  />
                  {r.label}
                </label>
              ))}
            </div>
          )}
          <Switch
            checked={capture}
            onCheckedChange={setCapture}
            label="Packet capture — SIP and Diameter (Cx, Rx, Sh, Ro) on the chosen interfaces; downloadable as pcap"
          />
          {capture && (
            <div className="ml-11 flex flex-col gap-1">
              {st.interfaces.map((i) => (
                <label
                  key={i.name}
                  className="flex items-center gap-1.5 text-sm"
                >
                  <input
                    type="checkbox"
                    checked={ifaces.includes(i.name)}
                    onChange={() => setIfaces(toggle(ifaces, i.name))}
                  />
                  <span className="mono">{i.name}</span>
                  <span className="text-[12px] text-fg-subtle">
                    {i.addresses.join(", ")}
                  </span>
                  {i.suggested && <Badge tone="accent">IMS</Badge>}
                </label>
              ))}
              <p className="text-[12px] text-fg-subtle">
                Ports from the site:{" "}
                {st.ports.map((p) => `${p.from} (${p.kind})`).join(", ")}. Each
                capture is limited to 60 minutes and 64 MiB; it is restarted
                while the session lasts.
              </p>
            </div>
          )}
        </div>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Only">
            <Select
              value={scope}
              onChange={(e) => setScope(e.target.value as typeof scope)}
            >
              <option value="all">Everything</option>
              <option value="user">A user (number, IMSI, IMPU)</option>
              <option value="ip">An IP address</option>
              <option value="callid">One Call-ID</option>
            </Select>
          </Field>
          <Field label="For">
            <Select
              value={String(duration)}
              onChange={(e) => setDuration(Number(e.target.value))}
            >
              {durations.map((d) => (
                <option key={d.v} value={d.v}>
                  {d.l}
                </option>
              ))}
            </Select>
          </Field>
        </div>
        {scope !== "all" && (
          <Field
            label={
              scope === "ip"
                ? "IP address"
                : scope === "callid"
                  ? "Call-ID"
                  : "User"
            }
          >
            <Input value={value} onChange={(e) => setValue(e.target.value)} />
          </Field>
        )}
        {duration === 0 && (
          <Callout tone="warn">
            Tracing until stopped keeps mirroring every message; retention
            limits still apply.
          </Callout>
        )}
      </div>
    </Dialog>
  );
}

function SettingsDialog({
  st,
  onClose,
}: {
  st: TraceStatus;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [maxMessages, setMaxMessages] = useState(st.settings.max_messages);
  const [maxAge, setMaxAge] = useState(st.settings.max_age_hours);
  const [confirmClear, setConfirmClear] = useState(false);
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT("/trace/settings", {
          body: { max_messages: maxMessages, max_age_hours: maxAge },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["trace"] });
      onClose();
    },
  });
  const clear = useMutation({
    mutationFn: () => unwrap(api.DELETE("/trace/messages")),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["trace"] });
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Trace retention"
      description="Messages are stored in the EasyIMS database; the oldest are deleted beyond either limit (checked every minute)."
      footer={
        <>
          <Button
            variant="ghost"
            className="mr-auto"
            onClick={() => setConfirmClear(true)}
          >
            <Trash2 className="size-3.5" /> Delete everything
          </Button>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            loading={save.isPending}
            onClick={() => save.mutate()}
          >
            Save
          </Button>
        </>
      }
    >
      <div className="grid grid-cols-2 gap-3">
        <ErrorBox error={save.error ?? clear.error} className="col-span-2" />
        <Field label="Keep at most (messages)" hint="1,000 – 2,000,000">
          <Input
            type="number"
            value={maxMessages}
            onChange={(e) => setMaxMessages(Number(e.target.value))}
          />
        </Field>
        <Field label="Keep for (hours)" hint="1 – 720">
          <Input
            type="number"
            value={maxAge}
            onChange={(e) => setMaxAge(Number(e.target.value))}
          />
        </Field>
        <p className="col-span-2 text-[12px] text-fg-subtle">
          {st.messages} messages in {st.dialogs} dialogs
          {st.oldest && `, oldest ${new Date(st.oldest).toLocaleString()}`}.
        </p>
      </div>
      <Confirm
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title="Delete every traced message?"
        confirmLabel="Delete"
        danger
        loading={clear.isPending}
        onConfirm={() => clear.mutate()}
      >
        The call list and all stored messages are removed. Packet captures held
        by the agent are not affected.
      </Confirm>
    </Dialog>
  );
}
