import { useMemo } from "react";
import { cn } from "@/lib/utils";
import {
  altText,
  buildServiceMap,
  flowPills,
  textWidth,
  type Face,
  type HostIn,
  type MapGroup,
  type MapService,
  type NetIn,
  type ServiceMap,
  type SlotIn,
} from "@/lib/servicemap";

/**
 * The network diagram of the Service bindings tab, drawn from the real
 * bindings. Routed (L3): every service is a /32 on a dummy interface that
 * OSPF or BGP announces. Flat (L2): services use addresses on an
 * interface's subnet, found by ARP. Click a service to edit it; changes go
 * through the page's save and Review and apply flow.
 */

const W = 1100;
const PX = 12;
const PW = 680;
const RX = PX + 16;
const RW = PW - 32;
const TX = RX + RW + 64;
const BX = TX + 52;
const BW = W - BX - 12;

const faceStyle: Record<Face, { fill: string; stroke: string; label: string }> = {
  ue: { fill: "fill-info-soft", stroke: "stroke-info", label: "Phones (UE side)" },
  core: { fill: "fill-violet-soft", stroke: "stroke-violet", label: "Packet core" },
  carrier: { fill: "fill-warn-soft", stroke: "stroke-warn", label: "Carriers" },
  oam: { fill: "fill-neutral-soft", stroke: "stroke-line-strong", label: "Administration" },
  internal: { fill: "fill-neutral-soft", stroke: "stroke-line-strong", label: "This host only" },
};

export interface DiagramProps {
  slots: SlotIn[];
  hosts: HostIn[];
  net: NetIn;
  /** Slot ids with a pending (unsaved) change. */
  pending: Set<string>;
  /** Slot ids with an error; slots with a warning. */
  errors: Set<string>;
  warnings: Set<string>;
  canEdit: boolean;
  onSelect: (slotId: string) => void;
}

function Pill({
  svc,
  x,
  y,
  w,
  onSelect,
  canEdit,
  pending,
  error,
  warning,
}: {
  svc: MapService;
  x: number;
  y: number;
  w: number;
  onSelect: () => void;
  canEdit: boolean;
  pending: boolean;
  error: boolean;
  warning: boolean;
}) {
  const st = faceStyle[svc.face];
  const interactive = canEdit && svc.editable;
  const tip = [
    `${svc.label} on ${svc.address}`,
    `${svc.ports} ${svc.proto}`,
    ...svc.alsoPorts,
    svc.inherited ? "follows the P-CSCF address" : "",
    svc.pub ? `public ${svc.pub}` : "",
    st.label,
    pending ? "change not saved" : "",
    interactive ? "click to edit" : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const addrW = textWidth(svc.address, true);
  return (
    <g
      role={interactive ? "button" : undefined}
      tabIndex={interactive ? 0 : undefined}
      aria-label={interactive ? `Edit ${svc.label} on ${svc.address}` : undefined}
      onClick={interactive ? onSelect : undefined}
      onKeyDown={
        interactive
          ? (e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                onSelect();
              }
            }
          : undefined
      }
      className={cn(
        "outline-none",
        interactive && "cursor-pointer [&:focus-visible>rect]:stroke-[3] hover:[&>rect]:stroke-[2.5]",
        !svc.active && "opacity-55",
      )}
    >
      <title>{tip}</title>
      <rect
        x={x}
        y={y}
        width={w}
        height={22}
        rx={11}
        strokeWidth={error ? 2.5 : 1.5}
        strokeDasharray={pending ? "4 3" : undefined}
        className={cn(st.fill, error ? "stroke-err" : warning ? "stroke-warn" : pending ? "stroke-accent" : st.stroke)}
      />
      <text x={x + 10} y={y + 15} className="mono fill-fg" fontSize={11.5}>
        {svc.address}
      </text>
      <text x={x + 14 + addrW} y={y + 15} className="fill-fg-muted" fontSize={11.5}>
        {svc.label}
      </text>
    </g>
  );
}

function pillWidth(s: MapService) {
  return textWidth(s.address, true) + textWidth(s.label) + 28;
}

function Icon({ x, y }: { x: number; y: number }) {
  return (
    <g className="stroke-accent" fill="none" strokeWidth={1.6}>
      <rect x={x} y={y} width={16} height={12} rx={2} />
      <line x1={x + 4} y1={y + 15} x2={x + 12} y2={y + 15} />
    </g>
  );
}

function Globe({ cx, cy }: { cx: number; cy: number }) {
  return (
    <g className="stroke-accent" fill="none" strokeWidth={1.4}>
      <circle cx={cx} cy={cy} r={9} />
      <ellipse cx={cx} cy={cy} rx={4} ry={9} />
      <line x1={cx - 9} y1={cy} x2={cx + 9} y2={cy} />
    </g>
  );
}

function RouterIcon({ cx, cy }: { cx: number; cy: number }) {
  return (
    <g className="stroke-accent" fill="none" strokeWidth={1.6}>
      <circle cx={cx} cy={cy} r={10} />
      <path d={`M${cx - 6} ${cy}h12M${cx} ${cy - 6}v12`} />
    </g>
  );
}

export function ServiceDiagram(p: DiagramProps) {
  const map: ServiceMap = useMemo(() => buildServiceMap(p.slots, p.hosts, p.net), [p.slots, p.hosts, p.net]);
  const l3 = map.mode === "l3";
  const alt = useMemo(() => altText(map), [map]);

  // Group cards, top to bottom.
  const PY = 12;
  let y = PY + 58;
  const cards = map.groups.map((g) => {
    const flow = flowPills(
      g.services.map((s) => ({ key: s.key, w: pillWidth(s) })),
      RX + 16,
      RX + RW - 16,
      y + 44,
    );
    const h = 44 + flow.h + 14;
    const card = { g, y, h, mid: y + h / 2, flow };
    y += h + 10;
    return card;
  });
  const panelH = y - PY + 2;
  const wired = cards.filter((c) => c.g.reach !== "missing");
  const mids = wired.map((c) => c.mid);
  const ym = mids.length ? (mids[0] + mids[mids.length - 1]) / 2 : PY + 120;

  // Right column: internet, router or gateway, UE pools.
  const gw = map.groups.map((g) => g.gateway).find(Boolean) ?? "";
  const IH = 44;
  const IG = 46;
  const routerLines = l3
    ? [
        map.net.transits.length ? `transit ${map.net.transits.join(", ")}` : "no transit link set up",
        map.protocols.length
          ? `${map.protocols.join(" + ")}${map.net.ospf_areas.length ? " area " + map.net.ospf_areas.join(", ") : ""}`
          : "no routing protocol: /32s are not announced",
      ]
    : [gw ? `gateway ${gw}` : "gateway not found", "on-link, found by ARP"];
  const RH = 40 + routerLines.length * 17 + 12;
  const by = Math.max(PY + IH + IG, ym - RH / 2);
  const iy = by - IG - IH;
  const pools = map.net.ue_pools;
  const poolNote = l3
    ? map.net.bgp_peers.length
      ? `learned over BGP from ${map.net.bgp_peers.join(", ")}`
      : "not in OSPF; learned by static route or BGP"
    : "reached by static route through the core";
  const poolY = by + RH + 18;
  const poolH = pools.length ? 40 + pools.length * 26 : 0;
  const H = Math.max(PY + panelH, poolY + poolH) + 12;

  const pillOf = (c: (typeof cards)[number]) =>
    c.flow.pos.map((pos) => {
      const svc = c.g.services.find((s) => s.key === pos.key)!;
      return (
        <Pill
          key={pos.key}
          svc={svc}
          x={pos.x}
          y={pos.y}
          w={pos.w}
          canEdit={p.canEdit}
          pending={p.pending.has(svc.slot)}
          error={p.errors.has(svc.slot)}
          warning={p.warnings.has(svc.slot)}
          onSelect={() => p.onSelect(svc.slot)}
        />
      );
    });

  const headline = (g: MapGroup) => {
    if (g.reach === "missing") return "Not on this host";
    return `${g.interface}${g.kind ? " · " + g.kind : ""}`;
  };
  const subline = (g: MapGroup) => {
    if (g.reach === "missing") return "These addresses are not configured on any interface";
    if (g.reach === "l3")
      return g.announcedVia.length
        ? `service /32s · announced by ${g.announcedVia.map((v) => v.toUpperCase()).join(" + ")}`
        : "service /32s · not announced by any routing protocol";
    return `subnet ${g.subnet || "?"}${g.gateway ? " · gateway " + g.gateway : ""}`;
  };

  return (
    <figure className="m-0">
      <div className="overflow-x-auto">
        <svg
          viewBox={`0 0 ${W} ${H}`}
          className="block h-auto w-full min-w-[980px]"
          role="group"
          aria-label={`${l3 ? "Routed" : "Flat"} service address diagram. Each service address is a button that opens its settings. A text description follows.`}
        >
          <rect x={PX} y={PY} width={PW} height={panelH} rx={5} className="fill-surface-2 stroke-line" />
          <text x={PX + 16} y={PY + 28} className="fill-fg" fontSize={15} fontWeight={600}>
            {l3 ? "Routed services · this host" : "Flat services · this host"}
          </text>
          <text x={PX + 16} y={PY + 46} className="fill-fg-muted" fontSize={12}>
            {l3
              ? "Each service is a /32 on a dummy interface, announced by the routing protocol"
              : "Services share the subnet of an interface, found by ARP"}
          </text>

          {cards.map((c) => {
            const missing = c.g.reach === "missing";
            return (
              <g key={c.g.key}>
                <rect
                  x={RX}
                  y={c.y}
                  width={RW}
                  height={c.h}
                  rx={4}
                  strokeDasharray={missing ? "5 4" : undefined}
                  className={cn("fill-surface", missing ? "stroke-err" : "stroke-line")}
                />
                <Icon x={RX + 12} y={c.y + 10} />
                <text x={RX + 36} y={c.y + 21} className="fill-fg" fontSize={13.5} fontWeight={700}>
                  {headline(c.g)}
                  {c.g.management && (
                    <tspan className="fill-fg-muted" fontWeight={400} dx={8}>
                      management
                    </tspan>
                  )}
                  {!c.g.up && c.g.reach !== "missing" && (
                    <tspan className="fill-err" fontWeight={600} dx={8}>
                      down
                    </tspan>
                  )}
                </text>
                <text x={RX + 36} y={c.y + 37} className="fill-fg-muted" fontSize={11.5}>
                  {subline(c.g)}
                </text>
                {pillOf(c)}
                {!missing && (
                  <>
                    <rect x={RX + RW - 4} y={c.mid - 4} width={8} height={8} className="fill-accent" />
                    <line x1={RX + RW + 4} y1={c.mid} x2={TX} y2={c.mid} className="stroke-fg-subtle" strokeWidth={1.5} />
                    <text x={(RX + RW + TX) / 2 + 2} y={c.mid - 6} textAnchor="middle" className="mono fill-fg" fontSize={11}>
                      {c.g.reach === "l3" ? `${c.g.services.length} × /32` : c.g.subnet.split("/")[1] ? "/" + c.g.subnet.split("/")[1] : ""}
                    </text>
                    <circle cx={TX} cy={c.mid} r={4} className="fill-accent" />
                  </>
                )}
              </g>
            );
          })}

          {mids.length > 0 && (
            <line x1={TX} y1={mids[0]} x2={TX} y2={mids[mids.length - 1]} className="stroke-accent" strokeWidth={5} strokeLinecap="round" />
          )}
          <line x1={TX} y1={ym} x2={BX} y2={ym} className="stroke-accent" strokeWidth={2.5} />
          <text x={TX} y={PY + 14} className="fill-fg-muted" fontSize={11} textAnchor="middle">
            {l3 ? "transit" : "segment"}
          </text>

          {/* Internet, upstream of the router */}
          <rect x={BX} y={iy} width={BW} height={IH} rx={22} className="fill-surface-2 stroke-line" />
          <Globe cx={BX + 25} cy={iy + 22} />
          <text x={BX + 44} y={iy + 27} className="fill-fg" fontSize={13.5} fontWeight={700}>
            Internet
          </text>
          <line x1={BX + 25} y1={iy + IH} x2={BX + 25} y2={by} className="stroke-fg-subtle" strokeWidth={2} />
          <text x={BX + 37} y={iy + IH + IG / 2 + 4} className="fill-fg-muted" fontSize={11.5}>
            upstream · default route
          </text>

          {/* Router or gateway */}
          <rect x={BX} y={by} width={BW} height={RH} rx={5} className="fill-surface-2 stroke-line" />
          <RouterIcon cx={BX + 25} cy={by + 24} />
          <text x={BX + 44} y={by + 29} className="fill-fg" fontSize={15} fontWeight={600}>
            {l3 ? "Router" : "Gateway"}
          </text>
          {routerLines.map((t, i) => (
            <text key={t} x={BX + 16} y={by + 54 + i * 17} className={cn("fill-fg-muted", i === 0 && "mono")} fontSize={11.5}>
              {t}
            </text>
          ))}

          {/* UE pools */}
          {pools.length > 0 && (
            <g>
              <rect x={BX} y={poolY} width={BW} height={poolH} rx={5} strokeDasharray="4 3" className="fill-none stroke-warn" />
              <text x={BX + 12} y={poolY + 18} className="fill-warn" fontSize={11.5} fontWeight={600}>
                UE pools
              </text>
              {pools.map((pool, i) => (
                <g key={pool}>
                  <rect x={BX + 8} y={poolY + 26 + i * 26} width={BW - 16} height={22} rx={11} className="fill-warn-soft stroke-warn" strokeWidth={1.5} />
                  <text x={BX + 18} y={poolY + 41 + i * 26} className="mono fill-fg" fontSize={11.5}>
                    {pool}
                  </text>
                </g>
              ))}
              <text x={BX + 12} y={poolY + poolH - 6} className="fill-fg-muted" fontSize={10.5}>
                {poolNote.length > 44 ? poolNote.slice(0, 43) + "…" : poolNote}
              </text>
              <title>{poolNote}</title>
            </g>
          )}
        </svg>
      </div>
      <figcaption className="px-2.5 pb-1 pt-2 text-[12.5px] text-fg-muted">
        <span className="mr-4 inline-flex flex-wrap gap-x-3 gap-y-1">
          {(["ue", "core", "carrier"] as const).map((f) => (
            <span key={f} className="inline-flex items-center gap-1.5">
              <svg width="14" height="14" aria-hidden="true">
                <rect x="1" y="1" width="12" height="12" rx="6" strokeWidth={1.5} className={cn(faceStyle[f].fill, faceStyle[f].stroke)} />
              </svg>
              {faceStyle[f].label}
            </span>
          ))}
        </span>
        Click a service to change its address, port or public address. Dashed outlines are changes not saved yet.
        <span className="sr-only">{alt}</span>
      </figcaption>
    </figure>
  );
}
