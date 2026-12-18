import { useEffect, useRef, useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  Grid3x3,
  Play,
  Plus,
  Route as RouteIcon,
  Square,
  Trash2,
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
  Table,
  Td,
  Th,
} from "@/components/ui";
import {
  digits,
  IconButton,
  isIP,
  isLoopback,
  isUnspecified,
  ListEditor,
  nameRe,
  normalise,
  num,
  routeMatch,
  sampleNational,
  shortCodeRe,
  SwitchRow,
  toneZoneRe,
  type Numbering,
  type PSTN,
  type PSTNRoute,
  type SetPSTN,
  type ShortCode,
} from "@/components/pstn/common";
import { DIDTable } from "@/components/pstn/dids";
import {
  ringbackSampleId,
  ringbackSampleURL,
  ringbackToneError,
  ringbackToneLabel,
  toneZones,
  type RingbackProfile,
} from "@/lib/ringback";
import { EmergencyAckStatus } from "@/components/config/EmergencyAck";

// The PSTN settings editors other than carriers, shared by the page's
// sections and the setup wizard.

type Props = { p: PSTN; set: SetPSTN };

/* ---------- Routes ---------- */

export function routeProblems(r: PSTNRoute, i: number, p: PSTN) {
  const out: string[] = [];
  const prefix = r.prefix ?? "";
  if (!nameRe.test(r.name)) out.push("Needs a name (1–64 characters).");
  if (p.routes.some((x, j) => j !== i && x.name === r.name))
    out.push("Another route has this name.");
  if (digits(prefix) !== prefix || prefix.length > 15)
    out.push("The prefix must be digits.");
  if (
    r.min_len < 1 ||
    r.max_len > 18 ||
    r.min_len > r.max_len ||
    r.max_len < prefix.length
  )
    out.push(
      "The number lengths are invalid (1–18, minimum ≤ maximum, at least the prefix).",
    );
  if (prefix === "" && r.min_len < 7)
    out.push("A route without a prefix must require at least 7 digits.");
  for (const e of p.emergency.numbers) {
    if (routeMatch(r, e) || routeMatch(r, normalise(p.numbering, e)))
      out.push(`Would send emergency number ${e} to a carrier.`);
  }
  for (const sc of p.short_codes) {
    if (routeMatch(r, sc.code)) out.push(`Also matches short code ${sc.code}.`);
  }
  if (r.carriers.length === 0) out.push("Needs at least one carrier.");
  for (const id of r.carriers) {
    if (!p.carriers.some((c) => c.id === id))
      out.push(`Carrier ${id} doesn't exist.`);
  }
  return out;
}

export function routeSummary(r: PSTNRoute) {
  const len =
    r.min_len === r.max_len
      ? `${r.min_len}-digit numbers`
      : `numbers of ${r.min_len}–${r.max_len} digits`;
  return `Matches ${len}${r.prefix ? ` starting with ${r.prefix}` : ", any prefix"}${r.enabled ? "" : " (disabled)"}.`;
}

function uniqueName(p: PSTN, want: string) {
  const names = new Set(p.routes.map((r) => r.name));
  let name = want;
  for (let k = 2; names.has(name); k++) name = `${want} ${k}`;
  return name;
}

/** nationalRoute covers the plan's own numbers: NANP is prefix 1, 11 digits. */
export function nationalRoute(p: PSTN, carrier?: string): PSTNRoute {
  const n = p.numbering;
  const len = n.country_code.length + n.national_length;
  return {
    name: uniqueName(p, n.country_code === "1" ? "NANP" : "National"),
    enabled: true,
    prefix: n.country_code,
    min_len: len,
    max_len: len,
    carriers: carrier ? [carrier] : [],
  };
}

/** internationalRoute covers every other country: no prefix, 7–15 digits. */
export function internationalRoute(p: PSTN, carrier?: string): PSTNRoute {
  return {
    name: uniqueName(p, "International"),
    enabled: true,
    prefix: "",
    min_len: 7,
    max_len: 15,
    carriers: carrier ? [carrier] : [],
  };
}

function newRoute(p: PSTN): PSTNRoute {
  const carrier = p.carriers.find((c) => c.enabled)?.id;
  if (p.routes.length === 0) return nationalRoute(p, carrier);
  return {
    ...nationalRoute(p, carrier),
    name: uniqueName(p, `Route ${p.routes.length + 1}`),
  };
}

export function RoutesSection({ p, set }: Props) {
  const move = (i: number, d: number) =>
    set((s) => {
      [s.routes[i], s.routes[i + d]] = [s.routes[i + d], s.routes[i]];
    });
  return (
    <Card>
      <CardHeader
        title="Routes"
        description="Dialled numbers are normalised to international digits without + and checked against the routes from the top: the first enabled route that matches takes the call. Its carriers are tried in order, the next one only when a carrier can't take the call, never after busy or no answer. A number no route matches is refused; there is never a catch-all."
        actions={
          <Button
            size="sm"
            onClick={() => set((s) => void s.routes.push(newRoute(s)))}
          >
            <Plus className="size-3.5" /> Add route
          </Button>
        }
      />
      {p.routes.length === 0 ? (
        <Empty icon={<RouteIcon className="size-6" />} title="No routes">
          Without routes no call reaches a carrier. Add one that matches your
          country's numbers
          {p.carriers.length === 0 ? " once a carrier exists" : ""}.
        </Empty>
      ) : (
        <ol className="divide-y divide-line">
          {p.routes.map((r, i) => {
            const problems = routeProblems(r, i, p);
            const avail = p.carriers.filter((c) => !r.carriers.includes(c.id));
            const upd = (fn: (r: PSTNRoute) => void) =>
              set((s) => fn(s.routes[i]));
            return (
              <li key={i} className="space-y-3 px-4 py-3.5">
                <div className="flex flex-wrap items-end gap-3">
                  <span className="mb-1.5 grid size-6 shrink-0 place-items-center rounded-full border border-line-strong text-[11px] tabular-nums">
                    {i + 1}
                  </span>
                  <div className="w-52">
                    <Field label="Name">
                      <Input
                        value={r.name}
                        onChange={(e) =>
                          upd((x) => void (x.name = e.target.value))
                        }
                      />
                    </Field>
                  </div>
                  <div className="w-32">
                    <Field label="Prefix">
                      <Input
                        className="mono"
                        value={r.prefix ?? ""}
                        placeholder="any"
                        onChange={(e) =>
                          upd((x) => void (x.prefix = digits(e.target.value)))
                        }
                      />
                    </Field>
                  </div>
                  <div className="w-24">
                    <Field label="Min digits">
                      <Input
                        type="number"
                        value={r.min_len}
                        onChange={(e) =>
                          upd((x) => void (x.min_len = num(e.target.value)))
                        }
                      />
                    </Field>
                  </div>
                  <div className="w-24">
                    <Field label="Max digits">
                      <Input
                        type="number"
                        value={r.max_len}
                        onChange={(e) =>
                          upd((x) => void (x.max_len = num(e.target.value)))
                        }
                      />
                    </Field>
                  </div>
                  <label className="mb-1.5 flex items-center gap-2 text-[13px]">
                    <Switch
                      checked={r.enabled}
                      label={`Enable route ${r.name}`}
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
                      disabled={i === p.routes.length - 1}
                      onClick={() => move(i, 1)}
                    >
                      <ArrowDown className="size-4" />
                    </IconButton>
                    <IconButton
                      label={`Delete route ${r.name}`}
                      danger
                      onClick={() => set((s) => void s.routes.splice(i, 1))}
                    >
                      <Trash2 className="size-4" />
                    </IconButton>
                  </div>
                </div>
                <div className="pl-9">
                  <Label>Carriers, tried in order</Label>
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
                          <span className="text-fg-subtle tabular-nums">
                            {j + 1}.
                          </span>
                          {c?.name || id}
                          {c && !c.enabled && (
                            <span className="text-[11px] text-fg-muted">
                              (disabled)
                            </span>
                          )}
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
                          <button
                            type="button"
                            aria-label={`Remove ${c?.name || id}`}
                            onClick={() =>
                              upd((x) => void x.carriers.splice(j, 1))
                            }
                            className="rounded p-0.5 text-fg-subtle hover:bg-surface-3 hover:text-fg disabled:hidden"
                          >
                            <X className="size-3" />
                          </button>
                        </span>
                      );
                    })}
                    {avail.length > 0 && (
                      <Select
                        value=""
                        aria-label="Add a carrier to this route"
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
                  <p className="mt-2 text-xs text-fg-muted">
                    {routeSummary(r)}
                  </p>
                  {problems.map((m) => (
                    <p key={m} className="text-xs text-err">
                      {m}
                    </p>
                  ))}
                </div>
              </li>
            );
          })}
        </ol>
      )}
    </Card>
  );
}

/* ---------- Numbers ---------- */

export function numberingErrors(n: Numbering) {
  const e: Partial<Record<keyof Numbering, string>> = {};
  const tp = n.trunk_prefix ?? "";
  if (
    !n.country_code ||
    n.country_code.length > 3 ||
    digits(n.country_code) !== n.country_code ||
    n.country_code[0] === "0"
  )
    e.country_code = "1–3 digits, not starting with 0";
  if (n.national_length < 4 || n.national_length > 14)
    e.national_length = "4–14";
  if (tp.length > 2 || digits(tp) !== tp) e.trunk_prefix = "At most 2 digits";
  if (
    !n.intl_prefix ||
    n.intl_prefix.length > 4 ||
    digits(n.intl_prefix) !== n.intl_prefix
  )
    e.intl_prefix = "1–4 digits";
  return e;
}

export function NumberingCard({
  p,
  set,
  actions,
}: Props & { actions?: React.ReactNode }) {
  const n = p.numbering;
  const e = numberingErrors(n);
  const nat = sampleNational(n);
  const tp = n.trunk_prefix ?? "";
  const foreign = n.country_code === "44" ? "15125550100" : "447700900123";
  const examples = [
    nat,
    ...(tp && tp !== n.country_code ? [tp + nat] : []),
    ...(n.intl_prefix ? [n.intl_prefix + foreign] : []),
    "+" + n.country_code + nat,
  ];
  const updN = (fn: (n: Numbering) => void) => set((s) => fn(s.numbering));
  return (
    <Card>
      <CardHeader
        title="Numbering plan"
        description="Turns what subscribers dial and carriers send into one form: international digits without + (the form MSISDNs, DIDs and routes use)."
        actions={actions}
      />
      <div className="grid gap-4 p-4 sm:grid-cols-2 xl:grid-cols-4">
        <Field
          label="Country code"
          error={e.country_code}
          hint="1 for NANP, 44 for the UK."
        >
          <Input
            className="mono"
            value={n.country_code}
            aria-invalid={!!e.country_code || undefined}
            onChange={(ev) =>
              updN((x) => void (x.country_code = digits(ev.target.value)))
            }
          />
        </Field>
        <Field
          label="National number length"
          error={e.national_length}
          hint="Digits without the trunk prefix (10 in NANP)."
        >
          <Input
            type="number"
            value={n.national_length}
            aria-invalid={!!e.national_length || undefined}
            onChange={(ev) =>
              updN((x) => void (x.national_length = num(ev.target.value)))
            }
          />
        </Field>
        <Field
          label="Trunk prefix"
          error={e.trunk_prefix}
          hint="Dialled before a national number: 1 in NANP, 0 in most of Europe; may be blank."
        >
          <Input
            className="mono"
            value={tp}
            placeholder="none"
            aria-invalid={!!e.trunk_prefix || undefined}
            onChange={(ev) =>
              updN((x) => void (x.trunk_prefix = digits(ev.target.value)))
            }
          />
        </Field>
        <Field
          label="International prefix"
          error={e.intl_prefix}
          hint="Dialled before an international number: 011 in NANP, 00 elsewhere."
        >
          <Input
            className="mono"
            value={n.intl_prefix}
            aria-invalid={!!e.intl_prefix || undefined}
            onChange={(ev) =>
              updN((x) => void (x.intl_prefix = digits(ev.target.value)))
            }
          />
        </Field>
      </div>
      {Object.keys(e).length === 0 && (
        <div className="border-t border-line px-4 py-3">
          <p className="label-caps mb-1.5">How dialled numbers are read</p>
          <ul className="grid gap-x-6 gap-y-0.5 text-[12.5px] sm:grid-cols-2">
            {examples.map((x, i) => (
              <li key={i} className="mono">
                {x} <span className="text-fg-subtle">→</span> {normalise(n, x)}
              </li>
            ))}
          </ul>
        </div>
      )}
    </Card>
  );
}

export function NumbersSection({ p, set }: Props) {
  return (
    <>
      <NumberingCard p={p} set={set} />
      <DIDTable p={p} set={set} />
    </>
  );
}

/* ---------- Short codes ---------- */

const actionOrder = [
  "ani",
  "echo",
  "parrot",
  "dtmf",
  "tone",
  "clock",
  "callback",
  "ringback",
  "quality",
  "emergency_test",
  "alias",
  "reject",
];
export const actionLabel: Record<string, string> = {
  ani: "Read back my number",
  echo: "Echo test",
  parrot: "Parrot (record, play back)",
  dtmf: "DTMF test",
  tone: "Test tone",
  clock: "Speaking clock",
  callback: "Call me back",
  ringback: "Ringback and early media",
  quality: "Line quality",
  emergency_test: "Emergency routing test",
  alias: "Alias (dial another number)",
  reject: "Reject",
};
/** The parameter each action takes; actions not listed take none. */
const actionParam: Record<string, { placeholder: string; hint: string }> = {
  tone: { placeholder: "1004", hint: "Frequency in Hz, 100–8000" },
  callback: { placeholder: "30", hint: "Delay in seconds, 5–600" },
  reject: { placeholder: "21", hint: "Q.850 cause, 1–127" },
  alias: { placeholder: "15125550100", hint: "The number to dial instead" },
};

function shortCodeProblems(sc: ShortCode, i: number, p: PSTN) {
  const out: string[] = [];
  const param = sc.param ?? "";
  if (!shortCodeRe.test(sc.code))
    out.push("Up to 8 digits, optionally starting with * or #.");
  else if (p.short_codes.some((x, j) => j < i && x.code === sc.code))
    out.push("This code is listed twice.");
  if (p.emergency.numbers.includes(sc.code))
    out.push("This code is also an emergency number.");
  if (!nameRe.test(sc.name)) out.push("Needs a name (1–64 characters).");
  const range = (lo: number, hi: number, what: string) => {
    if (param === "") return;
    const v = Number(param);
    if (!/^-?\d+$/.test(param) || v < lo || v > hi)
      out.push(`The ${what} must be ${lo}–${hi}.`);
  };
  switch (sc.action) {
    case "tone":
      range(100, 8000, "tone frequency");
      break;
    case "callback":
      range(5, 600, "callback delay");
      break;
    case "reject":
      range(1, 127, "Q.850 cause");
      break;
    case "alias": {
      const v = param.replace(/^\+/, "");
      if (!param || (!shortCodeRe.test(v) && digits(param) !== v))
        out.push("An alias needs the number to dial.");
      break;
    }
    default:
      if (param) out.push("This action takes no parameter.");
  }
  return out;
}

export function ShortCodesSection({
  p,
  set,
  actions,
}: Props & { actions: Record<string, string> }) {
  const keys = [
    ...actionOrder.filter((a) => a in actions),
    ...Object.keys(actions).filter((a) => !actionOrder.includes(a)),
  ];
  const upd = (i: number, fn: (s: ShortCode) => void) =>
    set((s) => fn(s.short_codes[i]));
  return (
    <Card>
      <CardHeader
        title="Short codes"
        description="Numbers the gateway answers itself, for testing handsets and the voice path. They never reach a carrier and work without any carrier, as long as the gateway is on."
        actions={
          <Button
            size="sm"
            onClick={() =>
              set(
                (s) =>
                  void s.short_codes.push({
                    code: "",
                    name: "",
                    enabled: true,
                    action: "echo",
                    param: "",
                  }),
              )
            }
          >
            <Plus className="size-3.5" /> Add short code
          </Button>
        }
      />
      {p.short_codes.length === 0 ? (
        <Empty icon={<Grid3x3 className="size-6" />} title="No short codes" />
      ) : (
        <Table>
          <thead>
            <tr>
              {/* Inputs are w-full: without a minimum the cells collapse in narrow layouts. */}
              <Th className="w-28 min-w-24">Code</Th>
              <Th className="min-w-44">Name</Th>
              <Th>Action</Th>
              <Th className="w-36 min-w-32">Parameter</Th>
              <Th>Enabled</Th>
              <Th className="w-12" />
            </tr>
          </thead>
          <tbody>
            {p.short_codes.map((sc, i) => {
              const problems = shortCodeProblems(sc, i, p);
              const param = actionParam[sc.action];
              return (
                <tr key={i} className="align-top">
                  <Td>
                    <Input
                      className="mono"
                      value={sc.code}
                      placeholder="*990"
                      aria-label="Code"
                      aria-invalid={problems.length > 0 || undefined}
                      onChange={(e) =>
                        upd(
                          i,
                          (x) =>
                            void (x.code = e.target.value.replace(
                              /[^0-9*#]/g,
                              "",
                            )),
                        )
                      }
                    />
                  </Td>
                  <Td>
                    <Input
                      value={sc.name}
                      aria-label="Name"
                      onChange={(e) =>
                        upd(i, (x) => void (x.name = e.target.value))
                      }
                    />
                    {problems.map((m) => (
                      <p key={m} className="mt-1 text-xs text-err">
                        {m}
                      </p>
                    ))}
                  </Td>
                  <Td className="min-w-64">
                    <Select
                      className="w-full"
                      value={sc.action}
                      aria-label="Action"
                      onChange={(e) => {
                        const a = e.target.value as ShortCode["action"];
                        upd(i, (x) => {
                          x.action = a;
                          if (!actionParam[a]) x.param = "";
                        });
                      }}
                    >
                      {keys.map((a) => (
                        <option key={a} value={a}>
                          {actionLabel[a] ?? a}
                        </option>
                      ))}
                    </Select>
                    <p className="mt-1 text-xs text-fg-subtle">
                      {actions[sc.action]}
                    </p>
                  </Td>
                  <Td>
                    {param ? (
                      <>
                        <Input
                          className="mono"
                          value={sc.param ?? ""}
                          placeholder={param.placeholder}
                          aria-label="Parameter"
                          onChange={(e) =>
                            upd(
                              i,
                              (x) => void (x.param = e.target.value.trim()),
                            )
                          }
                        />
                        <p className="mt-1 text-xs text-fg-subtle">
                          {param.hint}
                        </p>
                      </>
                    ) : (
                      <span className="flex h-8.5 items-center text-xs text-fg-subtle">
                        none
                      </span>
                    )}
                  </Td>
                  <Td>
                    <div className="flex h-8.5 items-center">
                      <Switch
                        checked={sc.enabled}
                        label={`Enable ${sc.code}`}
                        onCheckedChange={(v) =>
                          upd(i, (x) => void (x.enabled = v))
                        }
                      />
                    </div>
                  </Td>
                  <Td className="text-right">
                    <IconButton
                      label={`Delete short code ${sc.code}`}
                      danger
                      onClick={() =>
                        set((s) => void s.short_codes.splice(i, 1))
                      }
                    >
                      <Trash2 className="size-4" />
                    </IconButton>
                  </Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      )}
    </Card>
  );
}

/* ---------- Emergency ---------- */

const responseCodes: {
  code: PSTN["emergency"]["response_code"];
  label: string;
}[] = [
  { code: 380, label: "380 Alternative Service (recommended)" },
  { code: 403, label: "403 Forbidden" },
  { code: 404, label: "404 Not Found" },
  { code: 488, label: "488 Not Acceptable Here" },
  { code: 500, label: "500 Server Internal Error" },
  { code: 503, label: "503 Service Unavailable" },
];

/** EmergencyNotice says plainly that emergency calls never reach a carrier. */
export function EmergencyNotice({ p }: { p: PSTN }) {
  const test = p.short_codes.find((s) => s.action === "emergency_test");
  const nums = p.emergency.numbers;
  return (
    <Callout tone="warn" title="Emergency calls are not routed to the PSTN">
      EasyIMS does not support emergency calling. Calls to{" "}
      {nums.length ? (
        <span className="mono">{nums.join(", ")}</span>
      ) : (
        "the emergency numbers"
      )}{" "}
      and to <span className="mono">urn:service:sos</span> are refused by the
      S-CSCF with{" "}
      <span className="mono">
        {p.emergency.response_code} {p.emergency.response_reason}
      </span>{" "}
      and never reach a carrier.
      {test ? (
        <>
          {" "}
          <span className="mono">{test.code}</span> is a local test short code
          that stands in for 911 in emergency routing tests: the gateway answers
          it itself
          {test.enabled ? "" : " (it is disabled at the moment)"}.
        </>
      ) : (
        " There is no emergency routing test short code at the moment (999 by default)."
      )}
      <EmergencyAckStatus className="mt-2" />
    </Callout>
  );
}

export function EmergencySection({ p, set }: Props) {
  const em = p.emergency;
  const reasonBad =
    !nameRe.test(em.response_reason) || /["\\<>&$]/.test(em.response_reason);
  return (
    <>
      <EmergencyNotice p={p} />
      <Card>
        <CardHeader title="Emergency numbers and response" />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <div className="sm:col-span-2">
            <Field
              label="Emergency numbers"
              hint="Digits only. Routes can never cover them and DIDs and short codes can't reuse them."
            >
              <ListEditor
                values={em.numbers}
                onChange={(v) => set((s) => void (s.emergency.numbers = v))}
                placeholder="911"
                check={(v) =>
                  /^[0-9]{1,8}$/.test(v) ? undefined : `${v} must be 1–8 digits`
                }
              />
            </Field>
            {em.numbers.length === 0 && (
              <p className="mt-1.5 text-xs text-warn">
                With no emergency numbers, numbers such as 911 are treated like
                any other number.
              </p>
            )}
          </div>
          <Field
            label="SIP response"
            hint="380 (Alternative Service) tells the handset to try another domain, such as the circuit-switched network."
          >
            <Select
              value={em.response_code}
              onChange={(e) =>
                set(
                  (s) =>
                    void (s.emergency.response_code = Number(
                      e.target.value,
                    ) as PSTN["emergency"]["response_code"]),
                )
              }
            >
              {responseCodes.map((r) => (
                <option key={r.code} value={r.code}>
                  {r.label}
                </option>
              ))}
            </Select>
          </Field>
          <Field
            label="Reason phrase"
            error={
              reasonBad
                ? "1–64 characters without quotes, <, >, & or $"
                : undefined
            }
          >
            <Input
              value={em.response_reason}
              aria-invalid={reasonBad || undefined}
              onChange={(e) =>
                set((s) => void (s.emergency.response_reason = e.target.value))
              }
            />
          </Field>
        </div>
      </Card>
    </>
  );
}

/* ---------- Gateway ---------- */

/** ListenButton plays a few seconds of a ringback tone in the browser. */
function ListenButton({ id }: { id: string }) {
  const [state, setState] = useState<"idle" | "playing" | "error">("idle");
  const audio = useRef<HTMLAudioElement | null>(null);
  useEffect(() => {
    return () => audio.current?.pause();
  }, []);
  // A new choice stops the one playing.
  useEffect(() => {
    audio.current?.pause();
    setState("idle");
  }, [id]);
  const toggle = () => {
    if (state === "playing") {
      audio.current?.pause();
      setState("idle");
      return;
    }
    if (!/^[a-z]{2}$/.test(id)) {
      setState("error");
      return;
    }
    const a = new Audio(ringbackSampleURL(id));
    audio.current = a;
    a.onended = () => setState("idle");
    a.onerror = () => setState("error");
    // About two rings, then stop.
    const stop = window.setTimeout(() => {
      a.pause();
      setState("idle");
    }, 8000);
    a.addEventListener("pause", () => window.clearTimeout(stop), {
      once: true,
    });
    setState("playing");
    a.play().catch(() => setState("error"));
  };
  return (
    <Button
      type="button"
      variant="secondary"
      onClick={toggle}
      aria-label="Listen to the ringback tone"
      title={state === "error" ? "The tone could not be played" : undefined}
    >
      {state === "playing" ? (
        <Square className="h-4 w-4" />
      ) : (
        <Play className="h-4 w-4" />
      )}
      {state === "playing" ? "Stop" : state === "error" ? "Retry" : "Listen"}
    </Button>
  );
}

/**
 * GatewaySection edits the gateway itself. compact (the wizard) shows only
 * what a first setup needs: on/off, the IMS-side and media addresses and
 * transcoding.
 */
export function GatewaySection({
  p,
  set,
  compact,
  ringbackTones = [],
}: Props & { compact?: boolean; ringbackTones?: RingbackProfile[] }) {
  const media = p.media_ip ?? "";
  const ringback = p.ringback ?? "network";
  const e = {
    ip:
      !isIP(p.ip) || !isLoopback(p.ip)
        ? "Must be a loopback address such as 127.0.1.4"
        : undefined,
    port: p.port < 1 || p.port > 65535 ? "1–65535" : undefined,
    media:
      media && (!isIP(media) || isLoopback(media) || isUnspecified(media))
        ? "A real address, never loopback: handsets would get no audio"
        : undefined,
    rtp:
      p.rtp_port_min < 1024 ||
      p.rtp_port_max > 65535 ||
      p.rtp_port_min >= p.rtp_port_max
        ? "An increasing range within 1024–65535"
        : undefined,
    tone: !toneZoneRe.test(p.tone_zone)
      ? "A two-letter country code"
      : ringbackToneError(ringback, p.tone_zone, p.ringback_tone),
  };
  return (
    <>
      <Card>
        <CardHeader
          title="PSTN gateway"
          description="Run the PSTN gateway (Asterisk). It also answers the test short codes, so it is useful without carriers."
          actions={
            <Switch
              checked={p.enabled}
              label="Run the PSTN gateway"
              onCheckedChange={(v) => set((s) => void (s.enabled = v))}
            />
          }
        />
        {!p.enabled ? (
          <p className="px-4 py-4 text-[13px] text-fg-muted">
            The gateway is off: there is no PSTN breakout and the short codes
            don't answer.
          </p>
        ) : (
          <div className="grid gap-4 p-4 sm:grid-cols-2">
            <Field
              label="IMS-side address"
              error={e.ip}
              hint="Gateway SIP address towards the CSCFs: a loopback address beside them. The default is fine."
            >
              <Input
                className="mono"
                value={p.ip}
                aria-invalid={!!e.ip || undefined}
                onChange={(ev) =>
                  set((s) => void (s.ip = ev.target.value.trim()))
                }
              />
            </Field>
            <Field label="IMS-side port" error={e.port}>
              <Input
                type="number"
                value={p.port}
                aria-invalid={!!e.port || undefined}
                onChange={(ev) =>
                  set((s) => void (s.port = num(ev.target.value)))
                }
              />
            </Field>
            <Field
              label="Media address"
              error={e.media}
              hint="The address the gateway advertises for media towards the IMS; blank uses the media relay's address."
            >
              <Input
                className="mono"
                value={media}
                placeholder="media address"
                aria-invalid={!!e.media || undefined}
                onChange={(ev) =>
                  set((s) => void (s.media_ip = ev.target.value.trim()))
                }
              />
            </Field>
            {!compact && (
              <>
                <Field
                  label="RTP ports"
                  error={e.rtp}
                  hint="Gateway media ports; they must not overlap the media relay's (rtpengine) range."
                >
                  <div className="flex items-center gap-2">
                    <Input
                      type="number"
                      value={p.rtp_port_min}
                      aria-label="First RTP port"
                      aria-invalid={!!e.rtp || undefined}
                      onChange={(ev) =>
                        set((s) => void (s.rtp_port_min = num(ev.target.value)))
                      }
                    />
                    <span className="text-fg-subtle">–</span>
                    <Input
                      type="number"
                      value={p.rtp_port_max}
                      aria-label="Last RTP port"
                      aria-invalid={!!e.rtp || undefined}
                      onChange={(ev) =>
                        set((s) => void (s.rtp_port_max = num(ev.target.value)))
                      }
                    />
                  </div>
                </Field>
                <Field
                  label="Prompt language"
                  hint="The installer ships English prompts."
                >
                  <Select value={p.language} onChange={() => undefined}>
                    <option value="en">English</option>
                  </Select>
                </Field>
              </>
            )}
          </div>
        )}
      </Card>
      <Card>
        <CardHeader
          title="Ringback"
          description="The ringing tone a caller hears on calls between phones on this network."
        />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field
            label="Who plays it"
            hint="The network plays the tone set of the zone, or each phone plays its own tone."
          >
            <Select
              value={ringback}
              aria-label="Ringback on calls between phones"
              onChange={(ev) =>
                set(
                  (s) =>
                    void (s.ringback = ev.target.value as "network" | "phone"),
                )
              }
            >
              <option value="network">
                The network plays the country tone set
              </option>
              <option value="phone">Each phone plays its own tone</option>
            </Select>
          </Field>
          {ringback === "network" && (
            <Field
              label="Ringback tone"
              hint="The tone the network plays. It can differ from the gateway's tone zone; a change is only a new audio file, so nothing restarts."
            >
              <div className="flex items-center gap-2">
                <Select
                  value={p.ringback_tone ?? ""}
                  aria-label="Ringback tone"
                  onChange={(ev) =>
                    set(
                      (s) =>
                        void (s.ringback_tone = ev.target.value || undefined),
                    )
                  }
                >
                  <option value="">Same as the PSTN tone zone</option>
                  {ringbackTones.map((t) => (
                    <option key={t.id} value={t.id}>
                      {ringbackToneLabel(t)}
                    </option>
                  ))}
                </Select>
                <ListenButton
                  id={ringbackSampleId(p.ringback_tone, p.tone_zone)}
                />
              </div>
            </Field>
          )}
          <Field
            label="Tone zone"
            error={e.tone}
            hint="Country tone set for ringback and busy, as in Asterisk's indications.conf (us, uk, de…)."
          >
            <Input
              className="mono"
              value={p.tone_zone}
              list="pstn-tone-zones"
              maxLength={2}
              aria-invalid={!!e.tone || undefined}
              onChange={(ev) =>
                set(
                  (s) =>
                    void (s.tone_zone = ev.target.value.trim().toLowerCase()),
                )
              }
            />
            <datalist id="pstn-tone-zones">
              {toneZones.map((z) => (
                <option key={z} value={z} />
              ))}
            </datalist>
          </Field>
        </div>
        <div className="px-4 pb-4">
          <Callout title="Why the network plays it">
            A phone picks its ringing tone from the country of the network it is
            on. The test network code (MCC/MNC 001/01) belongs to no country, so
            phones fall back to the European 425 Hz tone. With the network
            playing it, callers hear this tone set (the US one is 440+480 Hz, 2
            s on and 4 s off). It is played when the called phone starts
            ringing, for calls that set up the media first (with preconditions);
            a phone that rings without that keeps its own tone. Calls to the
            PSTN use the carrier's ringback, and the voicemail plays its own.
          </Callout>
        </div>
      </Card>
      {p.enabled && (
        <Card>
          <CardHeader title="Calls" />
          <div className="space-y-3 p-4">
            <SwitchRow
              checked={p.transcoding}
              onChange={(v) => set((s) => void (s.transcoding = v))}
              title="AMR transcoding"
              hint="Transcode AMR and AMR-WB from handsets to and from G.711/G.722 towards carriers. Without it, calls only work when handset and carrier share a codec."
            />
            {p.transcoding && (
              <Callout tone="warn" title="AMR is patent-encumbered">
                AMR and AMR-WB are covered by patents. Check licensing before
                commercial use.
              </Callout>
            )}
            {!compact && (
              <SwitchRow
                checked={p.cdr}
                onChange={(v) => set((s) => void (s.cdr = v))}
                title="Call detail records"
                hint={
                  <>
                    Write one CSV record per call to{" "}
                    <span className="mono">/var/log/asterisk/cdr-csv</span>.
                  </>
                }
              />
            )}
          </div>
        </Card>
      )}
    </>
  );
}
