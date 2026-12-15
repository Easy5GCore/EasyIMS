// "IMS functions": a grid of tiles, one per IMS function (dot, name, status
// on the right) and one per other managed service, with the problems the
// Health page found listed under it.
import { Link } from "@tanstack/react-router";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { Dot, ErrorBox, Tip } from "@/components/ui";
import { serviceLabel, serviceTone, useServices } from "@/routes/services";
import { useHealth } from "@/routes/health";
import { drill } from "./parts";

const nfTone = { ok: "ok", warn: "warn", down: "err", off: "neutral" } as const;
const nfWord = {
  ok: "healthy",
  warn: "attention",
  down: "down",
  off: "off",
} as const;
const wordTone = {
  ok: "text-ok",
  warn: "text-warn",
  err: "text-err",
  neutral: "text-fg-subtle",
  info: "text-accent",
} as const;

function Tile({
  tone,
  name,
  status,
  tip,
}: {
  tone: keyof typeof wordTone;
  name: string;
  status: string;
  tip: string;
}) {
  return (
    <Tip content={tip}>
      <div className="flex min-w-0 cursor-default items-center gap-2.5 rounded-md bg-surface-2/60 px-3 py-2 text-[13px]">
        <Dot tone={tone} />
        <span className="min-w-0 flex-1 truncate font-medium">{name}</span>
        <span className={cn("shrink-0 text-[12px]", wordTone[tone])}>
          {status}
        </span>
      </div>
    </Tip>
  );
}

export function Functions() {
  const can = useCan();
  const health = useHealth(can("services.read"));
  const services = useServices();
  if (!can("services.read")) return null;
  if (health.error) return <ErrorBox error={health.error} className="mb-4" />;
  const fns = health.data?.functions ?? [];
  // Units already shown as part of a function.
  const covered = new Set(fns.flatMap((f) => f.units.map((u) => u.name)));
  const others = (services.data ?? []).filter(
    (s) => s.load_state !== "not-found" && !covered.has(s.name),
  );
  const problems = fns.flatMap((f) =>
    f.problems.map((p) => ({ f: f.name, p })),
  );
  const up = fns.filter((f) => f.status === "ok").length;

  return (
    <div className="panel mb-4">
      <div className="flex items-center gap-3 px-4 py-2.5">
        <h2 className="label-caps">IMS functions</h2>
        {fns.length > 0 && (
          <span className="inline-flex items-center gap-1.5 text-[12px] text-fg-muted">
            <Dot tone={up === fns.length ? "ok" : "warn"} />
            {up}/{fns.length} healthy
          </span>
        )}
        <span className="ml-auto flex items-center gap-4">
          <Link to="/health" className={drill}>
            Details
          </Link>
          <Link to="/services" className={drill}>
            Manage
          </Link>
        </span>
      </div>
      <div className="grid gap-2 border-t border-line p-3 sm:grid-cols-2 xl:grid-cols-3">
        {fns.map((f) => (
          <Tile
            key={f.key}
            tone={nfTone[f.status]}
            name={f.name}
            status={nfWord[f.status]}
            tip={
              f.problems.length
                ? f.problems.join(" · ")
                : `${f.name}: ${nfWord[f.status]}${f.units.length ? ` (${f.units.map((u) => u.name).join(", ")})` : ""}`
            }
          />
        ))}
        {others.map((s) => (
          <Tile
            key={s.name}
            tone={serviceTone(s)}
            name={
              s.title && s.title !== "EasyIMS"
                ? s.title
                : s.name.replace(/\.service$/, "")
            }
            status={serviceLabel(s).replace(/ \(.*\)$/, "")}
            tip={`${s.name}: ${serviceLabel(s)}`}
          />
        ))}
      </div>
      {problems.length > 0 && (
        <ul className="space-y-0.5 border-t border-line px-4 py-2.5 text-[12.5px] text-warn">
          {problems.slice(0, 6).map(({ f, p }) => (
            <li key={f + p}>
              <span className="font-medium">{f}:</span> {p}
            </li>
          ))}
          {problems.length > 6 && (
            <li className="text-fg-muted">
              and {problems.length - 6} more on the Health page
            </li>
          )}
        </ul>
      )}
    </div>
  );
}
