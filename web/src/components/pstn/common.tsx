import { useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { Plus, Search, X } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  ErrorBox,
  Input,
  Switch,
} from "@/components/ui";

// Types, rules and small building blocks shared by the PSTN Breakout page,
// its setup wizard and the subscriber page. The rules mirror
// internal/ims/pstn.go (normalize, validate, Normalise, Format, Match), so
// the GUI can explain a value before the server checks it.

export type PSTN = Schemas["PSTN"];
export type PSTNState = Schemas["PSTNState"];
export type Carrier = Schemas["Carrier"];
export type PSTNRoute = Schemas["PSTNRoute"];
export type DID = Schemas["DID"];
export type ShortCode = Schemas["ShortCode"];
export type Numbering = Schemas["NumberingPlan"];
export type AddressOption = Schemas["AddressOption"];
export type Tone = NonNullable<React.ComponentProps<typeof Badge>["tone"]>;
export type SetPSTN = (fn: (p: PSTN) => void) => void;

/* ---------- Rules ---------- */

export const carrierIdRe = /^[a-z][a-z0-9-]{0,30}$/;
export const shortCodeRe = /^[*#]?[0-9]{1,8}$/;
export const sipUserRe = /^[A-Za-z0-9._~+!$&'()*,;=@%-]{1,128}$/;
export const hostPortRe = /^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])(:[0-9]{1,5})?$/;
export const nameRe = /^[^\r\n\x00;[\]]{1,64}$/;
export const toneZoneRe = /^[a-z]{2}$/;
export const registrarRe =
  /^sips?:[A-Za-z0-9.\-[\]:]+(;transport=(udp|tcp|tls))?$/;
export const techPrefixRe = /^[0-9*#]{1,8}$/;

/** The North American Numbering Plan, the installed default. */
export const NANP: Numbering = {
  country_code: "1",
  national_length: 10,
  trunk_prefix: "1",
  intl_prefix: "011",
};

export function digits(s: string) {
  return s.replace(/[^0-9]/g, "");
}

export function num(v: string) {
  const n = parseInt(v, 10);
  return Number.isNaN(n) ? 0 : n;
}

export function isIPv4(s: string) {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(s);
  return (
    !!m && m.slice(1).every((o) => +o <= 255 && (o === "0" || o[0] !== "0"))
  );
}
export function isIPv6(s: string) {
  return (
    s.includes(":") &&
    /^[0-9A-Fa-f:.]+$/.test(s) &&
    (s.match(/::/g) ?? []).length <= 1
  );
}
export const isIP = (s: string) => isIPv4(s) || isIPv6(s);
export const isLoopback = (s: string) => s.startsWith("127.") || s === "::1";
export const isUnspecified = (s: string) => s === "0.0.0.0" || s === "::";
export function isAddrOrCIDR(s: string) {
  const parts = s.split("/");
  if (parts.length === 1) return isIP(s);
  if (parts.length !== 2 || !/^\d{1,3}$/.test(parts[1])) return false;
  const bits = +parts[1];
  if (isIPv4(parts[0])) return bits <= 32;
  return isIPv6(parts[0]) && bits <= 128;
}

/** normalise mirrors NumberingPlan.Normalise: international digits without "+". */
export function normalise(n: Numbering, raw: string) {
  const s = raw.trim();
  if (!s || s[0] === "*" || s[0] === "#") return s;
  const d = digits(s);
  const tp = n.trunk_prefix ?? "";
  if (s.startsWith("+")) return d;
  if (
    n.intl_prefix &&
    d.startsWith(n.intl_prefix) &&
    d.length > n.intl_prefix.length + 6
  )
    return d.slice(n.intl_prefix.length);
  if (n.national_length > 0 && d.length === n.national_length)
    return n.country_code + d;
  if (
    tp &&
    tp !== n.country_code &&
    d.startsWith(tp) &&
    d.length === tp.length + n.national_length
  )
    return n.country_code + d.slice(tp.length);
  return d;
}

/** format mirrors NumberingPlan.Format: a normalised number in a carrier's egress format. */
export function format(
  n: Numbering,
  number: string,
  egress: Carrier["egress"],
) {
  if (egress === "international") return number;
  if (egress === "national") {
    if (
      number.startsWith(n.country_code) &&
      number.length - n.country_code.length === n.national_length
    )
      return number.slice(n.country_code.length);
    return n.intl_prefix + number;
  }
  return "+" + number;
}

/** fmtNumber shows an international number the way people read it, such as +1 512-555-0100. */
export function fmtNumber(n: Numbering, d: string) {
  if (!d || !/^\d+$/.test(d)) return d;
  const nanp = (x: string) =>
    `+1 ${x.slice(0, 3)}-${x.slice(3, 6)}-${x.slice(6)}`;
  const cc = n.country_code;
  if (cc && d.startsWith(cc) && d.length === cc.length + n.national_length) {
    const nat = d.slice(cc.length);
    return cc === "1" && nat.length === 10 ? nanp(nat) : `+${cc} ${nat}`;
  }
  if (d.length === 11 && d[0] === "1") return nanp(d.slice(1));
  return "+" + d;
}

/** routeMatch mirrors PSTNRoute.Match. */
export function routeMatch(r: PSTNRoute, number: string) {
  const prefix = r.prefix ?? "";
  return (
    r.enabled &&
    number.length >= r.min_len &&
    number.length <= r.max_len &&
    number.startsWith(prefix) &&
    digits(number) === number
  );
}

/** A national number of the plan's length, for examples. */
export function sampleNational(n: Numbering) {
  return "5125550100987654".slice(0, Math.max(n.national_length, 1));
}

export function slug(name: string) {
  return name
    .toLowerCase()
    .normalize("NFKD")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^[^a-z]+/, "")
    .slice(0, 31)
    .replace(/-+$/, "");
}

/** fromServer is a working copy: no $schema, never a password. */
export function fromServer(p: PSTN): PSTN {
  const { $schema: _schema, ...rest } = p as PSTN & { $schema?: string };
  const out = structuredClone(rest) as PSTN;
  out.carriers = out.carriers.map(({ password: _pw, ...c }) => ({
    ...c,
    role: c.role ?? "carrier",
    extensions: c.extensions ?? [],
    rates: c.rates ?? [],
  }));
  out.rules ??= [];
  out.caller_groups ??= [];
  out.extensions ??= [];
  return out;
}

/** toBody sends a carrier password only when one was typed (and the carrier registers). */
export function toBody(p: PSTN): PSTN {
  return {
    ...p,
    carriers: p.carriers.map(({ password, ...c }) =>
      password && c.auth === "registration" ? { ...c, password } : c,
    ),
  };
}

export const canon = (p: PSTN) => JSON.stringify(toBody(p));

/** Area is where a setting lives, for placing the server's problems. */
export type Area =
  | "gateway"
  | "carriers"
  | "routes"
  | "rules"
  | "pbx"
  | "numbering"
  | "dids"
  | "short-codes"
  | "emergency";

/** problemArea places a server validation problem (PSTNState.problems). */
export function problemArea(problem: string): Area {
  const s = problem.toLowerCase();
  if (s.startsWith("carrier")) return "carriers";
  if (s.startsWith("route") || s.startsWith("every route")) return "routes";
  if (
    s.startsWith("rule") ||
    s.startsWith("every rule") ||
    s.startsWith("caller group")
  )
    return "rules";
  if (s.startsWith("subscriber extension") || s.startsWith("extension range"))
    return "pbx";
  if (s.startsWith("short code")) return "short-codes";
  if (s.startsWith("emergency")) return "emergency";
  if (s.startsWith("did") || s.startsWith("subscriber")) return "dids";
  if (/country code|national number|trunk prefix|international prefix/.test(s))
    return "numbering";
  return "gateway";
}

/* ---------- Building blocks ---------- */

export function SwitchRow({
  checked,
  onChange,
  title,
  hint,
  disabled,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  title: string;
  hint?: ReactNode;
  disabled?: boolean;
}) {
  return (
    <label className="flex items-start gap-3 py-1">
      <span className="mt-0.5">
        <Switch
          checked={checked}
          onCheckedChange={onChange}
          disabled={disabled}
          label={title}
        />
      </span>
      <span className="min-w-0">
        <span className="block text-[13px] font-medium text-fg">{title}</span>
        {hint && <span className="block text-xs text-fg-subtle">{hint}</span>}
      </span>
    </label>
  );
}

export function IconButton({
  label,
  onClick,
  disabled,
  danger,
  children,
}: {
  label: string;
  onClick: () => void;
  disabled?: boolean;
  danger?: boolean;
  children: ReactNode;
}) {
  return (
    <Button
      type="button"
      size="icon"
      variant="ghost"
      className={cn("size-7", danger && "hover:text-err")}
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
    >
      {children}
    </Button>
  );
}

/** ListEditor edits a list of short strings as removable chips. */
export function ListEditor({
  values,
  onChange,
  placeholder,
  check,
  clean = (v) => v.trim(),
}: {
  values: string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
  check?: (v: string) => string | undefined;
  clean?: (v: string) => string;
}) {
  const [draft, setDraft] = useState("");
  const [err, setErr] = useState<string>();
  const add = () => {
    const items = draft
      .split(/[\s,]+/)
      .map(clean)
      .filter(Boolean);
    if (!items.length) return;
    for (const v of items) {
      const e = check?.(v);
      if (e) {
        setErr(e);
        return;
      }
    }
    onChange([...values, ...items.filter((v) => !values.includes(v))]);
    setDraft("");
    setErr(undefined);
  };
  return (
    <div className="space-y-1.5">
      {values.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {values.map((v, i) => (
            <span
              key={`${i}-${v}`}
              className="mono inline-flex items-center gap-1 rounded-md border border-line bg-surface-2 py-0.5 pr-1 pl-2 text-[12.5px]"
            >
              {v}
              <button
                type="button"
                aria-label={`Remove ${v}`}
                onClick={() => onChange(values.filter((_, j) => j !== i))}
                className="rounded p-0.5 text-fg-subtle hover:bg-surface-3 hover:text-fg disabled:hidden"
              >
                <X className="size-3" />
              </button>
            </span>
          ))}
        </div>
      )}
      <div className="flex gap-2">
        <Input
          value={draft}
          placeholder={placeholder}
          className="mono"
          aria-invalid={!!err || undefined}
          onChange={(e) => {
            setDraft(e.target.value);
            setErr(undefined);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              add();
            }
          }}
          onBlur={() => draft.trim() && add()}
        />
        <Button
          type="button"
          variant="outline"
          onClick={add}
          disabled={!draft.trim()}
        >
          <Plus className="size-3.5" /> Add
        </Button>
      </div>
      {err && <p className="text-xs text-err">{err}</p>}
    </div>
  );
}

export function SubHeading({ children }: { children: ReactNode }) {
  return <p className="label-caps pt-2 sm:col-span-2">{children}</p>;
}

/** Problems shows the server's validation problems for one part of the page. */
export function Problems({
  problems,
  dirty,
  className,
}: {
  problems: string[];
  dirty?: boolean;
  className?: string;
}) {
  if (!problems.length) return null;
  return (
    <Callout
      tone="warn"
      className={className}
      title={
        problems.length === 1
          ? "The saved settings have a problem here"
          : `The saved settings have ${problems.length} problems here`
      }
    >
      <ul className="list-disc space-y-0.5 pl-5">
        {problems.map((p) => (
          <li key={p}>{p}</li>
        ))}
      </ul>
      {dirty && (
        <p className="mt-1.5 text-xs text-fg-muted">
          Save to check your changes.
        </p>
      )}
    </Callout>
  );
}

/* ---------- Test a number ---------- */

type RouteFor = Schemas["RouteFor"];

const resultInfo: Record<RouteFor["result"], { tone: Tone; label: string }> = {
  short_code: { tone: "info", label: "Short code: answered by the gateway" },
  emergency: { tone: "err", label: "Emergency number: refused" },
  route: { tone: "ok", label: "Routed to a carrier" },
  rule: { tone: "ok", label: "Routed by a rule" },
  pbx: { tone: "ok", label: "Routed to a PBX" },
  blocked: { tone: "err", label: "Blocked by a rule" },
  unrouted: { tone: "warn", label: "Refused: no route" },
};

export function TestNumber({ dirty }: { dirty: boolean }) {
  const [number, setNumber] = useState("");
  const [caller, setCaller] = useState("");
  const [at, setAt] = useState("");
  const [minutes, setMinutes] = useState("1");
  const test = useMutation({
    mutationFn: (n: string) =>
      unwrap(
        api.POST("/pstn/test", {
          body: {
            number: n,
            caller: caller.trim() || undefined,
            at: at ? new Date(at).toISOString() : undefined,
            minutes: Number(minutes) > 0 ? Number(minutes) : undefined,
          },
        }),
      ),
  });
  const r = test.data;
  const info = r
    ? (r.result === "route" || r.result === "rule") && r.carriers.length === 0
      ? {
          tone: "warn" as Tone,
          label: "Route matches, but no carrier is enabled",
        }
      : resultInfo[r.result]
    : undefined;
  return (
    <Card>
      <CardHeader
        title="Test a number"
        description="What the saved settings do with a number as a subscriber would dial it: short code, emergency, a rule or route, the carriers in the order they are tried with an estimated price, the number and caller ID sent, or refused."
      />
      <div className="space-y-3 p-4">
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (number.trim()) test.mutate(number.trim());
          }}
        >
          <Input
            className="mono max-w-sm"
            value={number}
            maxLength={64}
            placeholder="5125550100, +447700900123, *998 or 911"
            aria-label="Number to test"
            onChange={(e) => setNumber(e.target.value)}
          />
          <Button
            type="submit"
            variant="outline"
            loading={test.isPending}
            disabled={!number.trim()}
          >
            <Search className="size-3.5" /> Test
          </Button>
        </form>
        <div className="flex flex-wrap items-end gap-3">
          <label className="text-xs text-fg-muted">
            Calling subscriber (MSISDN, optional)
            <Input
              className="mono mt-1 w-48"
              value={caller}
              maxLength={20}
              placeholder="15550001234"
              onChange={(e) => setCaller(digits(e.target.value))}
            />
          </label>
          <label className="text-xs text-fg-muted">
            When (optional)
            <Input
              type="datetime-local"
              className="mt-1 w-52"
              value={at}
              onChange={(e) => setAt(e.target.value)}
            />
          </label>
          <label className="text-xs text-fg-muted">
            Minutes (for the estimate)
            <Input
              type="number"
              min={0}
              className="mt-1 w-28"
              value={minutes}
              onChange={(e) => setMinutes(e.target.value)}
            />
          </label>
        </div>
        {dirty && (
          <p className="text-xs text-warn">
            Tests the saved settings: save to include your unsaved changes.
          </p>
        )}
        <ErrorBox error={test.error} />
        {r && info && (
          <div className="space-y-2 rounded-md border border-line bg-surface-2 px-3 py-2.5 text-[13px]">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={info.tone}>{info.label}</Badge>
              <span className="text-fg-muted">
                <span className="mono">{r.input}</span> normalised to{" "}
                <span className="mono text-fg">{r.normalised || "—"}</span>
              </span>
            </div>
            {r.rule && (
              <p>
                Rule: <span className="font-medium">{r.rule}</span>
              </p>
            )}
            {r.route && (
              <p>
                Route: <span className="font-medium">{r.route}</span>
              </p>
            )}
            {r.short_code && (
              <p>
                Short code: <span className="mono">{r.short_code}</span>
              </p>
            )}
            {(r.plan ?? []).length > 0 && (
              <div className="space-y-1">
                <ol className="list-decimal space-y-0.5 pl-5">
                  {(r.plan ?? []).map((st) => (
                    <li key={st.id} className="text-[12.5px]">
                      <span className="font-medium">{st.name || st.id}</span>
                      {st.role === "pbx" ? " (PBX)" : ""} gets{" "}
                      <span className="mono">{st.number}</span>
                      {st.cli ? (
                        <>
                          {" "}
                          from <span className="mono">{st.cli}</span>
                        </>
                      ) : null}
                      {st.estimate != null ? (
                        <span className="text-fg-muted">
                          {" "}
                          · about {st.estimate.toFixed(4)} {r.currency} (
                          {st.per_minute?.toFixed(4)}/min
                          {st.rate_prefix
                            ? `, rate for ${st.rate_prefix}`
                            : ", default rate"}
                          )
                        </span>
                      ) : (
                        <span className="text-fg-subtle"> · no rate</span>
                      )}
                    </li>
                  ))}
                </ol>
                {r.final_number && (
                  <p className="text-xs text-fg-muted">
                    Number after strip and prepend:{" "}
                    <span className="mono">{r.final_number}</span>
                    {r.cli ? (
                      <>
                        {" "}
                        · caller ID <span className="mono">{r.cli}</span>
                      </>
                    ) : null}
                  </p>
                )}
              </div>
            )}
            {(r.plan ?? []).length === 0 && r.carriers.length > 0 && (
              <ol className="list-decimal space-y-0.5 pl-5">
                {r.carriers.map((c) => (
                  <li key={c} className="mono text-[12.5px]">
                    {c}
                  </li>
                ))}
              </ol>
            )}
            <p className="text-fg-muted">{r.detail}</p>
          </div>
        )}
      </div>
    </Card>
  );
}
