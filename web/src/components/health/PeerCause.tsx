// The cause next to the symptom: why a peer that is down is down. One line
// (the cause), and the details behind it: which resolver answered, the
// route the host would use (interface, gateway, where the route came
// from) and the connection test. The agent produces it (read-only, cached
// for 20 seconds).
import type { Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";

export type Diag = Schemas["DiagResult"];

const tone = { ok: "text-ok", warn: "text-warn", err: "text-err" } as const;

/** routeText describes a route lookup in one line. */
export function routeText(r: Schemas["DiagRoute"]): string {
  if (r.error) return `no route (${r.error})`;
  const via = r.gateway ? ` via ${r.gateway}` : "";
  const src = r.default ? "default route" : `${r.source} route${r.prefix ? ` ${r.prefix}` : ""}`;
  return `${r.interface}${via}, ${src}`;
}

/** PeerCause shows a diagnosis: the cause line, and its details on demand. */
export function PeerCause({ d, className }: { d: Diag; className?: string }) {
  return (
    <div className={cn("text-[12px] leading-snug", className)}>
      <p className={tone[d.level]}>{d.cause}</p>
      <details className="mt-0.5 text-fg-muted">
        <summary className="cursor-pointer select-none text-[11.5px] hover:text-fg">
          How this was found
        </summary>
        <dl className="mt-1 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[11.5px]">
          <dt>Name</dt>
          <dd className="mono">
            {d.resolve.host}
            {d.resolve.addresses.length > 0 && ` → ${d.resolve.addresses.join(", ")}`}
            {d.resolve.source && <span className="text-fg-subtle"> (from {d.resolve.source})</span>}
            {d.resolve.error && <span className="text-err"> {d.resolve.error}</span>}
          </dd>
          {d.route && (
            <>
              <dt>Route</dt>
              <dd className="mono">
                {routeText(d.route)}
                {d.route.via_mgmt && (
                  <span className="text-warn">
                    {" "}
                    · leaves by the management link
                    {d.route.mgmt_interface ? ` (${d.route.mgmt_interface})` : ""}
                  </span>
                )}
              </dd>
            </>
          )}
          {d.connect && (
            <>
              <dt>Connect</dt>
              <dd className="mono">
                {d.connect.proto.toUpperCase()} {d.connect.address}:{d.connect.port}:{" "}
                <span className={d.connect.result === "ok" ? "text-ok" : "text-err"}>
                  {d.connect.result}
                </span>
                {d.connect.detail && ` (${d.connect.detail})`}
                {d.connect.result === "ok" && ` in ${d.connect.rtt_ms} ms`}
              </dd>
            </>
          )}
        </dl>
      </details>
    </div>
  );
}
