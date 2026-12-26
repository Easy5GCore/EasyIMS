import { useDeferredValue, useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Ban, Eye, ListPlus, Pencil, Plus, Save, Send, Trash2, Users } from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import { smsCost, maxSMSParts } from "@/lib/sms";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Dot,
  Empty,
  ErrorBox,
  Field,
  Input,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Textarea,
  Th,
} from "@/components/ui";

type SendRecord = Schemas["SendRecord"];
type SendRequest = Schemas["SendRequest"];
type SendSettings = Schemas["SendSettings"];
type Recipient = Schemas["SendRecipient"];
type Tone = "ok" | "warn" | "err" | "neutral" | "info";

const sendStates: Record<SendRecord["state"], { label: string; tone: Tone }> = {
  running: { label: "Sending", tone: "info" },
  following: { label: "Following delivery", tone: "info" },
  done: { label: "Finished", tone: "ok" },
  cancelled: { label: "Cancelled", tone: "warn" },
  failed: { label: "Failed", tone: "err" },
  interrupted: { label: "Interrupted", tone: "err" },
};

const recStates: Record<Recipient["state"], { label: string; tone: Tone; hint: string }> = {
  pending: { label: "Not sent yet", tone: "neutral", hint: "Not handed to the SMSC yet." },
  submitted: { label: "Waiting", tone: "warn", hint: "The SMSC accepted it; the phone has not confirmed it yet." },
  delivered: { label: "Delivered", tone: "ok", hint: "The phone acknowledged the message." },
  failed: { label: "Failed", tone: "err", hint: "Refused by the SMSC, failed, or expired in its queue." },
  cancelled: { label: "Cancelled", tone: "neutral", hint: "Never sent, or withdrawn from the SMSC's queue." },
};

const active = (s: SendRecord) => s.state === "running" || s.state === "following";
const plus = (n: string) => (/^\d+$/.test(n) ? `+${n}` : n);

/* ---------- Compose ---------- */

type Source = SendRequest["source"];

export function SendSection() {
  const can = useCan();
  const qc = useQueryClient();
  const send = can("sms.send");
  const [source, setSource] = useState<Source>("numbers");
  const [numbersText, setNumbersText] = useState("");
  const [listId, setListId] = useState<number>();
  const [sender, setSender] = useState("");
  const [text, setText] = useState("");
  const [flash, setFlash] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [sentId, setSentId] = useState<number>();
  const lists = useQuery({ queryKey: ["sms-lists"], queryFn: () => unwrap(api.GET("/sms/lists")) });
  const limits = useQuery({ queryKey: ["sms-send-settings"], queryFn: () => unwrap(api.GET("/sms/send/settings")) });
  const cost = useMemo(() => smsCost(text), [text]);

  const body: SendRequest = {
    source,
    numbers: source === "numbers" ? numbersText.split(/[\n,;]+/).map((x) => x.trim()).filter(Boolean) : undefined,
    list_id: source === "list" ? listId : undefined,
    sender: sender.trim() || undefined,
    text,
    flash: flash || undefined,
  };
  const deferred = useDeferredValue(JSON.stringify(body));
  const ready = source === "numbers" ? (body.numbers?.length ?? 0) > 0 : source === "list" ? !!listId : true;
  const preview = useQuery({
    queryKey: ["sms-send-preview", deferred],
    queryFn: () => unwrap(api.POST("/sms/send/preview", { body: JSON.parse(deferred) as SendRequest })),
    enabled: send && ready && text.trim() !== "",
    placeholderData: (p) => p,
  });
  const p = preview.data;
  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/sms/send", {
          body: { ...body, confirm_recipients: source === "all" ? p?.recipients : undefined },
        }),
      ),
    onSuccess: (r) => {
      setConfirm(false);
      setSentId(r.id);
      toast.success("The send has started.");
      void qc.invalidateQueries({ queryKey: ["sms-sends"] });
    },
  });
  if (!send)
    return (
      <Callout tone="info" title="Sending SMS needs the sms.send permission">
        Administrators have it; an administrator can add it to other roles or to an API token.
      </Callout>
    );
  const set = limits.data;
  const senders = [set?.sc_address, ...(set?.allowed_senders ?? [])].filter(Boolean) as string[];
  const tooLong = cost.parts > (set?.max_parts ?? maxSMSParts);
  const canSend = !!p && p.problems.length === 0 && !tooLong && !preview.isFetching && !start.isPending;

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Send an SMS"
          description="Send one text to some numbers, a saved list or every subscriber. The messages go to the built-in SMSC over SMPP at the rate limit, as a job, and each recipient's delivery is followed in the SMSC's records."
        />
        <div className="grid gap-4 p-4 lg:grid-cols-2">
          <div className="space-y-4">
            <Field label="To">
              <Segmented
                value={source}
                onChange={setSource}
                options={[
                  { value: "numbers", label: "Numbers" },
                  { value: "list", label: "A saved list" },
                  { value: "all", label: "Every subscriber" },
                ]}
              />
            </Field>
            {source === "numbers" && (
              <Field
                label="Numbers"
                hint="One per line (or separated by commas). + and digits is international; plain digits go through the numbering plan."
                error={p?.invalid.length ? `Not numbers: ${p.invalid.slice(0, 5).join(", ")}` : undefined}
              >
                <Textarea
                  rows={5}
                  className="mono"
                  value={numbersText}
                  onChange={(e) => setNumbersText(e.target.value)}
                  placeholder={"+15551234567\n+15557654321"}
                />
              </Field>
            )}
            {source === "list" && (
              <Field label="Recipient list" hint="Manage lists under Recipient lists.">
                <Select value={listId ?? ""} onChange={(e) => setListId(e.target.value ? Number(e.target.value) : undefined)}>
                  <option value="">Choose a list…</option>
                  {(lists.data ?? []).map((l) => (
                    <option key={l.id} value={l.id}>
                      {l.name} ({l.size})
                    </option>
                  ))}
                </Select>
              </Field>
            )}
            {source === "all" && (
              <Callout tone="warn" title="Every enabled subscriber with a number">
                {p ? (
                  <>
                    This reaches <b>{p.recipients}</b> subscribers. You confirm the number before the send starts.
                  </>
                ) : (
                  "Type the message to see how many subscribers it reaches."
                )}
              </Callout>
            )}
            <Field
              label="From"
              hint={`A number or short code from the allowed senders (Send limits). Blank uses ${set?.default_sender || set?.sc_address || "the service centre address"}.`}
            >
              <Input className="mono" value={sender} onChange={(e) => setSender(e.target.value)} list="sms-senders" placeholder={set?.default_sender || set?.sc_address} />
              <datalist id="sms-senders">
                {senders.map((s) => (
                  <option key={s} value={s} />
                ))}
              </datalist>
            </Field>
          </div>
          <div className="space-y-4">
            <Field
              label="Text"
              hint={
                <span className={cn(tooLong && "text-err")}>
                  {cost.units} {cost.encoding === "gsm7" ? "GSM 7-bit characters" : "UCS-2 units"} · {cost.parts}{" "}
                  {cost.parts === 1 ? "message" : "messages"} per recipient · {cost.remaining} left in {cost.parts <= 1 ? "this message" : "the last part"} (
                  {cost.perPart} per {cost.parts > 1 ? "part" : "message"})
                  {cost.outside.length > 0 && ` · not in the GSM alphabet: ${cost.outside.slice(0, 8).join(" ")}`}
                  {tooLong && ` · too long: at most ${set?.max_parts ?? maxSMSParts} parts`}
                </span>
              }
            >
              <Textarea rows={7} value={text} maxLength={1600} onChange={(e) => setText(e.target.value)} placeholder="Message text" />
            </Field>
            <div className="flex items-center gap-3">
              <Switch checked={flash} onCheckedChange={setFlash} disabled={!set?.allow_flash} aria-label="Flash message" />
              <span className="text-[13px]">
                Flash message{" "}
                <span className="text-fg-subtle">
                  {set?.allow_flash ? "(shown on the screen, not stored by the phone)" : "(off: allow it under Send limits)"}
                </span>
              </span>
            </div>
          </div>
        </div>
      </Card>

      <Card>
        <CardHeader title="Preview" actions={preview.isFetching && <Spinner className="size-3.5" />} />
        <div className="grid gap-4 p-4 text-[13px] md:grid-cols-2">
          <div className="space-y-1.5">
            {p ? (
              <>
                <p>
                  <b>{p.recipients}</b> {p.recipients === 1 ? "recipient" : "recipients"}
                  {p.list_name ? ` (${p.list_name})` : ""}
                  {p.duplicates > 0 && <span className="text-fg-muted">, {p.duplicates} repeated number(s) dropped</span>}
                </p>
                <p>
                  <b>{p.messages}</b> {p.messages === 1 ? "message" : "messages"} to hand over, about{" "}
                  {p.seconds < 90 ? `${p.seconds} s` : `${Math.round(p.seconds / 60)} min`} at {set?.rate_per_minute ?? "…"} per minute.
                </p>
                <p className="text-fg-muted">
                  First recipients: <span className="mono">{p.sample.map(plus).join(", ") || "none"}</span>
                </p>
                {p.problems.length > 0 && (
                  <Callout tone="warn" title="Not ready to send">
                    <ul className="list-disc space-y-0.5 pl-5">
                      {p.problems.map((x) => (
                        <li key={x}>{x}</li>
                      ))}
                    </ul>
                  </Callout>
                )}
              </>
            ) : (
              <p className="text-fg-muted">Choose the recipients and type the text to see what the send would do.</p>
            )}
            <ErrorBox error={preview.error} />
          </div>
          <div>
            <p className="label-caps mb-1.5">On the phone{p ? ` (from ${plus(p.sender)})` : ""}</p>
            <div className="max-w-sm rounded-2xl rounded-bl-sm bg-surface-3 px-3.5 py-2.5 text-[13px] whitespace-pre-wrap break-words">
              {text || <span className="text-fg-subtle">The message appears here.</span>}
            </div>
            {flash && <p className="mt-1.5 text-[12px] text-fg-muted">Shown as a flash message: on the screen, not saved.</p>}
          </div>
        </div>
        <div className="flex items-center gap-3 border-t border-line p-4">
          <Button variant="primary" disabled={!canSend} onClick={() => setConfirm(true)}>
            <Send className="size-3.5" /> Send…
          </Button>
          <p className="text-[12px] text-fg-subtle">
            Every send is written to the audit log with its recipient count and sender, never its text.
          </p>
        </div>
      </Card>

      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title={`Send to ${p?.recipients ?? 0} ${p?.recipients === 1 ? "recipient" : "recipients"}?`}
        confirmLabel="Send"
        danger={source === "all" || (p?.recipients ?? 0) > 20}
        loading={start.isPending}
        onConfirm={() => start.mutate()}
      >
        {p && (
          <>
            <p>
              {p.messages} {p.messages === 1 ? "message" : "messages"} from <span className="mono">{plus(p.sender)}</span>
              {source === "all" && ", to every enabled subscriber with a number"}
              {source === "list" && p.list_name ? `, to the list ${p.list_name}` : ""}. Messages already delivered cannot be recalled.
            </p>
            <ErrorBox error={start.error} className="mt-2" />
          </>
        )}
      </Confirm>

      {sentId && <SendProgress id={sentId} />}
    </div>
  );
}

/* ---------- Progress and results ---------- */

function Bar({ s }: { s: SendRecord }) {
  const c = s.counts;
  const total = Math.max(s.recipients, 1);
  const seg = (n: number, cls: string, title: string) =>
    n > 0 && <div className={cls} style={{ width: `${(n / total) * 100}%` }} title={`${n} ${title}`} />;
  return (
    <div className="flex h-2 w-full overflow-hidden rounded-full bg-surface-3">
      {seg(c.delivered, "bg-ok", "delivered")}
      {seg(c.submitted, "bg-warn", "waiting")}
      {seg(c.failed, "bg-err", "failed")}
      {seg(c.cancelled, "bg-fg-subtle", "cancelled")}
    </div>
  );
}

/** SendProgress follows a send and lists what became of each recipient. */
export function SendProgress({ id, onClose }: { id: number; onClose?: () => void }) {
  const can = useCan();
  const qc = useQueryClient();
  const [filter, setFilter] = useState("");
  const [cancel, setCancel] = useState(false);
  const [text, setText] = useState<string>();
  const q = useQuery({
    queryKey: ["sms-send", id],
    queryFn: () => unwrap(api.GET("/sms/sends/{id}", { params: { path: { id } } })),
    refetchInterval: (r) => (r.state.data && active(r.state.data) ? 1500 : r.state.data?.counts.submitted ? 5000 : false),
  });
  const s = q.data;
  const recs = useQuery({
    queryKey: ["sms-send-recipients", id, filter, s?.counts],
    queryFn: () =>
      unwrap(
        api.GET("/sms/sends/{id}/recipients", {
          params: { path: { id }, query: { state: filter as Recipient["state"], limit: 300 } },
        }),
      ),
    enabled: !!s,
    placeholderData: (p) => p,
  });
  const stop = useMutation({
    mutationFn: () => unwrap(api.POST("/sms/sends/{id}/cancel", { params: { path: { id } } })),
    onSuccess: () => {
      setCancel(false);
      toast.success("Cancelling: nothing more is handed over and waiting messages are withdrawn.");
      void qc.invalidateQueries({ queryKey: ["sms-send", id] });
      void qc.invalidateQueries({ queryKey: ["sms-sends"] });
    },
  });
  const reveal = useMutation({
    mutationFn: () => unwrap(api.POST("/sms/sends/{id}/reveal", { params: { path: { id } } })),
    onSuccess: (r) => setText(r.text ?? ""),
    onError: (e) => toast.error(errorMessage(e)),
  });
  if (!s) return <Card>{q.error ? <ErrorBox error={q.error} className="m-3" /> : <div className="p-4"><Spinner /></div>}</Card>;
  const st = sendStates[s.state];
  const c = s.counts;
  return (
    <Card>
      <CardHeader
        title={`Send #${s.id}`}
        description={`${s.recipients} ${s.recipients === 1 ? "recipient" : "recipients"} from ${plus(s.sender)}, started ${fmtRelative(s.created_at)} by ${s.created_by}${s.via === "token" ? " (API token)" : ""}.`}
        actions={
          <div className="flex items-center gap-2">
            <Badge tone={st.tone}>
              {active(s) && <Dot tone={st.tone} />} {st.label}
            </Badge>
            {can("sms.send") && (active(s) || c.submitted > 0) && (
              <Button size="sm" variant="outline" onClick={() => setCancel(true)}>
                <Ban className="size-3.5" /> Cancel
              </Button>
            )}
            {can("sms.content") && s.has_text && (
              <Button size="sm" variant="outline" loading={reveal.isPending} onClick={() => reveal.mutate()}>
                <Eye className="size-3.5" /> Show text
              </Button>
            )}
            {onClose && (
              <Button size="sm" variant="ghost" onClick={onClose}>
                Close
              </Button>
            )}
          </div>
        }
      />
      <div className="space-y-3 p-4 text-[13px]">
        <Bar s={s} />
        <div className="flex flex-wrap gap-x-5 gap-y-1">
          <span className="text-ok">{c.delivered} delivered</span>
          <span className="text-warn">{c.submitted} waiting</span>
          <span className="text-err">{c.failed} failed</span>
          <span className="text-fg-muted">{c.pending} not sent yet</span>
          <span className="text-fg-muted">{c.cancelled} cancelled</span>
          <span className="text-fg-subtle">
            {s.parts} {s.parts === 1 ? "message" : "messages"} each, {s.encoding === "gsm7" ? "GSM 7-bit" : "UCS-2"}
            {s.flash ? ", flash" : ""}, {s.rate_per_minute}/min
          </span>
        </div>
        {s.error && <Callout tone="warn" title="The send stopped">{s.error}</Callout>}
        {text !== undefined && (
          <div className="rounded-md border border-line bg-surface-2 px-3 py-2 whitespace-pre-wrap break-words">
            {text || "The text has been removed by the retention."}
            <p className="mt-1 text-[11px] text-fg-subtle">Showing it was written to the audit log.</p>
          </div>
        )}
        {!s.has_text && <p className="text-[12px] text-fg-subtle">The text was removed after the retention period.</p>}
        <div className="flex items-center gap-2">
          <Select className="w-44" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Show recipients">
            <option value="">All recipients</option>
            {(Object.keys(recStates) as Recipient["state"][]).map((k) => (
              <option key={k} value={k}>
                {recStates[k].label}
              </option>
            ))}
          </Select>
          {recs.data && recs.data.total > recs.data.items.length && (
            <span className="text-[12px] text-fg-muted">
              First {recs.data.items.length} of {recs.data.total}
            </span>
          )}
        </div>
      </div>
      <ErrorBox error={recs.error} className="m-3" />
      <Table>
        <thead>
          <tr>
            <Th>Number</Th>
            <Th>Result</Th>
            <Th>Detail</Th>
            <Th className="hidden md:table-cell">Updated</Th>
          </tr>
        </thead>
        <tbody>
          {(recs.data?.items ?? []).map((r) => {
            const rs = recStates[r.state];
            return (
              <tr key={r.seq}>
                <Td className="mono">{plus(r.number)}</Td>
                <Td title={rs.hint}>
                  <Badge tone={rs.tone}>{rs.label}</Badge>
                </Td>
                <Td className="text-fg-muted">{r.reason || "—"}</Td>
                <Td className="hidden whitespace-nowrap md:table-cell" title={fmtTime(r.updated_at)}>
                  {fmtRelative(r.updated_at)}
                </Td>
              </tr>
            );
          })}
        </tbody>
      </Table>
      <Confirm
        open={cancel}
        onOpenChange={setCancel}
        title="Cancel this send?"
        confirmLabel="Cancel the send"
        danger
        loading={stop.isPending}
        onConfirm={() => stop.mutate()}
      >
        Nothing more is handed to the SMSC, and messages still waiting in its queue are withdrawn. Messages already delivered
        stay delivered. The cancellation is written to the audit log.
        <ErrorBox error={stop.error} className="mt-2" />
      </Confirm>
    </Card>
  );
}

/* ---------- History ---------- */

export function SendHistorySection() {
  const [open, setOpen] = useState<number>();
  const q = useQuery({
    queryKey: ["sms-sends"],
    queryFn: () => unwrap(api.GET("/sms/sends", { params: { query: { limit: 200 } } })),
    refetchInterval: 5000,
  });
  const rows = q.data ?? [];
  if (open) return <SendProgress id={open} onClose={() => setOpen(undefined)} />;
  return (
    <Card>
      <CardHeader
        title="Send history"
        description="Every send from this page or through the API, newest first. Open one for each recipient's result."
        actions={q.isFetching && <Spinner className="size-3.5" />}
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.data && rows.length === 0 ? (
        <Empty icon={<Send className="size-6" />} title="Nothing has been sent yet">
          Sends made from EasyIMS appear here.
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Started</Th>
              <Th>By</Th>
              <Th>To</Th>
              <Th>State</Th>
              <Th>Delivered</Th>
              <Th className="hidden md:table-cell">Failed</Th>
            </tr>
          </thead>
          <tbody>
            {rows.map((s) => {
              const st = sendStates[s.state];
              return (
                <tr key={s.id} className="cursor-pointer hover:bg-surface-2" onClick={() => setOpen(s.id)}>
                  <Td className="whitespace-nowrap" title={fmtTime(s.created_at)}>
                    {fmtRelative(s.created_at)}
                  </Td>
                  <Td>
                    {s.created_by}
                    {s.via === "token" && (
                      <Badge className="ml-1.5" title="Sent with an API token">
                        API
                      </Badge>
                    )}
                  </Td>
                  <Td>
                    {s.recipients} {s.source === "all" ? "(all subscribers)" : s.list_name ? `(${s.list_name})` : ""}
                  </Td>
                  <Td>
                    <Badge tone={st.tone}>{st.label}</Badge>
                  </Td>
                  <Td className="tabular-nums">
                    {s.counts.delivered}/{s.recipients}
                    {s.counts.submitted > 0 && <span className="text-warn"> · {s.counts.submitted} waiting</span>}
                  </Td>
                  <Td className="hidden tabular-nums md:table-cell">{s.counts.failed || "—"}</Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      )}
    </Card>
  );
}

/* ---------- Recipient lists ---------- */

type RList = Schemas["RecipientList"];

export function ListsSection() {
  const can = useCan();
  const send = can("sms.send");
  const qc = useQueryClient();
  const [edit, setEdit] = useState<{ id?: number; name: string; description: string; numbers: string }>();
  const [del, setDel] = useState<RList>();
  const q = useQuery({ queryKey: ["sms-lists"], queryFn: () => unwrap(api.GET("/sms/lists")) });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["sms-lists"] });
  const save = useMutation({
    mutationFn: (e: NonNullable<typeof edit>) => {
      const body = { name: e.name.trim(), description: e.description.trim(), numbers: e.numbers.split(/[\n,;]+/).map((x) => x.trim()).filter(Boolean) };
      return e.id
        ? unwrap(api.PUT("/sms/lists/{id}", { params: { path: { id: e.id } }, body }))
        : unwrap(api.POST("/sms/lists", { body }));
    },
    onSuccess: () => {
      setEdit(undefined);
      toast.success("List saved.");
      refresh();
    },
  });
  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/sms/lists/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      setDel(undefined);
      toast.success("List deleted.");
      refresh();
    },
  });
  const open = async (l: RList) => {
    try {
      const full = await unwrap(api.GET("/sms/lists/{id}", { params: { path: { id: l.id } } }));
      setEdit({ id: l.id, name: l.name, description: l.description, numbers: (full.numbers ?? []).join("\n") });
    } catch (e) {
      toast.error(errorMessage(e));
    }
  };
  const rows = q.data ?? [];
  const lines = edit ? edit.numbers.split(/[\n,;]+/).filter((x) => x.trim()).length : 0;
  return (
    <Card>
      <CardHeader
        title="Recipient lists"
        description="Saved sets of numbers to send to again: a test group, a field team. A list holds numbers only; subscribers are not linked, so a list for simulated phones never reaches real ones."
        actions={
          send && (
            <Button size="sm" variant="primary" onClick={() => setEdit({ name: "", description: "", numbers: "" })}>
              <Plus className="size-3.5" /> New list
            </Button>
          )
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.data && rows.length === 0 ? (
        <Empty icon={<Users className="size-6" />} title="No lists yet">
          {send ? "Create a list to send to the same numbers repeatedly." : "An administrator can create lists."}
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Name</Th>
              <Th>Numbers</Th>
              <Th className="hidden md:table-cell">Description</Th>
              <Th className="hidden md:table-cell">Updated</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {rows.map((l) => (
              <tr key={l.id}>
                <Td className="font-medium">{l.name}</Td>
                <Td className="tabular-nums">{l.size}</Td>
                <Td className="hidden text-fg-muted md:table-cell">{l.description || "—"}</Td>
                <Td className="hidden whitespace-nowrap md:table-cell" title={fmtTime(l.updated_at)}>
                  {fmtRelative(l.updated_at)} by {l.created_by}
                </Td>
                <Td className="text-right whitespace-nowrap">
                  {send && (
                    <>
                      <Button size="sm" variant="ghost" onClick={() => void open(l)} aria-label={`Edit ${l.name}`}>
                        <Pencil className="size-3.5" />
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => setDel(l)} aria-label={`Delete ${l.name}`}>
                        <Trash2 className="size-3.5" />
                      </Button>
                    </>
                  )}
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {edit && (
        <Dialog
          open
          onOpenChange={(v) => !v && setEdit(undefined)}
          title={edit.id ? "Edit list" : "New list"}
          footer={
            <>
              <Button variant="ghost" size="sm" onClick={() => setEdit(undefined)}>
                Cancel
              </Button>
              <Button variant="primary" size="sm" loading={save.isPending} disabled={!edit.name.trim() || lines === 0} onClick={() => save.mutate(edit)}>
                <ListPlus className="size-3.5" /> Save list
              </Button>
            </>
          }
        >
          <div className="space-y-3">
            <Field label="Name">
              <Input value={edit.name} maxLength={80} onChange={(e) => setEdit({ ...edit, name: e.target.value })} />
            </Field>
            <Field label="Description">
              <Input value={edit.description} maxLength={255} onChange={(e) => setEdit({ ...edit, description: e.target.value })} />
            </Field>
            <Field label="Numbers" hint={`${lines} ${lines === 1 ? "entry" : "entries"}. One per line; + and digits is international. Repeats are dropped when saved.`}>
              <Textarea rows={8} className="mono" value={edit.numbers} onChange={(e) => setEdit({ ...edit, numbers: e.target.value })} />
            </Field>
            <ErrorBox error={save.error} />
          </div>
        </Dialog>
      )}
      <Confirm
        open={!!del}
        onOpenChange={(v) => !v && setDel(undefined)}
        title="Delete this list?"
        confirmLabel="Delete"
        danger
        loading={remove.isPending}
        onConfirm={() => del && remove.mutate(del.id)}
      >
        The list <b>{del?.name}</b> is deleted. Sends already made keep their history.
        <ErrorBox error={remove.error} className="mt-2" />
      </Confirm>
    </Card>
  );
}

/* ---------- Limits ---------- */

const num = (v: string) => (v === "" ? 0 : Number(v));

export function SendLimitsSection() {
  const can = useCan();
  const send = can("sms.send");
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["sms-send-settings"], queryFn: () => unwrap(api.GET("/sms/send/settings")) });
  const [w, setW] = useState<SendSettings>();
  const [senders, setSenders] = useState("");
  useEffect(() => {
    if (q.data && !w) {
      const { sc_address: _sc, ...rest } = q.data;
      void _sc;
      setW(rest);
      setSenders(rest.allowed_senders.join("\n"));
    }
  }, [q.data, w]);
  const save = useMutation({
    mutationFn: (s: SendSettings) => unwrap(api.PUT("/sms/send/settings", { body: s })),
    onSuccess: (s) => {
      toast.success("Saved. It applies to the next send.");
      setW(s);
      setSenders(s.allowed_senders.join("\n"));
      void qc.invalidateQueries({ queryKey: ["sms-send-settings"] });
    },
  });
  if (!w || !q.data) return <Card><div className="p-4">{q.error ? <ErrorBox error={q.error} /> : <Spinner />}</div></Card>;
  const set = <K extends keyof SendSettings>(k: K, v: SendSettings[K]) => setW({ ...w, [k]: v });
  const body = { ...w, allowed_senders: senders.split(/[\n,;]+/).map((x) => x.trim()).filter(Boolean) };
  return (
    <Card>
      <CardHeader title="Send limits" description="What a send may do. The service centre address is always an allowed sender. Changes apply to the next send, not to one that is running." />
      <fieldset disabled={!send} className="grid gap-4 p-4 sm:grid-cols-2">
        <div className="sm:col-span-2">
          <Field label="Allowed senders" hint={`Numbers or short codes a send may show as the sender, one per line, besides ${q.data.sc_address || "the service centre address"}. A short code only reaches phones if it is not also a subscriber's number.`}>
            <Textarea rows={3} className="mono" value={senders} onChange={(e) => setSenders(e.target.value)} />
          </Field>
        </div>
        <Field label="Default sender" hint="Used when a send names none. Blank: the service centre address.">
          <Input className="mono" value={w.default_sender} onChange={(e) => set("default_sender", e.target.value)} />
        </Field>
        <Field label="Rate limit (messages per minute)" hint="Each part counts as a message. The SMSC delivers over IMS at its own pace; this protects it and the phones.">
          <Input type="number" min={1} max={6000} value={w.rate_per_minute} onChange={(e) => set("rate_per_minute", num(e.target.value))} />
        </Field>
        <Field label="Most recipients in one send">
          <Input type="number" min={1} max={100000} value={w.max_recipients} onChange={(e) => set("max_recipients", num(e.target.value))} />
        </Field>
        <Field label="Most parts per text" hint="1 to 10 concatenated parts (153 GSM characters or 67 others each).">
          <Input type="number" min={1} max={10} value={w.max_parts} onChange={(e) => set("max_parts", num(e.target.value))} />
        </Field>
        <Field label="Follow delivery for (minutes)" hint="How long the send's job waits for delivery. Recipients still waiting afterwards stay in the history and keep being updated.">
          <Input type="number" min={1} max={240} value={w.follow_minutes} onChange={(e) => set("follow_minutes", num(e.target.value))} />
        </Field>
        <Field label="Keep the text for (days)" hint="After this a finished send loses its text and keeps its counts and results. 0 keeps it.">
          <Input type="number" min={0} max={3650} value={w.text_days} onChange={(e) => set("text_days", num(e.target.value))} />
        </Field>
        <Field label="Keep the history for (days)" hint="After this a finished send is removed. 0 keeps it.">
          <Input type="number" min={0} max={3650} value={w.history_days} onChange={(e) => set("history_days", num(e.target.value))} />
        </Field>
        <div className="flex items-center gap-3 sm:col-span-2">
          <Switch checked={w.allow_flash} onCheckedChange={(v) => set("allow_flash", v)} aria-label="Allow flash messages" />
          <span className="text-[13px]">
            Allow flash messages <span className="text-fg-subtle">(shown on the screen, not stored by the phone; some phones ignore the class)</span>
          </span>
        </div>
        <div className="sm:col-span-2">
          <ErrorBox error={save.error} className="mb-3" />
          {send && (
            <Button variant="primary" loading={save.isPending} onClick={() => save.mutate(body)}>
              <Save className="size-3.5" /> Save limits
            </Button>
          )}
        </div>
      </fieldset>
    </Card>
  );
}
