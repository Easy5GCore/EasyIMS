import { useMemo, useRef, useState, type ReactNode } from "react";
import {
  ChevronLeft,
  ChevronRight,
  ClipboardCheck,
  Globe,
  LogOut,
  Phone,
  Play,
  Plus,
  Route as RouteIcon,
  Save,
  Server,
  Settings2,
  Siren,
} from "lucide-react";
import { cn } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dot,
  Table,
  Td,
  Th,
} from "@/components/ui";
import {
  fmtNumber,
  NANP,
  problemArea,
  Problems,
  TestNumber,
  type Area,
  type PSTN,
  type PSTNState,
  type SetPSTN,
} from "@/components/pstn/common";
import {
  CarrierAuthField,
  CarrierBindingFields,
  CarrierCallFields,
  CarrierIdentityFields,
  CarrierServerFields,
  newCarrier,
  useCarrierEditor,
} from "@/components/pstn/carrier";
import { DIDTable } from "@/components/pstn/dids";
import {
  actionLabel,
  EmergencyNotice,
  GatewaySection,
  internationalRoute,
  nationalRoute,
  NumberingCard,
  RoutesSection,
  routeSummary,
} from "@/components/pstn/sections";

// The PSTN Breakout setup wizard: the same settings as the page's
// sections, one step at a time with plain-language guidance. It edits the
// page's working copy; nothing is saved until the review step.

const steps = [
  { key: "gateway", title: "Gateway", icon: Settings2 },
  { key: "carrier", title: "Carrier", icon: Server },
  { key: "numbering", title: "Numbering", icon: Globe },
  { key: "routes", title: "Routes", icon: RouteIcon },
  { key: "numbers", title: "Phone numbers", icon: Phone },
  { key: "services", title: "Short codes and emergency", icon: Siren },
  { key: "review", title: "Review and save", icon: ClipboardCheck },
] as const;
type Step = (typeof steps)[number]["key"];

const areaStep: Record<Area, Step> = {
  gateway: "gateway",
  carriers: "carrier",
  numbering: "numbering",
  routes: "routes",
  rules: "routes",
  pbx: "carrier",
  dids: "numbers",
  "short-codes": "services",
  emergency: "services",
};

function Intro({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="rounded-lg border border-line bg-surface px-4 py-3.5">
      <h2 className="text-[15px] font-semibold text-fg">{title}</h2>
      <div className="mt-1 space-y-1.5 text-[13px] text-fg-muted">
        {children}
      </div>
    </div>
  );
}

export function SetupWizard({
  p,
  set,
  state,
  dirty,
  saving,
  onSave,
  onReview,
  onExit,
}: {
  p: PSTN;
  set: SetPSTN;
  state: PSTNState;
  dirty: boolean;
  saving: boolean;
  /** onSave saves the working copy; false when saving failed. */
  onSave: () => Promise<boolean>;
  /** onReview opens the page's deployment review. */
  onReview: () => void;
  onExit: () => void;
}) {
  const [step, setStep] = useState<Step>("gateway");
  // The wizard edits the first carrier, or adds one when there is none.
  const [carrierIdx, setCarrierIdx] = useState<number | null>(
    p.carriers.length ? 0 : null,
  );
  const ed = useCarrierEditor(
    p.carriers[0] ?? newCarrier(state.addresses),
    p.carriers.filter((_, i) => i !== carrierIdx).map((c) => c.id),
    carrierIdx === null,
  );
  const [leaving, setLeaving] = useState(false);
  const committed = useRef<string>(undefined);

  const byStep = useMemo(() => {
    const m: Partial<Record<Step, string[]>> = {};
    for (const x of state.problems) {
      const s = areaStep[problemArea(x)];
      (m[s] ??= []).push(x);
    }
    return m;
  }, [state.problems]);

  /** commitCarrier puts the step's carrier into the working copy; false keeps the user on the step. */
  const commitCarrier = (): boolean => {
    if (!ed.touched || committed.current === JSON.stringify(ed.c)) return true;
    const c = ed.finish();
    if (!c) return false;
    committed.current = JSON.stringify(ed.c);
    const at =
      carrierIdx !== null && carrierIdx < p.carriers.length
        ? carrierIdx
        : p.carriers.length;
    set((s) => void s.carriers.splice(at, 1, c));
    setCarrierIdx(at);
    return true;
  };
  const go = (next: Step) => {
    if (step === "carrier" && next !== "carrier" && !commitCarrier()) return;
    setStep(next);
    document.getElementById("main")?.scrollTo({ top: 0 });
  };
  const exit = () => {
    if (step === "carrier" && !commitCarrier()) {
      setLeaving(true);
      return;
    }
    onExit();
  };

  const idx = steps.findIndex((s) => s.key === step);
  const carrier = carrierIdx !== null ? p.carriers[carrierIdx] : undefined;

  return (
    <div className="grid gap-5 lg:grid-cols-[220px_1fr]">
      <nav className="space-y-0.5" aria-label="Setup wizard steps">
        <p className="label-caps px-3 pb-1.5">Setup wizard</p>
        {steps.map((s, i) => {
          const Icon = s.icon;
          return (
            <button
              key={s.key}
              type="button"
              onClick={() => go(s.key)}
              className={cn(
                "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-[13px] transition-colors",
                step === s.key
                  ? "bg-surface-3 font-medium text-fg"
                  : "text-fg-muted hover:bg-surface-2 hover:text-fg",
              )}
            >
              <span
                className={cn(
                  "grid size-5 shrink-0 place-items-center rounded-full border text-[11px]",
                  step === s.key
                    ? "border-accent text-accent"
                    : "border-line-strong",
                )}
              >
                {i + 1}
              </span>
              <Icon className="size-3.5 shrink-0" />
              <span className="flex-1">{s.title}</span>
              {byStep[s.key] && <Dot tone="warn" />}
            </button>
          );
        })}
        <div className="pt-3">
          <Button variant="ghost" size="sm" onClick={exit}>
            <LogOut className="size-3.5" /> Exit wizard
          </Button>
        </div>
      </nav>

      <div className="min-w-0 space-y-4">
        <Problems problems={byStep[step] ?? []} dirty={dirty} />

        {step === "gateway" && (
          <>
            <Intro title="The PSTN gateway">
              <p>
                The gateway connects the IMS to the telephone network (the
                PSTN) through SIP trunks from carriers. It also answers the
                test short codes, so it is worth turning on even before you
                have a carrier.
              </p>
              <p>
                The defaults suit most installations: the IMS-side address is
                a loopback address beside the CSCFs, and a blank media address
                uses the media relay's.
              </p>
            </Intro>
            <GatewaySection p={p} set={set} compact />
          </>
        )}

        {step === "carrier" && (
          <>
            <Intro title="Your carrier">
              <p>
                A carrier (SIP trunk provider) carries your calls to and from
                the telephone network. Its welcome email or portal lists what
                goes here: the servers to use and, for registration accounts,
                a username and password.
              </p>
              {p.carriers.length > 1 && (
                <p>
                  The wizard edits the first carrier, {p.carriers[0].name}. Add
                  or change the others under Carriers.
                </p>
              )}
            </Intro>
            {ed.showErrors && Object.keys(ed.errors).length > 0 && (
              <Callout tone="err">Fix the marked fields to continue.</Callout>
            )}
            <Card>
              <CardHeader title="Account" />
              <div className="space-y-4 p-4">
                <CarrierAuthField ed={ed} explain />
                <CarrierIdentityFields ed={ed} idLocked={carrierIdx !== null} />
              </div>
            </Card>
            <Card>
              <CardHeader
                title={
                  ed.c.auth === "registration"
                    ? "Carrier servers and sign-in"
                    : "Carrier servers and source addresses"
                }
                description={
                  ed.c.auth === "registration"
                    ? "The registrar, username and password from your carrier."
                    : "The addresses your carrier's calls come from. Calls from anywhere else are refused."
                }
              />
              <div className="p-4">
                <CarrierServerFields ed={ed} />
              </div>
            </Card>
            <Card>
              <CardHeader
                title="This side of the trunk"
                description="Which of this host's addresses talks to the carrier."
              />
              <div className="p-4">
                <CarrierBindingFields ed={ed} addresses={state.addresses} />
              </div>
            </Card>
            <Card>
              <CardHeader
                title="Calls and media"
                description="The defaults work with most carriers."
              />
              <div className="p-4">
                <CarrierCallFields ed={ed} numbering={p.numbering} />
              </div>
            </Card>
          </>
        )}

        {step === "numbering" && (
          <>
            <Intro title="How numbers are read">
              <p>
                Subscribers dial numbers the way they are used to: 512 555
                0100, 1 512 555 0100, +1 512 555 0100, or 011 44 7700 900123
                for abroad. Before routing, the gateway rewrites every number
                into one international form without +, such as 15125550100.
                Calls from carriers are rewritten the same way.
              </p>
              <p>
                MSISDNs, DIDs and routes all use that form, so the plan must
                match your country. It is prefilled for the USA and the rest of
                the North American Numbering Plan.
              </p>
            </Intro>
            <NumberingCard
              p={p}
              set={set}
              actions={
                <Button
                  size="sm"
                  variant="outline"
                  disabled={JSON.stringify(p.numbering) === JSON.stringify(NANP)}
                  onClick={() => set((s) => void (s.numbering = { ...NANP }))}
                >
                  Use USA (NANP)
                </Button>
              }
            />
          </>
        )}

        {step === "routes" && (
          <>
            <Intro title="Which numbers go to the carrier">
              <p>
                A route sends dialled numbers that match it to carriers, tried
                in order. Numbers inside the IMS never need a route.
              </p>
              <p>
                There is deliberately no catch-all: a number no route matches
                is refused. Toll fraud, someone using your trunk to call
                expensive international or premium numbers, is the usual way a
                SIP trunk runs up a bill, so add only the destinations you
                need.
              </p>
            </Intro>
            <SuggestedRoutes p={p} set={set} carrier={carrier?.id} />
            <RoutesSection p={p} set={set} />
          </>
        )}

        {step === "numbers" && (
          <>
            <Intro title="Phone numbers">
              <p>
                The phone numbers (DIDs) your carrier routes to you. Map each
                to the subscriber whose phone should ring, picked from the HSS.
                Mark one per subscriber as its caller ID for outgoing calls.
              </p>
              <p>
                You can skip this step: a subscriber without a DID is reached
                on its MSISDN, and that is also its caller ID.
              </p>
            </Intro>
            <DIDTable p={p} set={set} />
          </>
        )}

        {step === "services" && (
          <>
            <Intro title="Short codes and emergency calls">
              <p>
                The gateway answers these short codes itself. They help test a
                handset and the voice path, never reach a carrier and work even
                without one. Change them later under Short codes.
              </p>
            </Intro>
            <Card>
              <CardHeader title="Short codes" />
              <Table>
                <thead>
                  <tr>
                    <Th>Code</Th>
                    <Th>Name</Th>
                    <Th>What it does</Th>
                    <Th>State</Th>
                  </tr>
                </thead>
                <tbody>
                  {p.short_codes.map((sc, i) => (
                    <tr key={i}>
                      <Td className="mono">{sc.code}</Td>
                      <Td>{sc.name || actionLabel[sc.action]}</Td>
                      <Td className="text-[12.5px] text-fg-muted">
                        {state.actions[sc.action] ?? sc.action}
                      </Td>
                      <Td>
                        {sc.enabled ? (
                          <Badge tone="ok">on</Badge>
                        ) : (
                          <Badge>off</Badge>
                        )}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            </Card>
            <EmergencyNotice p={p} />
          </>
        )}

        {step === "review" && (
          <ReviewSummary
            p={p}
            problems={state.problems}
            dirty={dirty}
            saving={saving}
            onEdit={go}
            onBack={() => go(steps[idx - 1].key)}
            onSave={onSave}
            onReview={onReview}
          />
        )}

        {step !== "review" && (
          <div className="flex items-center justify-between pt-1">
            <Button
              variant="ghost"
              disabled={idx === 0}
              onClick={() => go(steps[idx - 1].key)}
            >
              <ChevronLeft className="size-4" /> Back
            </Button>
            <div className="flex items-center gap-3">
              {step === "carrier" && (
                <span className="text-xs text-fg-subtle">
                  The carrier is added to your settings when you continue.
                </span>
              )}
              <Button variant="primary" onClick={() => go(steps[idx + 1].key)}>
                {step === "services" ? "Review" : "Next"}{" "}
                <ChevronRight className="size-4" />
              </Button>
            </div>
          </div>
        )}
      </div>

      <Confirm
        open={leaving}
        onOpenChange={setLeaving}
        title="Leave the wizard?"
        confirmLabel="Leave"
        danger
        onConfirm={() => {
          setLeaving(false);
          onExit();
        }}
      >
        The carrier isn't complete, so it is not added (or its changes are not
        kept). Everything else you changed stays on the page, unsaved.
      </Confirm>
    </div>
  );
}

function SuggestedRoutes({
  p,
  set,
  carrier,
}: {
  p: PSTN;
  set: SetPSTN;
  carrier?: string;
}) {
  const nat = nationalRoute(p, carrier);
  const intl = internationalRoute(p, carrier);
  const has = (r: { prefix?: string; min_len: number; max_len: number }) =>
    p.routes.some(
      (x) =>
        (x.prefix ?? "") === (r.prefix ?? "") &&
        x.min_len === r.min_len &&
        x.max_len === r.max_len,
    );
  const nanp = p.numbering.country_code === "1";
  const rows = [
    {
      route: nat,
      title: nanp ? "NANP: USA, Canada and the Caribbean" : "National numbers",
      text: nanp
        ? "Prefix 1, 11 digits. Note that some Caribbean NANP destinations are charged as international calls."
        : `Prefix ${nat.prefix}, ${nat.min_len} digits.`,
      recommended: true,
    },
    {
      route: intl,
      title: "International",
      text: "Any other number of 7–15 digits. Add it only if your carrier plan includes international calls: they are the main target of toll fraud.",
      recommended: false,
    },
  ];
  return (
    <Card>
      <CardHeader
        title="Suggested routes"
        description={
          carrier
            ? `Each sends its numbers to ${p.carriers.find((c) => c.id === carrier)?.name || carrier}.`
            : "Add a carrier first (step 2)."
        }
      />
      <div className="divide-y divide-line">
        {rows.map(({ route, title, text, recommended }) => {
          const added = has(route);
          return (
            <div
              key={route.name}
              className="flex flex-wrap items-center gap-3 px-4 py-3"
            >
              <div className="min-w-0 flex-1">
                <p className="flex items-center gap-2 text-[13px] font-medium">
                  {title}
                  {recommended && <Badge tone="accent">recommended</Badge>}
                </p>
                <p className="text-xs text-fg-muted">{text}</p>
                <p className="mt-0.5 text-xs text-fg-subtle">
                  {routeSummary(route)}
                </p>
              </div>
              {added ? (
                <Badge tone="ok">added</Badge>
              ) : (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!carrier}
                  onClick={() =>
                    set((s) => void s.routes.push(structuredClone(route)))
                  }
                >
                  <Plus className="size-3.5" /> Add
                </Button>
              )}
            </div>
          );
        })}
      </div>
    </Card>
  );
}

function ReviewSummary({
  p,
  problems,
  dirty,
  saving,
  onEdit,
  onBack,
  onSave,
  onReview,
}: {
  p: PSTN;
  problems: string[];
  dirty: boolean;
  saving: boolean;
  onEdit: (s: Step) => void;
  onBack: () => void;
  onSave: () => Promise<boolean>;
  onReview: () => void;
}) {
  const n = p.numbering;
  const unassigned = p.dids.filter((d) => !d.msisdn).length;
  const cli = p.dids.filter((d) => d.outbound_cli).length;
  const rows: { step: Step; label: string; value: ReactNode }[] = [
    {
      step: "gateway",
      label: "Gateway",
      value: p.enabled ? (
        <>
          On, IMS side <span className="mono">{p.ip}:{p.port}</span>, media{" "}
          {p.media_ip ? (
            <span className="mono">{p.media_ip}</span>
          ) : (
            "the media relay's address"
          )}
          , AMR transcoding {p.transcoding ? "on" : "off"}
        </>
      ) : (
        "Off: no PSTN breakout and no short codes"
      ),
    },
    {
      step: "carrier",
      label: "Carriers",
      value: p.carriers.length ? (
        <ul className="space-y-0.5">
          {p.carriers.map((c) => (
            <li key={c.id}>
              {c.name} <span className="mono text-fg-subtle">({c.id})</span>,{" "}
              {c.auth === "registration"
                ? `registers as ${c.username || "?"}`
                : "IP authentication"}
              , <span className="mono">{c.hosts.join(", ") || "no hosts"}</span>
              {!c.enabled && " (disabled)"}
            </li>
          ))}
        </ul>
      ) : (
        "None: only the short codes answer"
      ),
    },
    {
      step: "numbering",
      label: "Numbering",
      value: (
        <>
          Country code <span className="mono">+{n.country_code}</span>,{" "}
          {n.national_length}-digit national numbers, trunk prefix{" "}
          <span className="mono">{n.trunk_prefix || "none"}</span>,
          international prefix <span className="mono">{n.intl_prefix}</span>
        </>
      ),
    },
    {
      step: "routes",
      label: "Routes",
      value: p.routes.length ? (
        <ul className="space-y-0.5">
          {p.routes.map((r, i) => (
            <li key={i}>
              <span className="font-medium">{r.name}</span>:{" "}
              {routeSummary(r)} Carriers: {r.carriers.join(" → ") || "none"}
            </li>
          ))}
        </ul>
      ) : (
        "None: every number outside the IMS is refused"
      ),
    },
    {
      step: "numbers",
      label: "Phone numbers",
      value: p.dids.length ? (
        <>
          {p.dids.length} DID{p.dids.length === 1 ? "" : "s"}
          {p.dids.length <= 3 &&
            ` (${p.dids.map((d) => fmtNumber(n, d.number)).join(", ")})`}
          , {cli} used as caller ID
          {unassigned > 0 && (
            <span className="text-warn">
              , {unassigned} without a subscriber
            </span>
          )}
        </>
      ) : (
        "None: subscribers are reached on their MSISDNs"
      ),
    },
    {
      step: "services",
      label: "Short codes and emergency",
      value: (
        <>
          {p.short_codes.filter((s) => s.enabled).length} of{" "}
          {p.short_codes.length} short codes on; emergency numbers{" "}
          <span className="mono">
            {p.emergency.numbers.join(", ") || "none"}
          </span>{" "}
          refused with {p.emergency.response_code}
        </>
      ),
    },
  ];
  const saveAnd = async (review: boolean) => {
    const ok = await onSave();
    if (ok && review) onReview();
  };
  return (
    <>
      <Intro title="Review and save">
        <p>
          This is what will be saved to the IMS site draft. Saving changes
          nothing live: the next screen shows the configuration files and
          deploys them.
        </p>
      </Intro>
      <Card>
        <CardHeader
          title="Your PSTN breakout"
          actions={
            dirty ? (
              <Badge tone="warn">
                <Dot tone="warn" /> not saved yet
              </Badge>
            ) : (
              <Badge tone="ok">saved</Badge>
            )
          }
        />
        <dl className="divide-y divide-line">
          {rows.map((r) => (
            <div
              key={r.step}
              className="grid gap-1 px-4 py-2.5 text-[13px] sm:grid-cols-[180px_1fr_auto] sm:gap-4"
            >
              <dt className="text-fg-muted">{r.label}</dt>
              <dd className="min-w-0">{r.value}</dd>
              <dd>
                <Button size="sm" variant="ghost" onClick={() => onEdit(r.step)}>
                  Edit
                </Button>
              </dd>
            </div>
          ))}
        </dl>
      </Card>
      {problems.length > 0 && (
        <Callout tone="warn" title="The saved settings have problems">
          <ul className="list-disc space-y-0.5 pl-5">
            {problems.map((x) => (
              <li key={x}>
                <button
                  type="button"
                  className="text-left hover:underline"
                  onClick={() => onEdit(areaStep[problemArea(x)])}
                >
                  {x}
                </button>
              </li>
            ))}
          </ul>
          {dirty && (
            <p className="mt-1.5 text-xs text-fg-muted">
              Save to check your changes.
            </p>
          )}
        </Callout>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <Button variant="ghost" onClick={onBack}>
          <ChevronLeft className="size-4" /> Back
        </Button>
        <div className="flex flex-wrap items-center gap-2">
          {dirty && (
            <Button
              variant="outline"
              loading={saving}
              onClick={() => void saveAnd(false)}
            >
              <Save className="size-4" /> Save
            </Button>
          )}
          <Button
            variant="primary"
            loading={saving}
            onClick={() => void saveAnd(true)}
          >
            <Play className="size-4" />{" "}
            {dirty ? "Save and review deployment" : "Review deployment"}
          </Button>
        </div>
      </div>
      <TestNumber dirty={dirty} />
    </>
  );
}
