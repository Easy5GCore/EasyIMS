import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  Plus,
  Route as RouteIcon,
  Shuffle,
  Trash2,
  Users,
  X,
} from "lucide-react";
import { cn } from "@/lib/utils";
import {
  Button,
  Callout,
  Card,
  CardHeader,
  Empty,
  Field,
  Input,
  Label,
  Select,
  Switch,
} from "@/components/ui";
import {
  digits,
  IconButton,
  ListEditor,
  nameRe,
  num,
  SwitchRow,
  type PSTN,
  type SetPSTN,
} from "@/components/pstn/common";
import type { Schemas } from "@/lib/api";

// Routing rules (ADR-0035): ordered rules with conditions and actions,
// caller groups, and the PBX links with their subscriber extensions. The
// checks mirror PSTN.validateRules in internal/ims/pstn_rules.go.

export type PSTNRule = Schemas["PSTNRule"];
export type CallerGroup = Schemas["CallerGroup"];

type Props = { p: PSTN; set: SetPSTN };

const days = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"] as const;
const patternRe = /^_?([0-9XZN]|\[[0-9-]+\])+\.?$/;
const hhmmRe = /^([01][0-9]|2[0-3]):[0-5][0-9]$/;

export const DEFAULT_FAILOVER_CODES = [408, 500, 502, 503, 504];

const rulesOf = (p: PSTN): PSTNRule[] => p.rules ?? [];

/** ruleProblems mirrors the rule checks of the server's validation. */
export function ruleProblems(r: PSTNRule, i: number, p: PSTN) {
  const out: string[] = [];
  const rules = rulesOf(p);
  const prefix = r.prefix ?? "";
  const pattern = (r.pattern ?? "").toUpperCase();
  if (!nameRe.test(r.name)) out.push("Needs a name (1–64 characters).");
  if (rules.some((x, j) => j !== i && x.name === r.name))
    out.push("Another rule has this name.");
  if (prefix && pattern) out.push("Use a prefix or a pattern, not both.");
  if (pattern) {
    if (!patternRe.test(pattern))
      out.push(
        "The pattern may use only digits, X, Z, N, [a-b] classes and a trailing dot.",
      );
  } else {
    if (digits(prefix) !== prefix || prefix.length > 15)
      out.push("The prefix must be digits (15 at most).");
    if (
      r.min_len < 1 ||
      r.max_len > 18 ||
      r.min_len > r.max_len ||
      r.max_len < prefix.length
    )
      out.push("The number lengths are invalid (1–18, minimum ≤ maximum).");
  }
  if (r.action === "route" && !prefix && !pattern && r.min_len < 7)
    out.push("A rule without a prefix must require at least 7 digits.");
  const t = r.time;
  if ((t.from && !hhmmRe.test(t.from)) || (t.to && !hhmmRe.test(t.to)))
    out.push("Times must be HH:MM.");
  for (const c of r.callers ?? [])
    if (c.length < 1 || c.length > 15)
      out.push(`Caller ${c} must be an MSISDN of 1–15 digits.`);
  for (const g of r.caller_groups ?? [])
    if (!(p.caller_groups ?? []).some((x) => x.name === g))
      out.push(`Caller group ${g} doesn't exist.`);
  if (r.action === "block") {
    if (r.block_cause < 1 || r.block_cause > 127)
      out.push("The block cause must be a Q.850 cause, 1–127.");
    return out;
  }
  if (r.strip_digits < 0 || r.strip_digits > 15) out.push("Strip 0–15 digits.");
  if (digits(r.prepend ?? "") !== (r.prepend ?? ""))
    out.push("Prepend must be digits.");
  if (r.set_cli && (r.set_cli.length < 3 || r.set_cli.length > 15))
    out.push("The caller ID must be 3–15 digits.");
  for (const c of r.failover.sip_codes)
    if (c < 300 || c > 699)
      out.push(`Failover code ${c} is not a SIP final response (300–699).`);
  if (r.carriers.length === 0) out.push("Needs at least one carrier.");
  for (const id of r.carriers)
    if (!p.carriers.some((c) => c.id === id))
      out.push(`Carrier ${id} doesn't exist.`);
  return out;
}

export function ruleSummary(r: PSTNRule) {
  const what = r.pattern
    ? `numbers matching ${r.pattern}`
    : `${r.min_len === r.max_len ? `${r.min_len}-digit` : `${r.min_len}–${r.max_len}-digit`} numbers${r.prefix ? ` starting with ${r.prefix}` : ""}`;
  const who =
    (r.callers?.length ?? 0) + (r.caller_groups?.length ?? 0) > 0
      ? " from the chosen callers"
      : "";
  const when =
    r.time.from || r.time.to || (r.time.days?.length ?? 0) > 0
      ? ` ${(r.time.days ?? []).join(", ") || "every day"}${r.time.from || r.time.to ? ` ${r.time.from || "00:00"}–${r.time.to || "23:59"}` : ""}${r.time.timezone ? ` ${r.time.timezone}` : ""}`
      : "";
  const does =
    r.action === "block"
      ? `blocks them (cause ${r.block_cause})`
      : `sends them to ${r.order === "cost" ? "the cheapest of" : ""} ${r.carriers.join(", ") || "no carrier"}`;
  return `${what}${who}${when}: ${does}${r.enabled ? "" : " (disabled)"}.`;
}

function uniqueRuleName(p: PSTN, want: string) {
  const names = new Set(rulesOf(p).map((r) => r.name));
  let name = want;
  for (let k = 2; names.has(name); k++) name = `${want} ${k}`;
  return name;
}

export function newRule(p: PSTN): PSTNRule {
  const carrier = p.carriers.find((c) => c.enabled && c.role !== "pbx")?.id;
  return {
    name: uniqueRuleName(p, `Rule ${rulesOf(p).length + 1}`),
    enabled: true,
    prefix: p.numbering.country_code,
    pattern: "",
    min_len: 1,
    max_len: 18,
    callers: [],
    caller_groups: [],
    time: { days: [], from: "", to: "", timezone: "" },
    action: "route",
    block_cause: 21,
    strip_digits: 0,
    prepend: "",
    set_cli: "",
    carriers: carrier ? [carrier] : [],
    order: "listed",
    failover: {
      sip_codes: [...DEFAULT_FAILOVER_CODES],
      unavailable: true,
      channel_limit: true,
    },
  };
}

/** routeToRule mirrors routeAsRule in Go: the rule that does what the route does. */
export function routeToRule(r: Schemas["PSTNRoute"]): PSTNRule {
  return {
    name: r.name,
    enabled: r.enabled,
    prefix: r.prefix ?? "",
    pattern: "",
    min_len: r.min_len,
    max_len: r.max_len,
    callers: [],
    caller_groups: [],
    time: { days: [], from: "", to: "", timezone: "" },
    action: "route",
    block_cause: 21,
    strip_digits: 0,
    prepend: "",
    set_cli: "",
    carriers: [...r.carriers],
    order: "listed",
    // What routes always did: the next carrier when one is unavailable or full.
    failover: { sip_codes: [], unavailable: true, channel_limit: true },
  };
}

export function RulesSection({ p, set }: Props) {
  const rules = rulesOf(p);
  const move = (i: number, d: number) =>
    set((s) => {
      const r = (s.rules ??= []);
      [r[i], r[i + d]] = [r[i + d], r[i]];
    });
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Rules"
          description="Rules are checked from the top, before the prefix routes: the first enabled rule whose conditions all hold decides the call. A rule can send the call to carriers (the cheapest first if you like), block it, or change the number and caller ID on the way out. Emergency numbers and short codes are never reached by a rule."
          actions={
            <>
              {p.routes.length > 0 && (
                <Button
                  size="sm"
                  variant="outline"
                  title="Replace the prefix routes by rules that do the same, after your existing rules"
                  onClick={() =>
                    set((s) => {
                      (s.rules ??= []).push(...s.routes.map(routeToRule));
                      s.routes = [];
                    })
                  }
                >
                  <Shuffle className="size-3.5" /> Convert {p.routes.length}{" "}
                  route{p.routes.length === 1 ? "" : "s"} to rules
                </Button>
              )}
              <Button
                size="sm"
                onClick={() =>
                  set((s) => void (s.rules ??= []).push(newRule(s)))
                }
              >
                <Plus className="size-3.5" /> Add rule
              </Button>
            </>
          }
        />
        {rules.length === 0 ? (
          <Empty icon={<RouteIcon className="size-6" />} title="No rules">
            The prefix routes under Routes keep working. Add a rule to route by
            caller or time of day, order carriers by cost, change numbers, set
            the caller ID or block numbers.
          </Empty>
        ) : (
          <ol className="divide-y divide-line">
            {rules.map((r, i) => (
              <RuleRow
                key={i}
                p={p}
                set={set}
                r={r}
                i={i}
                last={i === rules.length - 1}
                move={move}
              />
            ))}
          </ol>
        )}
      </Card>
      <CallerGroupsCard p={p} set={set} />
    </div>
  );
}

function RuleRow({
  p,
  set,
  r,
  i,
  last,
  move,
}: Props & {
  r: PSTNRule;
  i: number;
  last: boolean;
  move: (i: number, d: number) => void;
}) {
  const upd = (fn: (r: PSTNRule) => void) =>
    set((s) => fn((s.rules ??= [])[i]));
  const problems = ruleProblems(r, i, p);
  const avail = p.carriers.filter((c) => !r.carriers.includes(c.id));
  const useCost = r.order === "cost";
  const groups = p.caller_groups ?? [];
  const block = r.action === "block";
  return (
    <li className="space-y-3 px-4 py-3.5">
      <div className="flex flex-wrap items-end gap-3">
        <span className="mb-1.5 grid size-6 shrink-0 place-items-center rounded-full border border-line-strong text-[11px] tabular-nums">
          {i + 1}
        </span>
        <div className="w-52">
          <Field label="Name">
            <Input
              value={r.name}
              onChange={(e) => upd((x) => void (x.name = e.target.value))}
            />
          </Field>
        </div>
        <div className="w-40">
          <Field label="Action">
            <Select
              value={r.action}
              onChange={(e) =>
                upd(
                  (x) => void (x.action = e.target.value as PSTNRule["action"]),
                )
              }
            >
              <option value="route">Route to carriers</option>
              <option value="block">Block the call</option>
            </Select>
          </Field>
        </div>
        <label className="mb-1.5 flex items-center gap-2 text-[13px]">
          <Switch
            checked={r.enabled}
            label={`Enable rule ${r.name}`}
            onCheckedChange={(v) => upd((x) => void (x.enabled = v))}
          />
          Enabled
        </label>
        <span className="flex-1" />
        <div className="mb-0.5 flex gap-0.5">
          <IconButton
            label="Move up"
            disabled={i === 0}
            onClick={() => move(i, -1)}
          >
            <ArrowUp className="size-4" />
          </IconButton>
          <IconButton
            label="Move down"
            disabled={last}
            onClick={() => move(i, 1)}
          >
            <ArrowDown className="size-4" />
          </IconButton>
          <IconButton
            label={`Delete rule ${r.name}`}
            danger
            onClick={() => set((s) => void (s.rules ??= []).splice(i, 1))}
          >
            <Trash2 className="size-4" />
          </IconButton>
        </div>
      </div>

      <div className="grid gap-3 pl-9 sm:grid-cols-2 xl:grid-cols-4">
        <Field label="Prefix" hint="International digits, such as 1 or 44.">
          <Input
            className="mono"
            value={r.prefix ?? ""}
            placeholder="any"
            disabled={!!r.pattern}
            onChange={(e) =>
              upd((x) => void (x.prefix = digits(e.target.value)))
            }
          />
        </Field>
        <Field
          label="or Pattern"
          hint="X any digit, Z 1–9, N 2–9, [2-4], trailing . for more digits."
        >
          <Input
            className="mono"
            value={r.pattern ?? ""}
            placeholder="1NXXNXXXXXX"
            disabled={!!r.prefix}
            onChange={(e) =>
              upd((x) => void (x.pattern = e.target.value.toUpperCase().trim()))
            }
          />
        </Field>
        <Field label="Min digits">
          <Input
            type="number"
            value={r.min_len}
            disabled={!!r.pattern}
            onChange={(e) => upd((x) => void (x.min_len = num(e.target.value)))}
          />
        </Field>
        <Field label="Max digits">
          <Input
            type="number"
            value={r.max_len}
            disabled={!!r.pattern}
            onChange={(e) => upd((x) => void (x.max_len = num(e.target.value)))}
          />
        </Field>
      </div>

      <div className="grid gap-3 pl-9 lg:grid-cols-2">
        <div className="space-y-1.5">
          <Label>Only these callers (blank: everyone)</Label>
          <ListEditor
            values={r.callers ?? []}
            placeholder="MSISDN, such as 15550001234"
            clean={(v) => digits(v)}
            check={(v) =>
              v.length > 15 ? "An MSISDN has 15 digits at most" : undefined
            }
            onChange={(v) => upd((x) => void (x.callers = v))}
          />
          {groups.length > 0 && (
            <div className="flex flex-wrap gap-1.5 pt-1">
              {groups.map((g) => {
                const on = (r.caller_groups ?? []).includes(g.name);
                return (
                  <button
                    type="button"
                    key={g.name}
                    aria-pressed={on}
                    onClick={() =>
                      upd((x) => {
                        const cur = x.caller_groups ?? [];
                        x.caller_groups = on
                          ? cur.filter((n) => n !== g.name)
                          : [...cur, g.name];
                      })
                    }
                    className={cn(
                      "rounded-md border px-2 py-0.5 text-[12.5px]",
                      on
                        ? "border-accent bg-accent-soft text-fg"
                        : "border-line bg-surface-2 text-fg-muted",
                    )}
                  >
                    <Users className="mr-1 inline size-3" />
                    {g.name}
                  </button>
                );
              })}
            </div>
          )}
        </div>
        <div className="space-y-1.5">
          <Label>Only at these times (blank: always)</Label>
          <div className="flex flex-wrap gap-1">
            {days.map((d) => {
              const on = (r.time.days ?? []).includes(d);
              return (
                <button
                  type="button"
                  key={d}
                  aria-pressed={on}
                  onClick={() =>
                    upd((x) => {
                      const cur = x.time.days ?? [];
                      x.time.days = on
                        ? cur.filter((n) => n !== d)
                        : days.filter((n) => n === d || cur.includes(n));
                    })
                  }
                  className={cn(
                    "w-10 rounded-md border py-0.5 text-[12.5px] uppercase",
                    on
                      ? "border-accent bg-accent-soft text-fg"
                      : "border-line bg-surface-2 text-fg-muted",
                  )}
                >
                  {d}
                </button>
              );
            })}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Input
              type="time"
              className="w-32"
              aria-label="From"
              value={r.time.from ?? ""}
              onChange={(e) => upd((x) => void (x.time.from = e.target.value))}
            />
            <span className="text-xs text-fg-muted">to</span>
            <Input
              type="time"
              className="w-32"
              aria-label="To"
              value={r.time.to ?? ""}
              onChange={(e) => upd((x) => void (x.time.to = e.target.value))}
            />
            <Input
              className="mono w-48"
              aria-label="Time zone"
              placeholder="Time zone, e.g. America/Chicago"
              value={r.time.timezone ?? ""}
              onChange={(e) =>
                upd((x) => void (x.time.timezone = e.target.value.trim()))
              }
            />
          </div>
          <p className="text-xs text-fg-subtle">
            The day is the day the call is made; a From later than To runs over
            midnight. Blank time zone uses the host's.
          </p>
        </div>
      </div>

      {block ? (
        <div className="grid gap-3 pl-9 sm:grid-cols-2 xl:grid-cols-4">
          <Field
            label="Q.850 cause"
            hint="21 (call rejected) is what the caller sees as a refusal."
          >
            <Input
              type="number"
              value={r.block_cause}
              onChange={(e) =>
                upd((x) => void (x.block_cause = num(e.target.value)))
              }
            />
          </Field>
        </div>
      ) : (
        <>
          <div className="grid gap-3 pl-9 sm:grid-cols-2 xl:grid-cols-4">
            <Field label="Strip leading digits">
              <Input
                type="number"
                value={r.strip_digits}
                onChange={(e) =>
                  upd((x) => void (x.strip_digits = num(e.target.value)))
                }
              />
            </Field>
            <Field label="Then prepend">
              <Input
                className="mono"
                value={r.prepend ?? ""}
                placeholder="none"
                onChange={(e) =>
                  upd((x) => void (x.prepend = digits(e.target.value)))
                }
              />
            </Field>
            <Field
              label="Caller ID to send"
              hint="Blank: the subscriber's own (DID or MSISDN)."
            >
              <Input
                className="mono"
                value={r.set_cli ?? ""}
                placeholder="subscriber's own"
                onChange={(e) =>
                  upd((x) => void (x.set_cli = digits(e.target.value)))
                }
              />
            </Field>
            <Field label="Carrier order">
              <Select
                value={r.order}
                onChange={(e) =>
                  upd(
                    (x) => void (x.order = e.target.value as PSTNRule["order"]),
                  )
                }
              >
                <option value="listed">As listed</option>
                <option value="cost">Cheapest first (rates)</option>
              </Select>
            </Field>
          </div>
          <div className="pl-9">
            <Label>
              Carriers {useCost ? "(tried cheapest first)" : "(tried in order)"}
            </Label>
            <div className="flex flex-wrap items-center gap-1.5">
              {r.carriers.map((id, j) => {
                const c = p.carriers.find((x) => x.id === id);
                return (
                  <span
                    key={id}
                    className={cn(
                      "inline-flex items-center gap-1 rounded-md border py-0.5 pr-1 pl-2 text-[12.5px]",
                      c
                        ? "border-line bg-surface-2"
                        : "border-err/40 bg-err-soft",
                      c && !c.enabled && "opacity-60",
                    )}
                  >
                    {!useCost && (
                      <span className="text-fg-subtle tabular-nums">
                        {j + 1}.
                      </span>
                    )}
                    {c?.name || id}
                    {c?.role === "pbx" && (
                      <span className="text-[11px] text-fg-muted">(PBX)</span>
                    )}
                    {c && !c.enabled && (
                      <span className="text-[11px] text-fg-muted">
                        (disabled)
                      </span>
                    )}
                    {!useCost && (
                      <button
                        type="button"
                        aria-label={`Try ${c?.name || id} earlier`}
                        title="Try earlier"
                        disabled={j === 0}
                        onClick={() =>
                          upd((x) => {
                            [x.carriers[j - 1], x.carriers[j]] = [
                              x.carriers[j],
                              x.carriers[j - 1],
                            ];
                          })
                        }
                        className="rounded p-0.5 text-fg-subtle hover:bg-surface-3 hover:text-fg disabled:hidden"
                      >
                        <ChevronLeft className="size-3" />
                      </button>
                    )}
                    <button
                      type="button"
                      aria-label={`Remove ${c?.name || id}`}
                      onClick={() => upd((x) => void x.carriers.splice(j, 1))}
                      className="rounded p-0.5 text-fg-subtle hover:bg-surface-3 hover:text-fg"
                    >
                      <X className="size-3" />
                    </button>
                  </span>
                );
              })}
              {avail.length > 0 && (
                <Select
                  value=""
                  aria-label="Add a carrier to this rule"
                  className="h-7 text-xs"
                  onChange={(e) => {
                    const id = e.target.value;
                    if (id) upd((x) => void x.carriers.push(id));
                  }}
                >
                  <option value="">Add carrier…</option>
                  {avail.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name || c.id}
                    </option>
                  ))}
                </Select>
              )}
              {p.carriers.length === 0 && (
                <span className="text-xs text-fg-muted">
                  Add a carrier first.
                </span>
              )}
            </div>
            {useCost && (
              <p className="mt-1 text-xs text-fg-subtle">
                The price of a one-minute call from each carrier's rate table
                (the longest matching prefix) orders them; carriers with no rate
                for the number come last.
              </p>
            )}
          </div>
          <div className="space-y-1.5 pl-9">
            <Label>Try the next carrier when</Label>
            <div className="grid gap-x-6 sm:grid-cols-2">
              <SwitchRow
                checked={r.failover.unavailable}
                onChange={(v) => upd((x) => void (x.failover.unavailable = v))}
                title="A carrier is unreachable or congested"
                hint="No answer, failed keepalive (qualify) or congestion."
              />
              <SwitchRow
                checked={r.failover.channel_limit}
                onChange={(v) =>
                  upd((x) => void (x.failover.channel_limit = v))
                }
                title="A carrier is at its channel limit"
              />
            </div>
            <ListEditor
              values={r.failover.sip_codes.map(String)}
              placeholder="SIP response codes, such as 503"
              clean={(v) => digits(v)}
              check={(v) =>
                +v < 300 || +v > 699
                  ? "A SIP final response, 300–699"
                  : undefined
              }
              onChange={(v) =>
                upd((x) => void (x.failover.sip_codes = v.map(Number)))
              }
            />
            <p className="text-xs text-fg-subtle">
              A rule never moves on after busy, no answer or a normal clearing.
            </p>
          </div>
        </>
      )}
      <div className="pl-9">
        <p className="text-xs text-fg-muted">{ruleSummary(r)}</p>
        {problems.map((m) => (
          <p key={m} className="text-xs text-err">
            {m}
          </p>
        ))}
      </div>
    </li>
  );
}

/* ---------- Caller groups ---------- */

function CallerGroupsCard({ p, set }: Props) {
  const groups = p.caller_groups ?? [];
  return (
    <Card>
      <CardHeader
        title="Caller groups"
        description="Named sets of subscribers (by MSISDN or by the digits their MSISDN starts with) that rules can be limited to."
        actions={
          <Button
            size="sm"
            variant="outline"
            onClick={() =>
              set((s) => {
                (s.caller_groups ??= []).push({
                  name: `Group ${(s.caller_groups?.length ?? 0) + 1}`,
                  members: [],
                  prefixes: [],
                });
              })
            }
          >
            <Plus className="size-3.5" /> Add group
          </Button>
        }
      />
      {groups.length === 0 ? (
        <p className="px-4 py-3 text-[13px] text-fg-muted">
          No groups. A rule can also name callers one by one.
        </p>
      ) : (
        <ul className="divide-y divide-line">
          {groups.map((g, i) => {
            const upd = (fn: (g: CallerGroup) => void) =>
              set((s) => fn((s.caller_groups ??= [])[i]));
            const dup = groups.some((x, j) => j !== i && x.name === g.name);
            return (
              <li
                key={i}
                className="grid gap-3 px-4 py-3 lg:grid-cols-[14rem_1fr_1fr_auto]"
              >
                <Field
                  label="Name"
                  error={
                    !nameRe.test(g.name)
                      ? "1–64 characters"
                      : dup
                        ? "Another group has this name"
                        : undefined
                  }
                >
                  <Input
                    value={g.name}
                    onChange={(e) => {
                      const old = g.name;
                      const v = e.target.value;
                      set((s) => {
                        (s.caller_groups ??= [])[i].name = v;
                        for (const r of s.rules ?? [])
                          r.caller_groups = (r.caller_groups ?? []).map((n) =>
                            n === old ? v : n,
                          );
                      });
                    }}
                  />
                </Field>
                <div>
                  <Label>Members (MSISDNs)</Label>
                  <ListEditor
                    values={g.members ?? []}
                    placeholder="15550001234"
                    clean={(v) => digits(v)}
                    onChange={(v) => upd((x) => void (x.members = v))}
                  />
                </div>
                <div>
                  <Label>Or MSISDNs starting with</Label>
                  <ListEditor
                    values={g.prefixes ?? []}
                    placeholder="1555999"
                    clean={(v) => digits(v)}
                    onChange={(v) => upd((x) => void (x.prefixes = v))}
                  />
                </div>
                <div className="pt-5">
                  <IconButton
                    label={`Delete group ${g.name}`}
                    danger
                    onClick={() =>
                      set((s) => void (s.caller_groups ??= []).splice(i, 1))
                    }
                  >
                    <Trash2 className="size-4" />
                  </IconButton>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </Card>
  );
}

/* ---------- PBX links ---------- */

export function PBXSection({ p, set }: Props) {
  const pbx = p.carriers.filter((c) => c.role === "pbx");
  const exts = p.extensions ?? [];
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="PBX links"
          description="A PBX trunk is a carrier with the role PBX and an extension range, such as 2xxx. Phones dial an extension in the range and the call goes to the PBX; the PBX reaches phones by MSISDN, DID or the short extension below. A PBX never reaches a carrier or another PBX through the gateway."
        />
        {pbx.length === 0 ? (
          <Empty icon={<RouteIcon className="size-6" />} title="No PBX trunk">
            Add a carrier on the Carriers page and set its role to PBX (step 4
            of the carrier dialog) to link a PBX.
          </Empty>
        ) : (
          <ul className="divide-y divide-line text-[13px]">
            {pbx.map((c) => (
              <li
                key={c.id}
                className="flex flex-wrap items-center gap-3 px-4 py-2.5"
              >
                <span className="font-medium">{c.name}</span>
                <span className="mono text-fg-muted">{c.hosts.join(", ")}</span>
                <span className="flex-1" />
                <span className="text-fg-muted">Extensions</span>
                {(c.extensions ?? []).map((e) => (
                  <span
                    key={e}
                    className="mono rounded-md border border-line bg-surface-2 px-2 py-0.5"
                  >
                    {e}
                  </span>
                ))}
                {!c.enabled && (
                  <span className="text-fg-muted">(disabled)</span>
                )}
              </li>
            ))}
          </ul>
        )}
      </Card>
      <Card>
        <CardHeader
          title="Subscriber extensions"
          description="A short extension for a subscriber: the PBX can dial it instead of the MSISDN, and sees it as the caller ID when this subscriber calls an extension. Outside the PBX ranges, 2–8 digits, one per subscriber."
          actions={
            <Button
              size="sm"
              onClick={() =>
                set(
                  (s) =>
                    void (s.extensions ??= []).push({
                      extension: "",
                      msisdn: "",
                    }),
                )
              }
            >
              <Plus className="size-3.5" /> Add extension
            </Button>
          }
        />
        {exts.length === 0 ? (
          <p className="px-4 py-3 text-[13px] text-fg-muted">
            No short extensions: the PBX dials subscribers by MSISDN or DID.
          </p>
        ) : (
          <ul className="divide-y divide-line">
            {exts.map((e, i) => {
              const upd = (fn: (e: Schemas["SubscriberExtension"]) => void) =>
                set((s) => fn((s.extensions ??= [])[i]));
              const err =
                e.extension.length < 2 || e.extension.length > 8
                  ? "2–8 digits"
                  : exts.some((x, j) => j !== i && x.extension === e.extension)
                    ? "Used twice"
                    : undefined;
              return (
                <li
                  key={i}
                  className="flex flex-wrap items-end gap-3 px-4 py-3"
                >
                  <div className="w-40">
                    <Field label="Extension" error={err}>
                      <Input
                        className="mono"
                        value={e.extension}
                        placeholder="4001"
                        onChange={(ev) =>
                          upd(
                            (x) => void (x.extension = digits(ev.target.value)),
                          )
                        }
                      />
                    </Field>
                  </div>
                  <div className="w-56">
                    <Field
                      label="Subscriber MSISDN"
                      error={
                        e.msisdn.length < 1 ? "Needs an MSISDN" : undefined
                      }
                    >
                      <Input
                        className="mono"
                        value={e.msisdn}
                        placeholder="15550001234"
                        onChange={(ev) =>
                          upd((x) => void (x.msisdn = digits(ev.target.value)))
                        }
                      />
                    </Field>
                  </div>
                  <IconButton
                    label={`Delete extension ${e.extension}`}
                    danger
                    onClick={() =>
                      set((s) => void (s.extensions ??= []).splice(i, 1))
                    }
                  >
                    <Trash2 className="size-4" />
                  </IconButton>
                </li>
              );
            })}
          </ul>
        )}
      </Card>
      <Callout tone="info" title="Dialling the PBX">
        The S-CSCF sends a number it doesn't know to the gateway, so phones need
        no special setup: they dial the extension. If an extension is also a
        subscriber's MSISDN, the subscriber wins; keep ranges outside your
        MSISDNs.
      </Callout>
    </div>
  );
}
