// A subscriber's voicemail (ADR-0033): the mailbox switch and which
// unanswered calls go to it, the PIN, the message-waiting state and the
// messages. Playing, downloading and deleting messages, and seeing who
// left them, need voicemail.content; each of those is audited.
import { useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  BellRing,
  Download,
  KeyRound,
  Save,
  Trash2,
  Voicemail,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative, fmtTime } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Empty,
  ErrorBox,
  Field,
  Input,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { withBase } from "@/lib/env";

type MailboxState = Schemas["MailboxState"];
type Message = Schemas["VoicemailMessage"];

type Conditions = {
  enabled: boolean;
  on_busy: boolean;
  on_no_answer: boolean;
  on_unreachable: boolean;
};

const folderLabel: Record<string, string> = {
  INBOX: "New",
  Urgent: "New, urgent",
  Old: "Heard",
  Work: "Work",
  Family: "Family",
  Friends: "Friends",
};

const greetingLabel: Record<string, string> = {
  unavail: "unavailable",
  busy: "busy",
  greet: "name",
  temp: "temporary",
};

function audioURL(imsi: string, m: Message, download = false) {
  return (
    withBase(`/api/v1/subscribers/${imsi}/voicemail/messages/${m.folder}/${m.id}/audio`) +
    (download ? "?download=true" : "")
  );
}

function fmtDuration(s: number) {
  const m = Math.floor(s / 60);
  return `${m}:${String(s % 60).padStart(2, "0")}`;
}

export function VoicemailTab({
  imsi,
  writable,
}: {
  imsi: string;
  writable: boolean;
}) {
  const can = useCan();
  const content = can("voicemail.content");
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["voicemail", imsi],
    queryFn: () =>
      unwrap(
        api.GET("/subscribers/{imsi}/voicemail", {
          params: { path: { imsi } },
        }),
      ),
  });
  const msgs = useQuery({
    queryKey: ["voicemail", imsi, "messages"],
    queryFn: () =>
      unwrap(
        api.GET("/subscribers/{imsi}/voicemail/messages", {
          params: { path: { imsi } },
        }),
      ),
    enabled: !!q.data?.exists && !!q.data?.site_enabled,
  });
  const [work, setWork] = useState<Conditions | null>(null);
  useEffect(() => {
    if (q.data) {
      const m = q.data.mailbox;
      setWork({
        enabled: m.enabled,
        on_busy: m.on_busy,
        on_no_answer: m.on_no_answer,
        on_unreachable: m.on_unreachable,
      });
    }
  }, [q.data]);
  const refresh = () =>
    void qc.invalidateQueries({ queryKey: ["voicemail", imsi] });

  const save = useMutation({
    mutationFn: (c: Conditions) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/voicemail", {
          params: { path: { imsi } },
          body: c,
        }),
      ),
    onSuccess: () => {
      toast.success("Mailbox saved");
      refresh();
    },
  });
  const [pinOpen, setPinOpen] = useState(false);
  const [pin, setPin] = useState("");
  const [shownPIN, setShownPIN] = useState("");
  const setPIN = useMutation({
    mutationFn: (b: { action: "set" | "generate" | "clear"; pin?: string }) =>
      unwrap(
        api.POST("/subscribers/{imsi}/voicemail/pin", {
          params: { path: { imsi } },
          body: b,
        }),
      ),
    onSuccess: (r, b) => {
      setPin("");
      setPinOpen(false);
      if (b.action === "generate" && r.pin) setShownPIN(r.pin);
      else toast.success(b.action === "clear" ? "PIN removed" : "PIN set");
      refresh();
    },
  });
  const mwi = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/subscribers/{imsi}/voicemail/mwi", {
          params: { path: { imsi } },
        }),
      ),
    onSuccess: (r) => {
      toast.success(
        `Indication sent: ${r.notified ?? 0} NOTIFY${r.notified === 1 ? "" : "s"}${r.sms ? ", SMS" : ""}`,
      );
      refresh();
    },
  });
  const [del, setDel] = useState<Message | null>(null);
  const remove = useMutation({
    mutationFn: (m: Message) =>
      unwrap(
        api.DELETE("/subscribers/{imsi}/voicemail/messages/{folder}/{id}", {
          params: {
            path: {
              imsi,
              folder: m.folder as "INBOX",
              id: m.id,
            },
          },
        }),
      ),
    onSuccess: () => {
      toast.success("Message deleted");
      setDel(null);
      refresh();
    },
  });

  if (q.isLoading || !work) return <Spinner />;
  if (q.error) return <ErrorBox error={q.error} />;
  const st = q.data as MailboxState;
  const m = st.mailbox;
  const dirty =
    work.enabled !== m.enabled ||
    work.on_busy !== m.on_busy ||
    work.on_no_answer !== m.on_no_answer ||
    work.on_unreachable !== m.on_unreachable ||
    !st.exists;
  const preset = work.on_busy && !work.on_no_answer && work.on_unreachable;
  const locked = m.locked_until && new Date(m.locked_until) > new Date();

  return (
    <div className="space-y-4">
      {!st.site_enabled && (
        <Callout tone="warn" title="Voicemail is off on this site">
          Turn it on in{" "}
          <Link to="/mmtel" className="underline">
            MMTel services → Voicemail
          </Link>{" "}
          and deploy. You can set the mailbox up now.
        </Callout>
      )}
      <Card>
        <CardHeader
          title="Mailbox"
          description={`Mailbox ${m.msisdn || "—"}. The subscriber listens by calling ${st.pilot}${m.has_pin ? "" : " from their own phone (no PIN set: other phones cannot open it)"}.`}
          actions={
            <Switch
              checked={work.enabled}
              disabled={!writable}
              onCheckedChange={(v) => setWork({ ...work, enabled: v })}
              label="Mailbox"
            />
          }
        />
        <div className="px-4 py-3">
          <div className="mb-2 text-[13px] font-medium">
            Calls that go to voicemail
          </div>
          <div className="grid gap-2 md:grid-cols-3">
            {(
              [
                ["on_busy", "Busy", "Busy, declined, or Do Not Disturb"],
                [
                  "on_no_answer",
                  "No answer",
                  "After the subscriber's no-reply time",
                ],
                [
                  "on_unreachable",
                  "Not reachable",
                  "Phone off, out of coverage or not registered",
                ],
              ] as const
            ).map(([k, label, hint]) => (
              <label
                key={k}
                className="flex items-start gap-2 rounded-md border border-line px-3 py-2"
              >
                <Switch
                  checked={work[k]}
                  disabled={!writable}
                  onCheckedChange={(v) => setWork({ ...work, [k]: v })}
                  label={label}
                />
                <span>
                  <span className="block text-[13px] font-medium">{label}</span>
                  <span className="block text-[12px] text-fg-muted">
                    {hint}
                  </span>
                </span>
              </label>
            ))}
          </div>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant={preset ? "primary" : "secondary"}
              disabled={!writable}
              onClick={() =>
                setWork({
                  ...work,
                  on_busy: true,
                  on_no_answer: false,
                  on_unreachable: true,
                })
              }
            >
              Leave no-answer to the phone
            </Button>
            <span className="text-[12px] text-fg-muted">
              For iPhones with Live Voicemail (iOS 17+), which answer unanswered
              calls themselves while reachable. A forward the subscriber set for
              a condition always wins over voicemail.
            </span>
          </div>
        </div>
        {writable && (
          <div className="flex justify-end gap-2 border-t border-line px-4 py-2.5">
            <Button
              variant="primary"
              size="sm"
              disabled={!dirty}
              loading={save.isPending}
              onClick={() => save.mutate(work)}
            >
              <Save className="size-3.5" /> Save mailbox
            </Button>
          </div>
        )}
        <ErrorBox error={save.error} className="mx-4 mb-3" />
      </Card>

      {st.exists && (
        <Card>
          <CardHeader
            title="PIN and message waiting"
            actions={
              writable && (
                <>
                  <Button size="sm" onClick={() => setPinOpen((v) => !v)}>
                    <KeyRound className="size-3.5" /> PIN
                  </Button>
                  <Button
                    size="sm"
                    loading={mwi.isPending}
                    disabled={!st.site_enabled}
                    onClick={() => mwi.mutate()}
                  >
                    <BellRing className="size-3.5" /> Send indication again
                  </Button>
                </>
              )
            }
          />
          <div className="grid gap-x-6 gap-y-1.5 px-4 py-3 text-[13px] md:grid-cols-2">
            <div>
              <span className="text-fg-muted">New messages: </span>
              <b>{m.new + m.urgent}</b>
              {m.urgent > 0 && (
                <span className="text-fg-muted"> ({m.urgent} urgent)</span>
              )}
              <span className="text-fg-muted"> · heard: </span>
              <b>{m.old}</b>
            </div>
            <div>
              <span className="text-fg-muted">PIN: </span>
              {m.has_pin
                ? `set ${fmtRelative(m.pin_set_at)}`
                : "none (own phone only)"}
              {locked && (
                <Badge tone="warn" className="ml-2">
                  locked until {fmtTime(m.locked_until)}
                </Badge>
              )}
            </div>
            <div>
              <span className="text-fg-muted">SIP subscriptions: </span>
              {st.mwi_sip
                ? st.subscriptions.length === 0
                  ? "none (the phone has not subscribed)"
                  : st.subscriptions
                      .map(
                        (s) =>
                          `${s.identity}${s.user_agent ? ` (${s.user_agent})` : ""}`,
                      )
                      .join(", ")
                : "off on this site"}
            </div>
            <div>
              <span className="text-fg-muted">SMS indication: </span>
              {st.mwi_sms
                ? m.sms_at
                  ? `last sent ${fmtRelative(m.sms_at)} (${m.sms_new ?? 0} new)`
                  : "not sent yet"
                : "off on this site"}
            </div>
            <div>
              <span className="text-fg-muted">Greetings recorded: </span>
              {st.greetings.length
                ? st.greetings.map((g) => greetingLabel[g] ?? g).join(", ")
                : "none (Asterisk's standard greeting says the number)"}
            </div>
          </div>
          {pinOpen && (
            <div className="flex flex-wrap items-end gap-2 border-t border-line px-4 py-3">
              <Field
                label="New PIN"
                hint={`${st.pin_min}–10 digits; not one digit repeated or a run`}
              >
                <Input
                  inputMode="numeric"
                  autoComplete="off"
                  value={pin}
                  onChange={(e) => setPin(e.target.value.replace(/\D/g, ""))}
                  className="mono w-36"
                />
              </Field>
              <Button
                size="sm"
                variant="primary"
                disabled={pin.length < st.pin_min}
                loading={setPIN.isPending}
                onClick={() => setPIN.mutate({ action: "set", pin })}
              >
                Set PIN
              </Button>
              <Button
                size="sm"
                onClick={() => setPIN.mutate({ action: "generate" })}
              >
                Generate
              </Button>
              {m.has_pin && (
                <Button
                  size="sm"
                  onClick={() => setPIN.mutate({ action: "clear" })}
                >
                  Remove PIN
                </Button>
              )}
              <ErrorBox error={setPIN.error} className="w-full" />
            </div>
          )}
          {shownPIN && (
            <div className="border-t border-line px-4 py-3">
              <Callout tone="info" title="The new PIN (shown only now)">
                <span className="mono text-base">{shownPIN}</span>{" "}
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => setShownPIN("")}
                >
                  Done
                </Button>
              </Callout>
            </div>
          )}
          <ErrorBox error={mwi.error} className="mx-4 mb-3" />
        </Card>
      )}

      {st.exists && st.site_enabled && (
        <Card>
          <CardHeader
            title="Messages"
            description={
              content
                ? "Playing, downloading and deleting a message is recorded in the audit log."
                : "Who left a message, and the recordings, need the voicemail.content permission."
            }
          />
          {msgs.isLoading ? (
            <Spinner />
          ) : msgs.error ? (
            <ErrorBox error={msgs.error} className="m-4" />
          ) : !msgs.data?.messages.length ? (
            <Empty
              icon={<Voicemail className="size-6" />}
              title="No messages"
            />
          ) : (
            <Table>
              <thead>
                <tr>
                  <Th>Left</Th>
                  <Th>Folder</Th>
                  <Th>Length</Th>
                  <Th>Caller</Th>
                  <Th className="w-[1%]" />
                </tr>
              </thead>
              <tbody>
                {msgs.data.messages.map((x) => (
                  <tr key={`${x.folder}/${x.id}`}>
                    <Td className="whitespace-nowrap">
                      {x.time
                        ? fmtTime(new Date(x.time * 1000).toISOString())
                        : "—"}
                    </Td>
                    <Td>
                      <Badge
                        tone={
                          x.folder === "INBOX" || x.folder === "Urgent"
                            ? "accent"
                            : "neutral"
                        }
                      >
                        {folderLabel[x.folder] ?? x.folder}
                      </Badge>
                    </Td>
                    <Td className="tabular-nums">{fmtDuration(x.duration)}</Td>
                    <Td className="mono text-[12px]">
                      {content ? x.caller_id || "—" : "hidden"}
                    </Td>
                    <Td>
                      {content && (
                        <div className="flex items-center gap-1">
                          <audio
                            controls
                            preload="none"
                            src={audioURL(imsi, x)}
                            className="h-8"
                          />
                          <a
                            href={audioURL(imsi, x, true)}
                            className="inline-flex size-8 items-center justify-center rounded-md text-fg-muted hover:bg-surface-3 hover:text-fg"
                            title="Download"
                          >
                            <Download className="size-4" />
                          </a>
                          <Button
                            size="icon"
                            variant="ghost"
                            title="Delete"
                            onClick={() => setDel(x)}
                          >
                            <Trash2 className="size-4" />
                          </Button>
                        </div>
                      )}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </Card>
      )}

      <Confirm
        open={!!del}
        onOpenChange={(v) => !v && setDel(null)}
        title="Delete this message?"
        confirmLabel="Delete"
        danger
        loading={remove.isPending}
        onConfirm={() => del && remove.mutate(del)}
      >
        The recording is deleted from the mailbox; the phone's message-waiting
        indication follows. This is recorded in the audit log.
        <ErrorBox error={remove.error} className="mt-2" />
      </Confirm>
    </div>
  );
}
