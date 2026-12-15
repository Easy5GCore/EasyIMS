// The top of the Health page: KPI cards, the list of problems (each links to
// its function's card), the host card and the heading of the function cards.
import { Link } from "@tanstack/react-router";
import {
  Activity,
  AlertTriangle,
  Clock,
  HeartPulse,
  RotateCcw,
  Server,
} from "lucide-react";
import { fmtBytes, fmtDuration } from "@/lib/utils";
import type { Schemas } from "@/lib/api";
import { Dot, Tip } from "@/components/ui";
import {
  Cell,
  KpiCard,
  Meter,
  N,
  Split,
  SplitCard,
} from "@/components/overview/parts";
import { anchorOf, type GroupStat, type Summary as S } from "@/lib/healthpage";

type Host = Schemas["HostDetail"];

/** goTo scrolls to a function's card and flashes its outline. */
export function goTo(id: string) {
  const el = document.getElementById(id);
  if (!el) return;
  el.scrollIntoView({ behavior: "smooth", block: "start" });
  el.classList.add("ring-2", "ring-accent");
  window.setTimeout(() => el.classList.remove("ring-2", "ring-accent"), 1600);
}

export function Kpis({ s }: { s: S }) {
  const bad = s.total - s.healthy;
  return (
    <div className="mb-4 grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
      <KpiCard
        label="Functions healthy"
        value={`${s.healthy}/${s.total}`}
        tone={s.down > 0 ? "err" : bad > 0 ? "warn" : "ok"}
        icon={<HeartPulse />}
        sub={
          bad === 0 ? (
            "all running and passing their checks"
          ) : (
            <>
              <N tone="err">{s.down}</N> down · <N tone="warn">{s.warn}</N> need
              attention
              {bad - s.down - s.warn > 0 && (
                <> · {bad - s.down - s.warn} not running</>
              )}
            </>
          )
        }
        tip="IMS functions and platform services whose status is Healthy, out of all that are listed here. Switched-off optional functions count as not healthy only when installed."
      />
      <KpiCard
        label="Problems"
        value={s.problems.length}
        tone={s.problems.length > 0 ? "warn" : "ok"}
        icon={<AlertTriangle />}
        sub={
          s.problems.length === 0
            ? "none found in this refresh"
            : "listed below, each links to its card"
        }
        tip="Problems found by the checks of all functions in this refresh: a service that isn't running, a Diameter peer that is down, a recent crash, a figure over its limit."
      />
      <KpiCard
        label="Restarts"
        value={s.restarts}
        tone={s.crashes24h > 0 ? "warn" : "neutral"}
        icon={<RotateCcw />}
        sub={
          <>
            <N tone={s.crashes24h > 0 ? "warn" : undefined}>{s.crashes24h}</N>{" "}
            crash{s.crashes24h === 1 ? "" : "es"} in 24 h
            {s.restartedUnits > 0 && <> · {s.restartedUnits} restarted</>}
          </>
        }
        tip="Automatic systemd restarts, summed over all services since each was last started by hand (big number), and crashes recorded by systemd-coredump in the last 24 hours."
      />
      <KpiCard
        label="Uptime"
        value={s.youngest ? fmtDuration(s.youngest.seconds) : "—"}
        icon={<Clock />}
        sub={
          s.youngest && s.oldest ? (
            <>
              youngest {s.youngest.unit.replace(/\.service$/, "")} · oldest{" "}
              <N>{fmtDuration(s.oldest.seconds)}</N>
            </>
          ) : (
            "no running service"
          )
        }
        tip="How long the most recently (re)started running service has been up (big number: the youngest), and the oldest. A very young service was restarted lately."
      />
    </div>
  );
}

export function ProblemList({ s }: { s: S }) {
  if (s.problems.length === 0) return null;
  return (
    <div className="panel mb-4 overflow-hidden border-warn/50">
      <div className="flex items-center gap-2 bg-warn-soft px-4 py-2">
        <AlertTriangle className="size-4 text-warn" />
        <h2 className="label-caps text-warn">
          {s.problems.length} problem{s.problems.length === 1 ? "" : "s"}
        </h2>
      </div>
      <ul className="divide-y divide-line/70 bg-surface">
        {s.problems.map(({ fn, text }) => (
          <li key={fn.key + text}>
            <a
              href={`#${anchorOf(fn)}`}
              onClick={(e) => {
                e.preventDefault();
                goTo(anchorOf(fn));
              }}
              className="flex items-start gap-2.5 px-4 py-2 text-[12.5px] hover:bg-surface-2/60"
            >
              <span className="mt-1.5">
                <Dot tone={fn.status === "down" ? "err" : "warn"} />
              </span>
              <span className="min-w-0 flex-1">
                <span className="font-medium">{fn.name}</span>
                <span className="text-fg-muted">: {text}</span>
              </span>
              <span className="shrink-0 text-accent">Go to card</span>
            </a>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** HostCard shows the host's load, memory, disks, uptime and clock. */
export function HostCard({ host }: { host: Host }) {
  const h = host.info;
  const t = host.time;
  if (!h && !t) return null;
  const memUsed = h ? h.mem_total - h.mem_available : 0;
  const cells: React.ReactNode[] = [];
  if (h) {
    cells.push(
      <Cell
        key="load"
        label="Load"
        value={h.load1.toFixed(2)}
        tone={h.cpus > 0 && h.load1 > h.cpus ? "warn" : "neutral"}
        sub={
          <>
            <N>{h.cpus}</N> CPUs · {h.load5.toFixed(2)} / {h.load15.toFixed(2)}
          </>
        }
        tip="The host's load average over 1 minute (big number), then 5 and 15 minutes, and its CPU count. A load above the CPU count means work is queueing."
      />,
      <Cell
        key="mem"
        label="Memory"
        value={fmtBytes(memUsed)}
        sub={
          <div className="mt-1.5">
            <Meter value={memUsed} max={h.mem_total} />
          </div>
        }
        to={
          <span className="text-[12px] text-fg-muted">
            of {fmtBytes(h.mem_total)}
          </span>
        }
        tip={`Memory in use (total less what the kernel reports as available) of ${fmtBytes(h.mem_total)}.`}
      />,
    );
    for (const d of h.disks ?? []) {
      const used = d.total - d.free;
      cells.push(
        <Cell
          key={`disk${d.mount}`}
          label={`Disk ${d.mount}`}
          value={fmtBytes(used)}
          tone={d.total > 0 && used / d.total > 0.9 ? "warn" : "neutral"}
          sub={
            <div className="mt-1.5">
              <Meter value={used} max={d.total} />
            </div>
          }
          to={
            <span className="text-[12px] text-fg-muted">
              of {fmtBytes(d.total)} · {fmtBytes(d.free)} free
            </span>
          }
          tip={`Space used on the file system holding ${d.mount}, from statfs. Warns above 90 %.`}
        />,
      );
    }
    cells.push(
      <Cell
        key="up"
        label="Host uptime"
        value={fmtDuration(h.uptime_seconds)}
        sub={h.kernel}
        tip="How long the host has been up since its last boot, and its kernel release."
      />,
      <Cell
        key="os"
        label="System"
        value={<span className="text-[15px] leading-7">{h.hostname}</span>}
        sub={h.os}
        tip="The host's name and operating system."
      />,
    );
  }
  if (t) {
    const tr = t.tracking;
    cells.push(
      <Cell
        key="time"
        label="Time sync"
        value={t.synchronized ? "Synchronised" : "Not synchronised"}
        tone={t.synchronized ? "neutral" : "warn"}
        sub={
          tr ? (
            <>
              offset <N>{(tr.offset * 1000).toFixed(1)} ms</N> · stratum{" "}
              <N>{tr.stratum}</N>
            </>
          ) : t.chrony_active ? (
            "chrony has no reference yet"
          ) : (
            "chrony isn't running"
          )
        }
        tip="Whether chrony has locked the host clock to a time source, how far the clock is from it and the source's stratum. Diameter, charging records and log timestamps need an accurate clock."
      />,
    );
    if (tr) {
      cells.push(
        <Cell
          key="ref"
          label="Time reference"
          value={
            <span className="text-[15px] leading-7">
              {tr.reference || tr.ref_id}
            </span>
          }
          sub={
            <>
              {t.sources.length} source{t.sources.length === 1 ? "" : "s"} ·{" "}
              {t.timezone}
            </>
          }
          tip="The source chrony is following now, how many sources it knows and the host's time zone."
        />,
      );
    }
  }
  return (
    <SplitCard
      className="mb-4"
      icon={<Server />}
      title="Host"
      link={
        <Link to="/system" className="text-[12px] text-accent hover:underline">
          System
        </Link>
      }
    >
      <Split className="grid-cols-2 lg:grid-cols-4">
        {cells}
        {Array.from({ length: (4 - (cells.length % 4)) % 4 }).map((_, i) => (
          <div key={i} className="hidden bg-surface lg:block" />
        ))}
        {cells.length % 2 === 1 && <div className="bg-surface lg:hidden" />}
      </Split>
    </SplitCard>
  );
}

/** FunctionsHeading sits over the one grid of function cards: how many are
 * healthy, and each group with its own count. A group jumps to its first
 * card (the cards are in group order and each names its group). */
export function FunctionsHeading({ groups }: { groups: GroupStat[] }) {
  const count = groups.reduce((a, g) => a + g.count, 0);
  const bad = groups.reduce((a, g) => a + g.bad, 0);
  return (
    <div className="mb-2 flex flex-wrap items-baseline gap-x-3 gap-y-1">
      <Activity className="size-3.5 translate-y-0.5 text-fg-subtle" />
      <h2 className="label-caps">Functions</h2>
      <span className="text-[12px] text-fg-muted">
        {count - bad}/{count} healthy
      </span>
      <ul className="flex flex-wrap items-center gap-x-1 gap-y-1 sm:ml-auto">
        {groups.map((g) => (
          <li key={g.key}>
            <Tip content={`${g.note} Click to go to its first card.`}>
              <button
                type="button"
                onClick={() => goTo(anchorOf(g.first))}
                className="flex items-center gap-1.5 rounded px-1.5 py-0.5 text-[12px] text-fg-muted hover:bg-surface-2 hover:text-fg"
              >
                <Dot tone={g.tone} />
                {g.title}
                <span className="tabular-nums">
                  {g.count - g.bad}/{g.count}
                </span>
              </button>
            </Tip>
          </li>
        ))}
      </ul>
    </div>
  );
}
