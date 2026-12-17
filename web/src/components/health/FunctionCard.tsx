// One IMS function on the Health page: a split card with its status, the
// figures its daemon reports, its systemd units, its checks, sockets,
// Diameter peers and latest error lines, and links to where to go next.
//
// Every card has the same height from md up (CARD_H), so the page's one grid
// of cards stays aligned: the header, the problems and the links stay put and
// the figures and details scroll inside the card. On a narrow screen (one
// column) a card takes its own height and only its details scroll.
import { useEffect, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { fmtBytes, fmtDuration, fmtRelative, cn } from "@/lib/utils";
import { useCan } from "@/lib/auth";
import type { Schemas } from "@/lib/api";
import { Badge, Dot, Tip } from "@/components/ui";
import { CrashAck } from "@/components/health/crashes";
import { PeerCause } from "@/components/health/PeerCause";
import { Cell, Split, drill } from "@/components/overview/parts";
import {
  anchorOf,
  cpuText,
  groupLogs,
  groupOf,
  groupSockets,
  metricTip,
  unitUptime,
  type NF,
  type UnitBrief,
} from "@/lib/healthpage";

type Check = Schemas["HealthCheck"];
type Peer = Schemas["DiameterPeer"];
type HTTPPeer = Schemas["HTTPPeer"];
type Tone = "ok" | "warn" | "err" | "neutral";

const statusTone = {
  ok: "ok",
  warn: "warn",
  down: "err",
  off: "neutral",
} as const;
const statusLabel = {
  ok: "Healthy",
  warn: "Needs attention",
  down: "Down",
  off: "Not running",
} as const;
const statusTip = {
  ok: "Every service of this function is running and its own checks pass.",
  warn: "The services run, but a check found something to look at: see the problems on this card.",
  down: "A service of this function is not running.",
  off: "None of this function's services is running (it is switched off or was never started).",
} as const;
/** The height of every function card from md up. */
const CARD_H = "md:h-[32rem]";

const checkTone: Record<Check["result"], Tone> = {
  ok: "ok",
  warn: "warn",
  err: "err",
  off: "neutral",
};

/** Fillers complete the last row of a Split so the 1 px lines stay even. */
function Fillers({ n }: { n: number }) {
  const two = (2 - (n % 2)) % 2;
  const three = (3 - (n % 3)) % 3;
  return (
    <>
      {Array.from({ length: two }).map((_, i) => (
        <div key={`a${i}`} className="bg-surface sm:hidden" />
      ))}
      {Array.from({ length: three }).map((_, i) => (
        <div key={`b${i}`} className="hidden bg-surface sm:block" />
      ))}
    </>
  );
}

/** Scroller is a part of a card that may scroll (inner); while more of it is
 * below the visible part, a fade at its bottom says so. The fade sits in a
 * relative wrapper (outer) that has the scroller's visible size. */
function Scroller({
  outer,
  inner,
  children,
}: {
  outer?: string;
  inner: string;
  children: React.ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [below, setBelow] = useState(false);
  // No dependencies: the content changes with every refresh, so this
  // re-measures after each render; setBelow only renders on a change.
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const update = () =>
      setBelow(el.scrollHeight - el.scrollTop - el.clientHeight > 2);
    update();
    el.addEventListener("scroll", update, { passive: true });
    const ro = new ResizeObserver(update);
    ro.observe(el);
    for (const c of Array.from(el.children)) ro.observe(c);
    return () => {
      el.removeEventListener("scroll", update);
      ro.disconnect();
    };
  });
  return (
    <div className={cn("relative", outer)}>
      <div ref={ref} className={inner}>
        {children}
      </div>
      {below && (
        <div
          aria-hidden
          className="pointer-events-none absolute inset-x-0 bottom-0 z-[2] h-8 bg-linear-to-t from-surface to-transparent"
        />
      )}
    </div>
  );
}

function SectionHead({
  children,
  tip,
  right,
}: {
  children: React.ReactNode;
  tip: React.ReactNode;
  right?: React.ReactNode;
}) {
  // Sticky in the card's scrolling body, so a long list keeps its title.
  return (
    <div className="sticky top-0 z-[1] bg-surface">
      <div className="flex items-center gap-2 bg-surface-2/50 px-4 py-1.5">
        <Tip content={tip}>
          <h3 className="label-caps cursor-default">{children}</h3>
        </Tip>
        {right && (
          <span className="ml-auto text-[11.5px] text-fg-muted">{right}</span>
        )}
      </div>
    </div>
  );
}

function Fact({
  tip,
  children,
  className,
}: {
  tip: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <Tip content={tip}>
      <span className={cn("cursor-default whitespace-nowrap", className)}>
        {children}
      </span>
    </Tip>
  );
}

function UnitRow({ u, now }: { u: UnitBrief; now: number }) {
  const tone: Tone =
    u.active === "active" ? "ok" : u.active === "failed" ? "err" : "neutral";
  const up = unitUptime(u, now);
  const cpu = cpuText(u.cpu_seconds);
  return (
    <li className="bg-surface px-4 py-2">
      <div className="flex items-center gap-2">
        <Dot tone={tone} />
        <span className="mono min-w-0 flex-1 truncate text-[12.5px]">
          {u.name}
        </span>
        <Fact
          tip={`systemd's state of the unit (active/sub-state). "running" is a service with a live main process.`}
          className={cn(
            "text-[12px]",
            tone === "err" ? "text-err" : "text-fg-muted",
          )}
        >
          {u.active}
          {u.sub && u.sub !== u.active ? ` (${u.sub})` : ""}
        </Fact>
      </div>
      <div className="mt-0.5 flex flex-wrap gap-x-3 gap-y-0.5 pl-4 text-[11.5px] text-fg-muted">
        {up !== undefined && (
          <Fact tip="How long the unit has been active since its last start (systemd ActiveEnterTimestamp).">
            up {fmtDuration(up)}
          </Fact>
        )}
        {u.main_pid > 0 && (
          <Fact tip="Process id of the unit's main process (systemd MainPID).">
            PID {u.main_pid}
          </Fact>
        )}
        {u.active === "active" && u.memory > 0 && (
          <Fact tip="Memory the unit's cgroup uses now (systemd MemoryCurrent).">
            {fmtBytes(u.memory)}
          </Fact>
        )}
        {cpu && (
          <Fact tip="CPU time the unit used since it started (systemd CPUUsageNSec).">
            {cpu} CPU
          </Fact>
        )}
        <Fact
          tip="How many times systemd restarted the unit automatically since it was last started by hand (systemd NRestarts)."
          className={u.restarts > 0 ? "text-warn" : undefined}
        >
          {u.restarts} restart{u.restarts === 1 ? "" : "s"}
        </Fact>
        {u.enabled && (
          <Fact tip="Whether the unit starts at boot (systemd unit file state). Static units are started by other units.">
            {u.enabled}
          </Fact>
        )}
      </div>
    </li>
  );
}

function CheckRow({ c }: { c: Check }) {
  return (
    <li className="flex items-start gap-2 bg-surface px-4 py-1.5 text-[12.5px]">
      <span className="mt-1.5">
        <Dot tone={checkTone[c.result]} />
      </span>
      <div className="min-w-0 flex-1">
        <span className="font-medium">{c.name}</span>
        <span
          className={cn(
            "ml-2 break-words text-[12px]",
            c.result === "err"
              ? "text-err"
              : c.result === "warn"
                ? "text-warn"
                : "text-fg-muted",
          )}
        >
          {c.detail}
        </span>
      </div>
      <Tip content={`Checked ${new Date(c.at).toLocaleString()}`}>
        <span className="shrink-0 cursor-default text-[11.5px] text-fg-subtle">
          {fmtRelative(c.at)}
        </span>
      </Tip>
    </li>
  );
}

function Peers({ peers }: { peers: Peer[] }) {
  return (
    <ul className="grid gap-px">
      {peers.map((p) => (
        <li
          key={p.peer}
          className="flex flex-wrap items-center gap-x-3 gap-y-0.5 bg-surface px-4 py-1.5 text-[12.5px]"
        >
          <span className="mono min-w-0 flex-1 truncate">{p.peer}</span>
          <Tip content="The Diameter state machine of the connection: I_Open (we connected) or R_Open (they connected) is up.">
            <span className="cursor-default">
              <Badge tone={p.disabled ? "neutral" : p.up ? "ok" : "err"}>
                {p.disabled ? "disabled" : p.state}
              </Badge>
            </span>
          </Tip>
          {p.apps.length > 0 && (
            <Tip content="The Diameter applications the peer advertised in its capabilities exchange.">
              <span className="cursor-default text-[11.5px] text-fg-muted">
                {p.apps.join(", ")}
              </span>
            </Tip>
          )}
          {p.diagnosis && <PeerCause d={p.diagnosis} className="basis-full" />}
        </li>
      ))}
    </ul>
  );
}

/** HTTPPeers lists the peers reached over HTTP (N5 to the SCP); the cause
 * shows while one is down. */
function HTTPPeers({ peers }: { peers: HTTPPeer[] }) {
  return (
    <ul className="grid gap-px">
      {peers.map((p) => (
        <li
          key={p.name + p.address}
          className="flex flex-wrap items-center gap-x-3 gap-y-0.5 bg-surface px-4 py-1.5 text-[12.5px]"
        >
          <span className="min-w-0 flex-1 truncate">
            {p.name} <span className="mono text-fg-muted">{p.address}</span>
          </span>
          <Tip content="A TCP connection to the peer, tried by the agent (cached for 20 seconds).">
            <span className="cursor-default">
              <Badge tone={p.up ? "ok" : "err"}>{p.up ? "reachable" : "not reachable"}</Badge>
            </span>
          </Tip>
          {p.diagnosis && <PeerCause d={p.diagnosis} className="basis-full" />}
        </li>
      ))}
    </ul>
  );
}

export function FunctionCard({
  f,
  peers,
  httpPeers = [],
  now,
}: {
  f: NF;
  peers: Peer[];
  httpPeers?: HTTPPeer[];
  now: number;
}) {
  const can = useCan();
  const tone = statusTone[f.status];
  const active = f.units.filter((u) => u.active === "active");
  const mem = active.reduce((a, u) => a + u.memory, 0);
  const cpu = active.reduce((a, u) => a + (u.cpu_seconds ?? 0), 0);
  const restarts = f.units.reduce((a, u) => a + u.restarts, 0);
  const ups = active
    .map((u) => unitUptime(u, now))
    .filter((x): x is number => x !== undefined);
  const uptime = f.uptime ?? (ups.length ? Math.min(...ups) : undefined);

  type C = {
    label: string;
    value: string;
    tone?: "warn" | "err";
    tip: string;
    sub?: string;
  };
  const cells: C[] = f.metrics.map((m) => ({
    label: m.label,
    value: m.value,
    tone: m.tone === "warn" || m.tone === "err" ? m.tone : undefined,
    tip: metricTip(m.label, f.name),
  }));
  if (uptime)
    cells.push({
      label: "Uptime",
      value: fmtDuration(uptime),
      tip: f.uptime
        ? "How long the daemon reports it has been running (its own uptime counter)."
        : "How long the function's youngest running service has been up.",
      sub: f.uptime ? "daemon" : "youngest service",
    });
  if (mem > 0)
    cells.push({
      label: "Memory",
      value: fmtBytes(mem),
      tip: "Memory used by the function's running services (systemd cgroup accounting).",
      sub: `${active.length} service${active.length === 1 ? "" : "s"}`,
    });
  if (cpu > 0)
    cells.push({
      label: "CPU time",
      value: cpuText(cpu),
      tip: "CPU time the function's services used since they were last started (systemd cgroup accounting).",
    });
  if (f.units.length > 0)
    cells.push({
      label: "Restarts",
      value: String(restarts),
      tone: restarts > 0 ? "warn" : undefined,
      tip: "Automatic restarts by systemd since each service was last started by hand, summed over the function's services.",
    });

  const own = peers.filter((p) => p.from === f.name);
  const ownHTTP = httpPeers.filter((p) => p.from === f.name);
  const checksBad = f.checks.filter(
    (c) => c.result === "warn" || c.result === "err",
  ).length;
  const sip = f.group === "signalling" || f.group === "media";
  const unitsParam = f.units.map((u) => u.name).join(",");
  const group = groupOf(f);

  return (
    <section
      id={anchorOf(f)}
      className={cn(
        "panel flex min-w-0 scroll-mt-4 flex-col overflow-hidden",
        CARD_H,
        f.status === "down" && "border-err/60",
        f.status === "warn" && "border-warn/60",
      )}
    >
      <div className="flex shrink-0 items-start gap-3 bg-surface px-4 py-3">
        <div className="min-w-0 flex-1">
          {group && (
            <Tip content={group.note}>
              <p className="w-fit cursor-default text-[10.5px] leading-4 font-semibold tracking-wider text-fg-subtle uppercase">
                {group.title}
              </p>
            </Tip>
          )}
          <div className="flex items-center gap-2">
            <Dot tone={tone} pulse={f.status === "ok"} />
            <h2 className="truncate text-[14px] font-semibold">{f.name}</h2>
          </div>
          {/* Kept when empty, so every header has the same height and the
              figures of neighbouring cards line up. */}
          <p className="mono mt-0.5 h-4 truncate text-[11.5px] leading-4 text-fg-muted">
            {f.fqdn}
            {f.fqdn && f.version ? " · " : ""}
            {f.version && (
              <Tip content="The version the daemon or the EasyIMS build reports.">
                <span className="cursor-default">{f.version}</span>
              </Tip>
            )}
          </p>
        </div>
        <Tip content={statusTip[f.status]}>
          <span className="cursor-default">
            <Badge tone={tone}>{statusLabel[f.status]}</Badge>
          </span>
        </Tip>
      </div>

      {f.problems.length > 0 && (
        <ul
          className={cn(
            "max-h-24 shrink-0 space-y-1 overflow-y-auto border-t border-line px-4 py-2.5 text-[12.5px]",
            f.status === "down"
              ? "bg-err-soft text-err"
              : "bg-warn-soft text-warn",
          )}
        >
          {f.problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}

      {/* The body: from md up it fills the card's fixed height and scrolls. */}
      <Scroller
        outer="flex min-h-0 flex-1 flex-col border-t border-line bg-surface"
        inner="min-h-0 flex-1 divide-y divide-line md:overflow-y-auto"
      >
        {cells.length > 0 && (
          <Split className="grid-cols-2 sm:grid-cols-3">
            {cells.map((c) => (
              <Cell
                key={c.label}
                dense
                label={c.label}
                value={
                  c.value.length > 9 ? (
                    <span className="text-[15px]">{c.value}</span>
                  ) : (
                    c.value
                  )
                }
                tone={c.tone}
                sub={c.sub}
                // The label comes first: in a narrow card it is cut short.
                tip={
                  <>
                    <span className="font-semibold">{c.label}</span>: {c.tip}
                  </>
                }
              />
            ))}
            <Fillers n={cells.length} />
          </Split>
        )}

        {/* The details: on a narrow screen they scroll on their own. */}
        <Scroller inner="divide-y divide-line max-md:max-h-[21rem] max-md:overflow-y-auto">
          {f.units.length > 0 && (
            <div>
              <SectionHead
                tip="The systemd services that make up this function, with what systemd knows about each."
                right={`${active.length} of ${f.units.length} running`}
              >
                Services
              </SectionHead>
              <ul className="grid gap-px bg-line">
                {f.units.map((u) => (
                  <UnitRow key={u.name} u={u} now={now} />
                ))}
              </ul>
            </div>
          )}

          {f.checks.length > 0 && (
            <div>
              <SectionHead
                tip="What was checked in this refresh: service states, Diameter peers and any figure flagged as a warning."
                right={
                  checksBad > 0
                    ? `${checksBad} of ${f.checks.length} need attention`
                    : `${f.checks.length} passing`
                }
              >
                Checks
              </SectionHead>
              <ul className="grid gap-px bg-line">
                {f.checks
                  .filter((c) => c.result !== "ok" || f.checks.length <= 4)
                  .map((c) => (
                    <CheckRow key={c.name} c={c} />
                  ))}
              </ul>
              {f.checks.length > 4 &&
                f.checks.some((c) => c.result === "ok") && (
                  <details className="border-t border-line bg-surface">
                    <summary className="cursor-pointer px-4 py-1.5 text-[12px] text-accent select-none hover:underline">
                      {f.checks.filter((c) => c.result === "ok").length} passing
                      checks
                    </summary>
                    <ul className="grid gap-px bg-line">
                      {f.checks
                        .filter((c) => c.result === "ok")
                        .map((c) => (
                          <CheckRow key={c.name} c={c} />
                        ))}
                    </ul>
                  </details>
                )}
            </div>
          )}

          {own.length > 0 && (
            <div>
              <SectionHead
                tip="This function's Diameter connections (Cx to the HSS, Rx to the PCRF, Ro to the OCS, N5), read from the Kamailio cdp module."
                right={`${own.filter((p) => p.up).length} of ${own.length} up`}
              >
                Diameter peers
              </SectionHead>
              <div className="bg-line">
                <Peers peers={own} />
              </div>
            </div>
          )}

          {ownHTTP.length > 0 && (
            <div>
              <SectionHead
                tip="Peers this function reaches over HTTP (N5 to the packet core's SCP), checked with a TCP connection. The cause shows while one is down."
                right={`${ownHTTP.filter((p) => p.up).length} of ${ownHTTP.length} reachable`}
              >
                HTTP peers
              </SectionHead>
              <div className="bg-line">
                <HTTPPeers peers={ownHTTP} />
              </div>
            </div>
          )}

          {f.listeners.length > 0 && (
            <div>
              <SectionHead tip="Sockets the function's processes listen on (TCP) or have bound (UDP), read from the kernel's socket tables.">
                Listening sockets
              </SectionHead>
              <div className="flex flex-wrap gap-1.5 bg-surface px-4 py-2">
                {groupSockets(f.listeners).map((g) => (
                  <Tip
                    key={`${g.proto}${g.addr}`}
                    content={`${g.proto.toUpperCase()} on ${g.addr === "*" ? "every address" : g.addr}, ports ${g.ports}`}
                  >
                    <span className="mono cursor-default rounded bg-surface-2 px-1.5 py-0.5 text-[11.5px] text-fg-muted">
                      {g.proto} {g.addr}:{g.ports}
                    </span>
                  </Tip>
                ))}
              </div>
            </div>
          )}

          {f.logs.length > 0 && (
            <div>
              <SectionHead
                tip="The newest error-level lines (syslog priority 3 and worse) of this function's services. Secrets are redacted by the agent; long numbers such as IMSIs and phone numbers are masked."
                right="subscriber numbers masked"
              >
                Latest errors
              </SectionHead>
              <ul className="grid gap-px bg-line">
                {groupLogs(f.logs)
                  .slice(0, 4)
                  .map(({ line: l, count }, i) => (
                    <li
                      key={i}
                      className="bg-surface px-4 py-1.5 text-[11.5px] leading-snug"
                    >
                      <span className="text-fg-subtle">
                        <Tip content={new Date(l.ts).toLocaleString()}>
                          <span className="cursor-default">
                            {fmtRelative(l.ts)}
                          </span>
                        </Tip>{" "}
                        {l.unit.replace(/\.service$/, "")}
                        {count > 1 && (
                          <Tip content="Lines among the newest few that differ only in their numbers are folded into one.">
                            <span className="ml-2 cursor-default text-warn">
                              +{count - 1} similar
                            </span>
                          </Tip>
                        )}
                      </span>
                      <p className="mono mt-0.5 break-words text-fg-muted">
                        {l.message}
                      </p>
                    </li>
                  ))}
              </ul>
            </div>
          )}

          {f.crashes && (
            <div className="bg-surface px-4 py-2.5">
              <CrashAck name={f.name} crashes={f.crashes} />
            </div>
          )}
        </Scroller>
      </Scroller>

      <div className="mt-auto flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-t border-line bg-surface px-4 py-2">
        {f.key === "backup" ? (
          <Link to="/system" search={{ tab: "backup" }} className={drill}>
            Backup &amp; restore
          </Link>
        ) : f.component ? (
          <Link
            to="/config/$component"
            params={{ component: f.component }}
            className={drill}
          >
            Configuration
          </Link>
        ) : null}
        {f.key === "charging" && (
          <Link to="/charging" search={{ tab: "status" }} className={drill}>
            Charging status
          </Link>
        )}
        {unitsParam && can("logs.read") && (
          <Link to="/logs" search={{ unit: unitsParam }} className={drill}>
            Logs
          </Link>
        )}
        {sip && can("logs.read") && (
          <Link to="/trace" className={drill}>
            SIP trace
          </Link>
        )}
        {(f.group === "signalling" ||
          f.group === "media" ||
          f.key === "monitoring") && (
          <Link to="/dashboards" className={drill}>
            Grafana
          </Link>
        )}
      </div>
    </section>
  );
}
