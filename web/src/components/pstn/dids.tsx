import { useEffect, useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Popover as RPopover } from "radix-ui";
import {
  ChevronsUpDown,
  ExternalLink,
  Hash,
  ListPlus,
  Phone,
  Plus,
  Search,
  Trash2,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { subscriberSearchTerm } from "@/lib/testphone";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Dialog,
  Empty,
  Field,
  Input,
  Segmented,
  Spinner,
  Switch,
  Table,
  Td,
  Textarea,
  Th,
  Tip,
} from "@/components/ui";
import {
  digits,
  fmtNumber,
  IconButton,
  normalise,
  type DID,
  type Numbering,
  type PSTN,
  type SetPSTN,
} from "@/components/pstn/common";

// DID ↔ subscriber mapping: inbound numbers from carriers, each mapped to
// a subscriber's MSISDN picked from the HSS.

type Subscriber = Schemas["Subscriber"];
type SubscriberRef = { sub: Subscriber; extra: boolean };

/**
 * useSubscriberIndex loads every subscriber (in pages of 500, up to 10 000)
 * and indexes them by MSISDN, so DIDs pointing at no subscriber can be
 * flagged. complete is false when there were more subscribers than that.
 */
export function useSubscriberIndex() {
  const can = useCan();
  const enabled = can("subscribers.read");
  const q = useQuery({
    queryKey: ["subscribers", "msisdn-index"],
    enabled,
    staleTime: 30_000,
    queryFn: async () => {
      const items: Subscriber[] = [];
      let total = 0;
      for (let offset = 0; offset < 10_000; ) {
        const page = await unwrap(
          api.GET("/subscribers", {
            params: { query: { limit: 500, offset } },
          }),
        );
        items.push(...page.items);
        total = page.total;
        offset += page.items.length;
        if (!page.items.length || offset >= total) break;
      }
      return { items, complete: items.length >= total };
    },
  });
  const index = useMemo(() => {
    const m = new Map<string, SubscriberRef>();
    for (const s of q.data?.items ?? []) {
      if (s.msisdn) m.set(s.msisdn, { sub: s, extra: false });
      for (const x of s.extra_msisdns ?? [])
        if (!m.has(x)) m.set(x, { sub: s, extra: true });
    }
    return m;
  }, [q.data]);
  return {
    enabled,
    index,
    /** ready is true when a missing MSISDN really means "no subscriber". */
    ready: !!q.data?.complete,
    error: q.error,
  };
}

const pickerTrigger =
  "flex h-8.5 w-full min-w-0 items-center gap-2 rounded-md border border-line bg-surface px-3 text-left text-sm text-fg shadow-xs transition-colors hover:bg-surface-2 focus:border-accent focus:outline-none focus:ring-2 focus:ring-accent/30 disabled:cursor-not-allowed disabled:opacity-60 aria-[invalid=true]:border-err";

/**
 * SubscriberPicker picks a subscriber's MSISDN from the HSS (GET /subscribers
 * with a search by MSISDN, IMSI, ICCID or a pasted IMPU). Without
 * subscribers.read it falls back to typing the MSISDN. showRegistered adds
 * whether each subscriber is IMS-registered now (the Test phone's calls).
 */
export function SubscriberPicker({
  value,
  onChange,
  index,
  invalid,
  showRegistered,
}: {
  value: string;
  onChange: (msisdn: string) => void;
  index?: Map<string, SubscriberRef>;
  invalid?: boolean;
  showRegistered?: boolean;
}) {
  const can = useCan();
  const canRead = can("subscribers.read");
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  // Search once typing pauses; a request for an older search is cancelled
  // (its query loses its observer and the signal aborts it), and the last
  // results stay up meanwhile.
  const [search, setSearch] = useState("");
  useEffect(() => {
    const t = setTimeout(() => setSearch(q), 250);
    return () => clearTimeout(t);
  }, [q]);
  const res = useQuery({
    queryKey: ["subscribers", "pick", search],
    queryFn: ({ signal }) =>
      unwrap(
        api.GET("/subscribers", {
          params: { query: { q: subscriberSearchTerm(search), limit: 25 } },
          signal,
        }),
      ),
    enabled: open && canRead,
    placeholderData: keepPreviousData,
  });
  if (!canRead) {
    return (
      <Input
        className="mono"
        value={value}
        placeholder="Subscriber MSISDN"
        aria-label="Subscriber MSISDN"
        aria-invalid={invalid || undefined}
        onChange={(e) => onChange(digits(e.target.value))}
      />
    );
  }
  const sel = value ? index?.get(value) : undefined;
  const choices = (res.data?.items ?? []).flatMap((s) =>
    [s.msisdn, ...(s.extra_msisdns ?? [])]
      .filter(Boolean)
      .map((m, k) => ({ sub: s, msisdn: m, extra: k > 0 })),
  );
  return (
    <RPopover.Root open={open} onOpenChange={setOpen}>
      <RPopover.Trigger asChild>
        <button
          type="button"
          className={pickerTrigger}
          aria-invalid={invalid || undefined}
          aria-label="Pick a subscriber"
        >
          {value ? (
            <>
              <span className="mono text-[13px]">{value}</span>
              {sel && (
                <span className="mono truncate text-[11.5px] text-fg-subtle">
                  {sel.sub.imsi}
                </span>
              )}
            </>
          ) : (
            <span className="text-fg-subtle">Pick a subscriber…</span>
          )}
          <ChevronsUpDown className="ml-auto size-3.5 shrink-0 text-fg-subtle" />
        </button>
      </RPopover.Trigger>
      <RPopover.Portal>
        <RPopover.Content
          align="start"
          sideOffset={4}
          className="z-50 w-80 rounded-lg border border-line bg-surface p-2 text-sm shadow-lg"
        >
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-fg-subtle" />
            <Input
              autoFocus
              className="pl-8"
              placeholder="Search MSISDN, IMSI or IMPU"
              value={q}
              onChange={(e) => setQ(e.target.value)}
            />
          </div>
          <div className="mt-2 max-h-64 overflow-y-auto">
            {res.isPending ? (
              <div className="flex justify-center py-4">
                <Spinner />
              </div>
            ) : choices.length === 0 ? (
              <p className="px-2 py-3 text-[12.5px] text-fg-muted">
                {search
                  ? "No subscriber matches."
                  : "No subscribers in the HSS."}
              </p>
            ) : (
              choices.map((c) => (
                <button
                  key={c.sub.imsi + c.msisdn}
                  type="button"
                  onClick={() => {
                    onChange(c.msisdn);
                    setOpen(false);
                  }}
                  className={cn(
                    "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-surface-3",
                    c.msisdn === value && "bg-surface-2",
                  )}
                >
                  <span className="mono text-[13px]">{c.msisdn}</span>
                  {c.extra && <Badge>extra</Badge>}
                  {showRegistered &&
                    (c.sub.registered ? <Badge tone="ok">registered</Badge> : <Badge>not registered</Badge>)}
                  <span className="mono ml-auto truncate text-[11.5px] text-fg-subtle">
                    {c.sub.imsi}
                  </span>
                </button>
              ))
            )}
            {(res.data?.total ?? 0) > (res.data?.items.length ?? 0) && (
              <p className="px-2 pt-1 text-[11.5px] text-fg-subtle">
                Showing the first {res.data?.items.length}; search to narrow.
              </p>
            )}
          </div>
          {value && (
            <div className="mt-1 border-t border-line pt-1">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => {
                  onChange("");
                  setOpen(false);
                }}
              >
                Clear
              </Button>
            </div>
          )}
        </RPopover.Content>
      </RPopover.Portal>
    </RPopover.Root>
  );
}

/** DIDInput shows the number formatted, and takes any dialled form while editing. */
function DIDInput({
  value,
  onChange,
  numbering,
  invalid,
}: {
  value: string;
  onChange: (v: string) => void;
  numbering: Numbering;
  invalid?: boolean;
}) {
  // text is what is being typed (null when not editing); edited says
  // whether to normalise it on blur, so an untouched DID is never rewritten.
  const [text, setText] = useState<string | null>(null);
  const [edited, setEdited] = useState(false);
  return (
    <Input
      className="mono"
      value={text ?? fmtNumber(numbering, value)}
      placeholder="+1 512-555-0100"
      aria-label="DID"
      aria-invalid={invalid || undefined}
      onFocus={() => {
        setText(value);
        setEdited(false);
      }}
      onChange={(e) => {
        setText(e.target.value);
        setEdited(true);
        onChange(digits(e.target.value));
      }}
      onBlur={() => {
        if (text !== null && edited)
          onChange(digits(normalise(numbering, text)));
        setText(null);
      }}
    />
  );
}

function didProblems(d: DID, i: number, p: PSTN) {
  const out: string[] = [];
  if (d.number.length < 4 || d.number.length > 15)
    out.push("The DID must be 4–15 digits.");
  else if (p.dids.some((x, j) => j < i && x.number === d.number))
    out.push("This DID is listed twice.");
  if (
    p.emergency.numbers.includes(d.number) ||
    p.short_codes.some((s) => s.code === d.number)
  )
    out.push("This DID is also an emergency number or short code.");
  return out;
}

/** DIDTable edits the DIDs and the subscriber each one rings. */
export function DIDTable({
  p,
  set,
  readOnly,
}: {
  p: PSTN;
  set: SetPSTN;
  readOnly?: boolean;
}) {
  const subs = useSubscriberIndex();
  const [bulk, setBulk] = useState(false);
  const updD = (i: number, fn: (d: DID) => void) => set((s) => fn(s.dids[i]));
  const unassigned = p.dids.filter((d) => !d.msisdn).length;

  return (
    <Card>
      <CardHeader
        title="Phone numbers (DIDs)"
        description="The numbers your carrier routes to you, each mapped to the subscriber it rings. A subscriber without a DID here is reached on their MSISDN itself."
        actions={
          !readOnly && (
            <>
              <Button size="sm" variant="outline" onClick={() => setBulk(true)}>
                <ListPlus className="size-3.5" /> Add several
              </Button>
              <Button
                size="sm"
                onClick={() =>
                  set(
                    (s) =>
                      void s.dids.push({
                        number: "",
                        msisdn: "",
                        outbound_cli: false,
                        note: "",
                      }),
                  )
                }
              >
                <Plus className="size-3.5" /> Add DID
              </Button>
            </>
          )
        }
      />
      {p.dids.length === 0 ? (
        <Empty icon={<Hash className="size-6" />} title="No DIDs">
          Calls from carriers reach the subscriber whose MSISDN is the dialled
          number. Add DIDs when the carrier's numbers differ from MSISDNs, or to
          choose a subscriber's caller ID.
        </Empty>
      ) : (
        <>
          {unassigned > 0 && (
            <p className="border-b border-line bg-warn-soft px-4 py-2 text-[12.5px]">
              {unassigned === 1
                ? "1 DID has no subscriber yet."
                : `${unassigned} DIDs have no subscriber yet.`}{" "}
              Pick one for each.
            </p>
          )}
          <Table>
            <thead>
              <tr>
                {/* Inputs are w-full: without a minimum the cells collapse in narrow layouts. */}
                <Th className="w-52 min-w-44">DID</Th>
                <Th className="min-w-64">Subscriber</Th>
                <Th>
                  <Tip content="The number carriers show when this subscriber calls out. One DID per subscriber; without one, the MSISDN is sent.">
                    <span className="cursor-help underline decoration-dotted underline-offset-2">
                      Caller ID
                    </span>
                  </Tip>
                </Th>
                <Th className="min-w-40">Note</Th>
                <Th className="w-12" />
              </tr>
            </thead>
            <tbody>
              {p.dids.map((d, i) => {
                const problems = didProblems(d, i, p);
                const ref = d.msisdn ? subs.index.get(d.msisdn) : undefined;
                const orphan = !!d.msisdn && subs.ready && !ref;
                return (
                  <tr key={i} className="align-top">
                    <Td>
                      <DIDInput
                        value={d.number}
                        numbering={p.numbering}
                        invalid={problems.length > 0}
                        onChange={(v) => updD(i, (x) => void (x.number = v))}
                      />
                      {problems.map((m) => (
                        <p key={m} className="mt-1 text-xs text-err">
                          {m}
                        </p>
                      ))}
                    </Td>
                    <Td>
                      <div className="flex items-center gap-1">
                        <div className="min-w-0 flex-1">
                          <SubscriberPicker
                            value={d.msisdn}
                            index={subs.index}
                            invalid={!d.msisdn || orphan}
                            onChange={(m) =>
                              set((s) => {
                                s.dids[i].msisdn = m;
                                // Keep one caller-ID DID per subscriber.
                                if (s.dids[i].outbound_cli)
                                  s.dids.forEach((x, j) => {
                                    if (j !== i && x.msisdn === m)
                                      x.outbound_cli = false;
                                  });
                              })
                            }
                          />
                        </div>
                        {ref && (
                          <Link
                            to="/subscribers/$imsi"
                            params={{ imsi: ref.sub.imsi }}
                            title={`Open subscriber ${ref.sub.imsi}`}
                            className="inline-flex size-7 shrink-0 items-center justify-center rounded-md text-fg-muted hover:bg-surface-3 hover:text-fg"
                          >
                            <ExternalLink className="size-3.5" />
                          </Link>
                        )}
                      </div>
                      {orphan && (
                        <p className="mt-1 text-xs text-warn">
                          No subscriber has this MSISDN any more.
                        </p>
                      )}
                      {ref?.extra && (
                        <p className="mt-1 text-xs text-fg-subtle">
                          An additional MSISDN of this subscriber.
                        </p>
                      )}
                    </Td>
                    <Td>
                      <div className="flex h-8.5 items-center">
                        <Switch
                          checked={d.outbound_cli}
                          label="Use as the subscriber's caller ID"
                          onCheckedChange={(v) =>
                            set((s) => {
                              if (v)
                                s.dids.forEach((x, j) => {
                                  if (j !== i && x.msisdn === s.dids[i].msisdn)
                                    x.outbound_cli = false;
                                });
                              s.dids[i].outbound_cli = v;
                            })
                          }
                        />
                      </div>
                    </Td>
                    <Td>
                      <Input
                        value={d.note ?? ""}
                        aria-label="Note"
                        onChange={(e) =>
                          updD(i, (x) => void (x.note = e.target.value))
                        }
                      />
                    </Td>
                    <Td className="text-right">
                      <IconButton
                        label={`Delete DID ${d.number}`}
                        danger
                        onClick={() => set((s) => void s.dids.splice(i, 1))}
                      >
                        <Trash2 className="size-4" />
                      </IconButton>
                    </Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
          <p className="border-t border-line px-4 py-2 text-xs text-fg-subtle">
            Caller ID: the DID shown to the called party when the subscriber
            calls out through a carrier. Only one DID per subscriber can be the
            caller ID; turning one on turns off that subscriber's others.
          </p>
        </>
      )}
      {bulk && (
        <BulkDIDDialog
          p={p}
          index={subs.index}
          onClose={() => setBulk(false)}
          onAdd={(rows) => {
            set((s) => void s.dids.push(...rows));
            setBulk(false);
          }}
        />
      )}
    </Card>
  );
}

const MAX_BULK = 1000;

/** BulkDIDDialog adds a pasted list or a range of DIDs, optionally all for one subscriber. */
function BulkDIDDialog({
  p,
  index,
  onClose,
  onAdd,
}: {
  p: PSTN;
  index: Map<string, SubscriberRef>;
  onClose: () => void;
  onAdd: (rows: DID[]) => void;
}) {
  const [mode, setMode] = useState<"list" | "range">("list");
  const [text, setText] = useState("");
  const [start, setStart] = useState("");
  const [count, setCount] = useState(10);
  const [assign, setAssign] = useState("");
  const n = p.numbering;

  const parsed = useMemo(() => {
    const raw: { number: string; msisdn: string }[] = [];
    if (mode === "list") {
      for (const line of text.split(/\r?\n/)) {
        const [a, b] = line.split(/[,;\t]/).map((x) => x.trim());
        if (!a) continue;
        raw.push({
          number: digits(normalise(n, a)),
          msisdn: b ? digits(b) : "",
        });
      }
    } else {
      const first = digits(normalise(n, start));
      if (first) {
        const k = Math.min(Math.max(count, 1), MAX_BULK);
        const base = BigInt(first);
        for (let i = 0; i < k; i++)
          raw.push({
            number: (base + BigInt(i)).toString().padStart(first.length, "0"),
            msisdn: "",
          });
      }
    }
    const seen = new Set(p.dids.map((d) => d.number));
    const rows: DID[] = [];
    let skipped = 0;
    for (const r of raw.slice(0, MAX_BULK)) {
      if (r.number.length < 4 || r.number.length > 15 || seen.has(r.number)) {
        skipped++;
        continue;
      }
      seen.add(r.number);
      rows.push({
        number: r.number,
        msisdn: r.msisdn || assign,
        outbound_cli: false,
        note: "",
      });
    }
    return { rows, skipped, truncated: raw.length > MAX_BULK };
  }, [mode, text, start, count, assign, n, p.dids]);

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title="Add several DIDs"
      description="Paste the numbers your carrier gave you, or a range of consecutive numbers. Assign subscribers here or row by row afterwards."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={parsed.rows.length === 0}
            onClick={() => onAdd(parsed.rows)}
          >
            Add {parsed.rows.length} DID{parsed.rows.length === 1 ? "" : "s"}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Segmented
          value={mode}
          onChange={setMode}
          options={[
            { value: "list", label: "Paste a list" },
            { value: "range", label: "A range" },
          ]}
        />
        {mode === "list" ? (
          <Field
            label="Numbers, one per line"
            hint="Any dialled form works (+1 512 555 0100, 5125550100). Add a comma and an MSISDN to assign a subscriber on the same line."
          >
            <Textarea
              className="mono"
              rows={8}
              value={text}
              placeholder={"+1 512 555 0100\n5125550101, 15125550001"}
              onChange={(e) => setText(e.target.value)}
            />
          </Field>
        ) : (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="First number">
              <Input
                className="mono"
                value={start}
                placeholder="+1 512 555 0100"
                onChange={(e) => setStart(e.target.value)}
              />
            </Field>
            <Field label="How many" hint={`Up to ${MAX_BULK}.`}>
              <Input
                type="number"
                min={1}
                max={MAX_BULK}
                value={count}
                onChange={(e) => setCount(parseInt(e.target.value, 10) || 1)}
              />
            </Field>
          </div>
        )}
        <Field
          label="Assign to subscriber (optional)"
          hint="Several DIDs may ring one subscriber. Lines with their own MSISDN keep it."
        >
          <SubscriberPicker value={assign} onChange={setAssign} index={index} />
        </Field>
        <div className="rounded-md border border-line bg-surface-2 px-3 py-2 text-[12.5px]">
          {parsed.rows.length === 0 ? (
            <span className="text-fg-muted">Nothing to add yet.</span>
          ) : (
            <>
              <span className="font-medium">
                {parsed.rows.length} new DID
                {parsed.rows.length === 1 ? "" : "s"}
              </span>
              <span className="mono text-fg-muted">
                {" "}
                {fmtNumber(n, parsed.rows[0].number)}
                {parsed.rows.length > 1 &&
                  ` … ${fmtNumber(n, parsed.rows[parsed.rows.length - 1].number)}`}
              </span>
            </>
          )}
          {parsed.skipped > 0 && (
            <p className="text-warn">
              {parsed.skipped} skipped: already listed, repeated or not 4–15
              digits.
            </p>
          )}
          {parsed.truncated && (
            <p className="text-warn">Only the first {MAX_BULK} are added.</p>
          )}
        </div>
      </div>
    </Dialog>
  );
}

/**
 * SubscriberDIDs is the subscriber page's read-only list of the DIDs that
 * ring a subscriber. It needs config.read (GET /pstn) and hides itself
 * without it or when the PSTN settings can't be read.
 */
export function SubscriberDIDs({
  msisdns,
}: {
  msisdns: string[];
}) {
  const can = useCan();
  const allowed = can("config.read");
  const q = useQuery({
    queryKey: ["pstn"],
    queryFn: () => unwrap(api.GET("/pstn")),
    enabled: allowed,
    retry: false,
  });
  if (!allowed || q.isError || !q.data) return null;
  const n = q.data.pstn.numbering;
  const dids = q.data.pstn.dids.filter((d) => msisdns.includes(d.msisdn));
  return (
    <Card>
      <CardHeader
        title="PSTN numbers"
        description="DIDs from carriers that ring this subscriber (saved settings)."
        actions={
          <Link
            to="/pstn"
            search={{ section: "numbers" }}
            className="inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline"
          >
            <Phone className="size-3.5" /> Manage in PSTN Breakout
          </Link>
        }
      />
      {dids.length === 0 ? (
        <p className="px-4 py-3 text-[13px] text-fg-muted">
          No DIDs. Calls from carriers reach this subscriber on{" "}
          {msisdns.length === 1 ? "its MSISDN" : "its MSISDNs"}, and calls out
          show {msisdns.length === 1 ? "it" : "the MSISDN"} as caller ID.
        </p>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>DID</Th>
              <Th>MSISDN</Th>
              <Th>Caller ID</Th>
              <Th>Note</Th>
            </tr>
          </thead>
          <tbody>
            {dids.map((d) => (
              <tr key={d.number}>
                <Td className="mono text-[12.5px]">{fmtNumber(n, d.number)}</Td>
                <Td className="mono text-[12.5px]">{d.msisdn}</Td>
                <Td>
                  {d.outbound_cli ? (
                    <Badge tone="ok">caller ID</Badge>
                  ) : (
                    <span className="text-fg-subtle">—</span>
                  )}
                </Td>
                <Td className="text-[12.5px] text-fg-muted">{d.note || ""}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </Card>
  );
}
