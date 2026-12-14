import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  AudioLines,
  CircleDollarSign,
  PhoneCall,
  ShieldCheck,
  TriangleAlert,
  UsersRound,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { ErrorBox, Tip } from "@/components/ui";
import type { components } from "@/api/schema";

type Overview = components["schemas"]["IMSOverview"];
type Card = components["schemas"]["OverviewCard"];

export function useImsOverview(enabled = true) {
  return useQuery({
    queryKey: ["ims-overview"],
    queryFn: () => unwrap(api.GET("/ims/overview")),
    refetchInterval: 10_000,
    enabled,
  });
}

function windowText(seconds: number) {
  return seconds % 3600 === 0
    ? `${seconds / 3600} h`
    : `${Math.round(seconds / 60)} min`;
}

/** Sparkline of a card's trend over the overview window. Levels are a line
 * over a soft area; counts are bars, one per step. */
function Sparkline({
  card,
  from,
  to,
}: {
  card: Card;
  from: number;
  to: number;
}) {
  const W = 120;
  const H = 28;
  const pts = card.trend;
  const max = Math.max(1, ...pts.map((p) => p.v));
  const x = (t: number) => ((t - from) / Math.max(1, to - from)) * W;
  const y = (v: number) => H - 2 - (v / max) * (H - 4);
  const peak = Math.max(0, ...pts.map((p) => p.v));
  const label =
    card.trend_kind === "count"
      ? `Errors per ${Math.round(card.trend_step / 60)} minutes over the last ${windowText(to - from)}: at most ${peak}`
      : `Over the last ${windowText(to - from)}: between ${Math.min(...pts.map((p) => p.v))} and ${peak}`;

  if (card.trend_kind === "count") {
    const step = Math.max(1, card.trend_step);
    const bw = Math.max(2, (step / Math.max(1, to - from)) * W - 2);
    return (
      <svg
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        className="h-7 w-full"
        role="img"
        aria-label={label}
      >
        <title>{label}</title>
        <line
          x1={0}
          x2={W}
          y1={H - 0.5}
          y2={H - 0.5}
          className="stroke-line"
          strokeWidth={1}
          vectorEffect="non-scaling-stroke"
        />
        {pts.map((p) =>
          p.v > 0 ? (
            <rect
              key={p.t}
              x={x(p.t) - bw}
              y={y(p.v)}
              width={bw}
              height={H - y(p.v)}
              rx={1}
              className="fill-err/80"
            />
          ) : null,
        )}
      </svg>
    );
  }
  const line = pts
    .map((p, i) => `${i ? "L" : "M"}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`)
    .join(" ");
  const first = pts[0];
  const last = pts[pts.length - 1];
  const area = `${line} L${x(last.t).toFixed(1)},${H} L${x(first.t).toFixed(1)},${H} Z`;
  return (
    <svg
      viewBox={`0 0 ${W} ${H}`}
      preserveAspectRatio="none"
      className="h-7 w-full"
      role="img"
      aria-label={label}
    >
      <title>{label}</title>
      <line
        x1={0}
        x2={W}
        y1={H - 0.5}
        y2={H - 0.5}
        className="stroke-line"
        strokeWidth={1}
        vectorEffect="non-scaling-stroke"
      />
      <path d={area} className="fill-accent/10" />
      <path
        d={line}
        fill="none"
        className="stroke-accent"
        strokeWidth={1.5}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}

type Spec = {
  key: "registered" | "calls" | "media" | "sip_errors" | "ipsec" | "charging";
  label: string;
  icon: React.ReactNode;
  hint: string;
  detail: string;
  link?: React.ReactNode;
};

/** AccessSplit splits the registered UEs by access, as the P-CSCF saw
 * their last REGISTER, and flags Wi-Fi registrations it refused. */
function AccessSplit({ a }: { a: Overview["access"] }) {
  if (!a.available) {
    return (
      <p
        className="mt-1 truncate text-[11.5px] text-fg-subtle"
        title={a.reason}
      >
        By access: not known{a.reason ? ` (${a.reason})` : ""}
      </p>
    );
  }
  const parts: { n: number; label: string; title: string }[] = [
    { n: a.lte, label: "LTE", title: "On LTE (4G radio)" },
    { n: a.nr, label: "5G NR", title: "On 5G NR (New Radio)" },
    {
      n: a.wifi,
      label: "Wi-Fi",
      title:
        "On Wi-Fi calling, through the packet core's ePDG (evolved Packet Data Gateway). Open the Wi-Fi Calling page.",
    },
  ];
  return (
    <div className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[12px] text-fg-muted">
      {parts.map((p, i) => {
        const body = (
          <>
            <span className="font-medium text-fg tabular-nums">
              {p.n.toLocaleString()}
            </span>{" "}
            {p.label}
          </>
        );
        return (
          <span key={p.label} title={p.title}>
            {i > 0 && <span className="text-fg-subtle">· </span>}
            {p.label === "Wi-Fi" ? (
              <Link to="/wifi" className="hover:text-fg hover:underline">
                {body}
              </Link>
            ) : (
              body
            )}
          </span>
        );
      })}
      {a.wrong_apn > 0 && (
        <Link
          to="/wifi"
          title="Phones on Wi-Fi that the P-CSCF refused because the ePDG gave them an address outside the IMS pool. See the Wi-Fi Calling page for what to fix."
          className="ml-0.5 inline-flex items-center gap-1 rounded-full border border-warn/40 bg-warn-soft px-2 py-px text-[11.5px] font-medium whitespace-nowrap text-warn hover:border-warn/70"
        >
          <TriangleAlert className="size-3" aria-hidden />
          {a.wrong_apn} refused on Wi-Fi
        </Link>
      )}
    </div>
  );
}

function TrafficCard({
  spec,
  card,
  o,
  className,
}: {
  spec: Spec;
  card: Card;
  o: Overview;
  className?: string;
}) {
  const to = Math.floor(new Date(o.checked_at).getTime() / 1000);
  const from = to - o.window_seconds;
  const isErrors = spec.key === "sip_errors";
  const hasTrend = card.available && card.trend.length >= 2;
  return (
    <div className={cn("panel flex min-w-0 flex-col px-4 py-3.5", className)}>
      <div className="flex items-center gap-2">
        <span className="text-fg-subtle">{spec.icon}</span>
        <p className="label-caps whitespace-nowrap">{spec.label}</p>
        {isErrors && (
          <span className="rounded bg-surface-3 px-1.5 py-px text-[10.5px] font-medium whitespace-nowrap text-fg-muted">
            last {windowText(o.window_seconds)}
          </span>
        )}
        <span className="ml-auto shrink-0">{spec.link}</span>
      </div>
      <div className="mt-1 flex items-baseline gap-2">
        <p
          className={cn(
            "text-[22px] leading-7 font-semibold tracking-tight tabular-nums",
            !card.available && "text-fg-subtle",
            isErrors && card.available && card.value > 0 && "text-err",
          )}
        >
          {card.available ? card.value.toLocaleString() : "—"}
        </p>
        {card.available && card.figures.length > 0 && (
          <p className="min-w-0 truncate text-[12px] text-fg-muted">
            {card.figures.map((f, i) => (
              <span key={f.label}>
                {i > 0 && <span className="text-fg-subtle"> · </span>}
                {isErrors ? (
                  <>
                    {f.label}{" "}
                    <span className="font-medium text-fg tabular-nums">
                      {f.value.toLocaleString()}
                    </span>
                  </>
                ) : (
                  <>
                    <span className="font-medium text-fg tabular-nums">
                      {f.value.toLocaleString()}
                    </span>{" "}
                    {f.label}
                  </>
                )}
              </span>
            ))}
          </p>
        )}
      </div>
      {spec.key === "registered" && card.available && o.access && (
        <AccessSplit a={o.access} />
      )}
      <div className="mt-1.5 flex h-7 items-end">
        {hasTrend ? (
          <Sparkline card={card} from={from} to={to} />
        ) : (
          <p
            className={cn(
              "truncate text-[11.5px]",
              card.available ? "text-fg-subtle" : "text-warn",
            )}
          >
            {card.available ? (card.trend_note ?? "No trend yet") : card.reason}
          </p>
        )}
      </div>
      {/* Keeps the hints of a row's cards level when one card is taller. */}
      <div className="min-h-1.5 flex-1" />
      <Tip content={spec.detail}>
        <p className="cursor-default truncate border-t border-line/70 pt-1.5 text-[11.5px] text-fg-muted">
          {spec.hint}
        </p>
      </Tip>
    </div>
  );
}

const drill = "text-[12px] text-accent hover:underline";

/** The IMS traffic cards at the top of the Overview page. */
export function ImsTraffic() {
  const can = useCan();
  const q = useImsOverview(can("services.read"));
  if (!can("services.read")) return null;
  if (q.error) return <ErrorBox error={q.error} className="mb-4" />;
  const o = q.data;
  const specs: Spec[] = [
    {
      key: "registered",
      label: "Registered",
      icon: <UsersRound className="size-4" />,
      hint: "UEs the P-CSCF can reach",
      detail:
        "UE contacts the P-CSCF holds as registered: one per registered UE (two for a moment while a UE re-registers with new IPsec keys). IMPUs counts every public identity they registered, implicit ones included. \"At the S-CSCF\" counts the S-CSCF's bindings: the P-CSCF drops a UE after 10 failed keepalives or when the packet core ends its signalling path, but nothing in the IMS standards (TS 24.229) has it tell the S-CSCF, which keeps the binding until it expires or the UE registers again. More at the S-CSCF than here means UEs that calls can't reach. LTE, 5G NR and Wi-Fi split the UEs by the access the P-CSCF saw in their last REGISTER.",
      link: can("subscribers.read") ? (
        <Link className={drill} to="/subscribers">
          Subscribers
        </Link>
      ) : undefined,
    },
    {
      key: "calls",
      label: "Calls",
      icon: <PhoneCall className="size-4" />,
      hint: "Calls through the P-CSCF, by Call-ID",
      detail:
        "Calls the P-CSCF holds a dialog for, answered or being set up, counted once per Call-ID: an on-net call between two UEs is one call. The trend is recorded by EasyIMS every minute.",
      link: can("logs.read") ? (
        <Link className={drill} to="/trace" search={{ kind: "call" }}>
          Trace
        </Link>
      ) : undefined,
    },
    {
      key: "media",
      label: "Media sessions",
      icon: <AudioLines className="size-4" />,
      hint: "Sessions anchored in rtpengine",
      detail:
        "rtpengine's current sessions: a call's media stays here a little after the call ends, until rtpengine deletes it.",
      link: can("config.read") ? (
        <Link
          className={drill}
          to="/config/$component"
          params={{ component: "rtpengine" }}
        >
          RTPengine
        </Link>
      ) : undefined,
    },
    {
      key: "sip_errors",
      label: "SIP errors",
      icon: <TriangleAlert className="size-4" />,
      hint: "SIP 4xx–6xx, Diameter and N5 failures",
      detail:
        "SIP: final 4xx–6xx replies through the P-CSCF to calls, registrations and messages, without the 401/407 challenges and 487s (a failed on-net call counts once per leg). Diameter: Rx AARs refused or unanswered, Cx timeouts and the Cx errors pyHSS reports. N5: policy authorizations the PCF refused or that couldn't reach it.",
      link: can("logs.read") ? (
        <Link className={drill} to="/trace" search={{ status: "failed" }}>
          Failed
        </Link>
      ) : undefined,
    },
    {
      key: "ipsec",
      label: "IPsec",
      icon: <ShieldCheck className="size-4" />,
      hint: "UEs protected by IPsec at the P-CSCF",
      detail:
        "UEs with IPsec security associations on the P-CSCF's protected ports, read from the kernel; SAs counts the associations, usually four per UE. The trend is recorded by EasyIMS every minute.",
      link: can("config.read") ? (
        <Link
          className={drill}
          to="/config/$component"
          params={{ component: "pcscf" }}
        >
          P-CSCF
        </Link>
      ) : undefined,
    },
  ];
  // Online charging: only while it is on in the deployed configuration.
  if (o?.charging) {
    specs.push({
      key: "charging",
      label: "Charging",
      icon: <CircleDollarSign className="size-4" />,
      hint: "Calls charged online right now",
      detail:
        "Calls the S-CSCF holds a Diameter Ro session for with the charging system (OCS, or CHF through easyims-chfgw). Uncharged: calls let through without charging because the charging system couldn't be reached. Refused: calls the charging system refused (out of credit, unknown subscriber, rating failed). Both count since the S-CSCF started.",
      link: can("config.read") ? (
        <Link className={drill} to="/charging">
          Charging
        </Link>
      ) : undefined,
    });
  }
  return (
    // Three across, the error count spanning two so its buckets have room.
    // The page is capped at 1440px, so wider screens keep this layout.
    <div className="mb-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {specs.map((s) => {
        // With the charging card, six cards fill two rows of three.
        const span =
          s.key === "sip_errors" && !o?.charging ? "lg:col-span-2" : undefined;
        const card = o?.[s.key];
        return o && card ? (
          <TrafficCard
            key={s.key}
            spec={s}
            card={card}
            o={o}
            className={span}
          />
        ) : (
          <div
            key={s.key}
            className={cn(
              "panel h-[132px] animate-pulse bg-surface-2/60",
              span,
            )}
          />
        );
      })}
    </div>
  );
}
