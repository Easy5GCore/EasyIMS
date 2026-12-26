import { useEffect, useState } from "react";
import { CircleAlert, CheckCircle2, Info, Plus, Trash2 } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtRelative } from "@/lib/utils";
import type { MetricsTarget } from "@/lib/wifipage";
import {
  Button,
  Callout,
  Card,
  CardHeader,
  Dot,
  Input,
  Select,
} from "@/components/ui";
import { Cell, N, Split } from "@/components/overview/parts";
import { useLiveQuery } from "@/lib/live";

// The packet core's read-only status, from the core functions' own
// Prometheus metrics (GET /packet-core/status). Shown on the Packet core
// page and, smaller, on the Overview.

export type CoreStatus = Schemas["CoreCoreStatus"];
type Signal = Schemas["CoreSignal"];

export const nfNames: Record<MetricsTarget["nf"], string> = {
  mme: "MME",
  amf: "AMF",
  smf: "SMF",
  upf: "UPF",
  pcf: "PCF",
};

export function useCoreStatus(enabled: boolean) {
  return useLiveQuery({
    topic: "status:core-status",
    queryKey: ["packet-core-status"],
    queryFn: () => unwrap(api.GET("/packet-core/status")),
    enabled,
    refetchInterval: 5000,
  });
}

const num = (v: number | undefined) => (v === undefined ? "—" : String(v));

/** SignalList is the plain-language observations, worst first. */
export function SignalList({ signals }: { signals: Signal[] }) {
  const order = { err: 0, warn: 1, info: 2, ok: 3 } as const;
  const sorted = [...signals].sort((a, b) => order[a.level] - order[b.level]);
  return (
    <ul className="space-y-1.5">
      {sorted.map((s, i) => (
        <li key={i} className="flex items-start gap-2 text-[13px]">
          {s.level === "ok" ? (
            <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-label="ok" />
          ) : s.level === "info" ? (
            <Info className="mt-0.5 size-4 shrink-0 text-info" aria-label="note" />
          ) : (
            <CircleAlert
              className={`mt-0.5 size-4 shrink-0 ${s.level === "err" ? "text-err" : "text-warn"}`}
              aria-label={s.level === "err" ? "problem" : "warning"}
            />
          )}
          <span>{s.text}</span>
        </li>
      ))}
    </ul>
  );
}

/** worst is the tone of the worst signal. */
export function worstTone(signals: Signal[]): "ok" | "warn" | "err" | "neutral" {
  if (signals.some((s) => s.level === "err")) return "err";
  if (signals.some((s) => s.level === "warn")) return "warn";
  return signals.length ? "ok" : "neutral";
}

/** StatusFigures are the numbers, 4G then 5G then the core's sessions. */
export function StatusFigures({
  s,
  className = "grid-cols-2 xl:grid-cols-4",
}: {
  s: CoreStatus;
  className?: string;
}) {
  const quiet4 = s.quiet_4g_minutes ?? 0;
  const quiet5 = s.quiet_5g_minutes ?? 0;
  const has4 = s.radios_4g !== undefined;
  const has5 = s.radios_5g !== undefined;
  return (
    <Split className={className}>
      {has4 && (
        <>
          <Cell
            label="4G radios"
            value={num(s.radios_4g)}
            tone={s.radios_4g === 0 ? "warn" : "ok"}
            sub="eNBs on the MME"
            tip="eNBs with an S1 connection to the MME (Open5GS metric enb). The core doesn't label them, so there's no count per radio."
          />
          <Cell
            label="4G phones"
            value={num(s.ues_4g)}
            tone={
              s.ues_4g === 0 && (s.radios_4g ?? 0) > 0 && quiet4 >= 15
                ? "warn"
                : "neutral"
            }
            sub={
              s.sessions_4g !== undefined ? (
                <>
                  <N>{s.sessions_4g}</N> PDN sessions
                </>
              ) : undefined
            }
            tip="UEs with a signalling connection through an eNB right now (enb_ue): idle phones are attached but not counted. PDN sessions (mme_session) are what the MME holds, idle or not."
          />
        </>
      )}
      {has5 && (
        <>
          <Cell
            label="5G radios"
            value={num(s.radios_5g)}
            tone={s.radios_5g === 0 ? "warn" : "ok"}
            sub="gNBs on the AMF"
            tip="gNBs with an NG connection to the AMF (Open5GS metric gnb). The core doesn't label them, so there's no count per radio."
          />
          <Cell
            label="5G phones"
            value={num(s.registered_5g)}
            tone={
              s.registered_5g === 0 && (s.radios_5g ?? 0) > 0 && quiet5 >= 15
                ? "warn"
                : "neutral"
            }
            sub={
              s.ues_5g !== undefined ? (
                <>
                  <N>{s.ues_5g}</N> connected now
                </>
              ) : undefined
            }
            tip="UEs registered at the AMF (fivegs_amffunction_rm_registeredsubnbr, all slices), and how many have a signalling connection through a gNB right now (ran_ue)."
          />
        </>
      )}
      {(s.pdn_sessions !== undefined || s.pdu_sessions !== undefined) && (
        <Cell
          label="Sessions"
          value={num((s.pdn_sessions ?? 0) + (s.pdu_sessions ?? 0))}
          sub={
            <>
              <N>{s.pdn_sessions ?? 0}</N> PDN · <N>{s.pdu_sessions ?? 0}</N> PDU
            </>
          }
          tip="Data sessions at the SMF: 4G PDN sessions (gtp2_sessions_active) and 5G PDU sessions (fivegs_smffunction_sm_sessionnbr, all slices). Every phone has one for the internet and one for the ims APN."
        />
      )}
      {s.upf_sessions !== undefined && (
        <Cell
          label="UPF sessions"
          value={num(s.upf_sessions)}
          sub={
            s.bearers !== undefined ? (
              <>
                <N>{s.bearers}</N> bearers at the SMF
              </>
            ) : undefined
          }
          tip="PFCP sessions at the UPF (fivegs_upffunction_upf_sessionnbr): the user-plane state the SMF has installed. Bearers are the SMF's bearer count (bearers_active)."
        />
      )}
      {s.pcf_sessions !== undefined && (
        <Cell
          label="PCF sessions"
          value={num(s.pcf_sessions)}
          sub="policy associations"
          tip="Policy associations at the PCF (fivegs_pcffunction_pa_sessionnbr)."
        />
      )}
    </Split>
  );
}

/** MetricsEditor sets where each function's metrics are read. */
export function MetricsEditor({
  value,
  saving,
  error,
  onSave,
}: {
  value: MetricsTarget[];
  saving: boolean;
  error?: string;
  onSave: (v: MetricsTarget[]) => void;
}) {
  const [rows, setRows] = useState<MetricsTarget[]>(value);
  useEffect(() => setRows(value), [value]);
  const used = new Set(rows.map((r) => r.nf));
  const free = (Object.keys(nfNames) as MetricsTarget["nf"][]).filter(
    (n) => !used.has(n),
  );
  const dirty = JSON.stringify(rows) !== JSON.stringify(value);
  const set = (i: number, p: Partial<MetricsTarget>) =>
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...p } : r)));
  return (
    <div className="space-y-3">
      {rows.length === 0 && (
        <p className="text-[12.5px] text-fg-muted">
          No endpoint set. Add the MME and AMF at least: they report the radios
          and phones.
        </p>
      )}
      {rows.map((r, i) => (
        <div key={i} className="flex flex-wrap items-center gap-2">
          <Select
            aria-label="Core function"
            className="w-24"
            value={r.nf}
            onChange={(e) => set(i, { nf: e.target.value as MetricsTarget["nf"] })}
          >
            {[r.nf, ...free].map((n) => (
              <option key={n} value={n}>
                {nfNames[n]}
              </option>
            ))}
          </Select>
          <Input
            aria-label={`${nfNames[r.nf]} metrics address`}
            className="mono max-w-64 flex-1"
            placeholder="10.100.0.30:9090"
            value={r.address}
            onChange={(e) => set(i, { address: e.target.value.trim() })}
          />
          <Button
            size="sm"
            variant="ghost"
            aria-label={`Remove the ${nfNames[r.nf]} endpoint`}
            onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))}
          >
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      ))}
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          disabled={free.length === 0}
          onClick={() =>
            setRows((rs) => [...rs, { nf: free[0], address: "" }])
          }
        >
          <Plus className="size-3.5" /> Add endpoint
        </Button>
        <Button
          size="sm"
          variant="primary"
          disabled={!dirty}
          loading={saving}
          onClick={() => onSave(rows)}
        >
          Save endpoints
        </Button>
        {dirty && (
          <Button size="sm" variant="ghost" onClick={() => setRows(value)}>
            Discard
          </Button>
        )}
      </div>
      {error && <p className="text-[12.5px] text-err">{error}</p>}
      <p className="text-[12px] text-fg-subtle">
        host:port of each function's <span className="mono">metrics:</span>{" "}
        server in its yaml (Open5GS default port 9090). EasyIMS only reads{" "}
        <span className="mono">/metrics</span> over HTTP, once every 30
        seconds; it must be an address EasyIMS can reach, not the default{" "}
        <span className="mono">127.0.0.x</span>, which only listens on the core
        host.
      </p>
    </div>
  );
}

/** CoreStatusCard is the Packet core page's status card. */
export function CoreStatusCard({
  status,
  metrics,
  canWrite,
  saving,
  error,
  onSave,
}: {
  status?: CoreStatus;
  metrics: MetricsTarget[];
  canWrite: boolean;
  saving: boolean;
  error?: string;
  onSave: (v: MetricsTarget[]) => void;
}) {
  const [edit, setEdit] = useState(metrics.length === 0);
  const s = status;
  return (
    <Card>
      <CardHeader
        title="Core status"
        description={
          s?.configured
            ? `Read-only, from the core's own metrics. Read ${fmtRelative(s.at)}.`
            : "What the core reports about radios, phones and sessions. Read-only: EasyIMS only reads the core's metrics."
        }
        actions={
          canWrite && (
            <Button size="sm" onClick={() => setEdit((e) => !e)}>
              {edit ? "Hide endpoints" : "Metrics endpoints"}
            </Button>
          )
        }
      />
      <div className="space-y-4 p-4">
        {s?.configured && s.signals.length > 0 && (
          <SignalList signals={s.signals} />
        )}
        {s?.configured && <StatusFigures s={s} className="grid-cols-2 xl:grid-cols-5" />}
        {s?.configured && (
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-[12px] text-fg-muted">
            {s.targets.map((t) => (
              <span key={t.nf} className="inline-flex items-center gap-1.5">
                <Dot tone={t.reachable ? "ok" : "err"} />
                {nfNames[t.nf as keyof typeof nfNames]} <span className="mono">{t.address}</span>
                {t.reachable ? `${t.latency_ms} ms` : "unreachable"}
              </span>
            ))}
          </div>
        )}
        {s?.configured && (
          <p className="text-[12px] text-fg-subtle">
            Counts are totals: Open5GS's metrics don't say which radio a phone
            is on. "No phone for N minutes" comes from EasyIMS's own
            observations (since it started or the endpoints changed); it
            warns after 15 minutes.
          </p>
        )}
        {!s?.configured && !edit && (
          <Callout tone="info">
            No metrics endpoint is set, so there's no status. Set the MME's and
            AMF's metrics addresses to see radios, phones and sessions here and
            on the Overview.
          </Callout>
        )}
        {edit && canWrite && (
          <div className="rounded-md border border-line bg-surface-2 p-3">
            <h4 className="mb-2 text-[13px] font-semibold">Metrics endpoints</h4>
            <MetricsEditor
              value={metrics}
              saving={saving}
              error={error}
              onSave={onSave}
            />
          </div>
        )}
      </div>
    </Card>
  );
}

