// Alerts (ADR-0042): where EasyIMS sends a message when something it
// watches fails or recovers. Channels are where messages go, rules say what
// raises one and how, History lists what was sent.
import { useEffect, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { BellRing, History, ListChecks, Pencil, Plus, Radio, Save, Send, Trash2, Undo2 } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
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
  PageActionBar,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import {
  CHANNEL_KINDS,
  channelError,
  channelSummary,
  inputFrom,
  kindLabel,
  newChannel,
  ruleError,
  ruleSummary,
  sameRules,
  secretLabel,
  securityPort,
  severityTone,
  stateLabel,
  stateTone,
  type AlertChannel,
  type AlertChannelInput,
  type AlertDelivery,
  type AlertRule,
  type ChannelKind,
} from "@/lib/alerts";
import { useLiveQuery } from "@/lib/live";

type TabKey = "channels" | "rules" | "history";

/** validateAlertsSearch: /alerts?tab=history opens a tab. */
export function validateAlertsSearch(s: Record<string, unknown>): { tab?: string } {
  return typeof s.tab === "string" ? { tab: s.tab } : {};
}

const tabs: { key: TabKey; title: string; icon: typeof Radio }[] = [
  { key: "channels", title: "Channels", icon: Radio },
  { key: "rules", title: "Rules", icon: ListChecks },
  { key: "history", title: "History", icon: History },
];

export function AlertsPage() {
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { tab?: string };
  const can = useCan();
  const writable = can("system.write");
  const tab: TabKey = tabs.some((t) => t.key === search.tab) ? (search.tab as TabKey) : "channels";
  const setTab = (k: TabKey) => void navigate({ to: "/alerts", search: { tab: k }, replace: true });
  const channels = useQuery({
    queryKey: ["alerts", "channels"],
    queryFn: () => unwrap(api.GET("/alerts/channels")),
  });
  return (
    <Page wide>
      <PageHeader
        icon={<BellRing className="size-4.5" />}
        title="Alerts"
        description="Get a message when something EasyIMS watches fails, and another when it recovers: an IMS function or a Diameter peer is down, a backup or the scheduled test call failed, phones dropped off, a component keeps crashing. Channels are where messages go; rules say what raises one."
      />
      <div className="mb-4 flex justify-center">
        <Segmented<TabKey>
          value={tab}
          onChange={setTab}
          options={tabs.map((t) => {
            const Icon = t.icon;
            return {
              value: t.key,
              label: (
                <>
                  <Icon className="size-3.5" /> {t.title}
                </>
              ),
            };
          })}
        />
      </div>
      <ErrorBox error={channels.error} className="mb-4" />
      {channels.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Loading…
        </Card>
      )}
      {channels.data && tab === "channels" && <ChannelsTab channels={channels.data} writable={writable} />}
      {channels.data && tab === "rules" && <RulesTab channels={channels.data} writable={writable} />}
      {channels.data && tab === "history" && <HistoryTab />}
    </Page>
  );
}

/* ---------- Channels ---------- */

function ChannelsTab({ channels, writable }: { channels: AlertChannel[]; writable: boolean }) {
  const qc = useQueryClient();
  const [edit, setEdit] = useState<AlertChannelInput | null>(null);
  const [editing, setEditing] = useState<AlertChannel | null>(null);
  const [del, setDel] = useState<AlertChannel | null>(null);
  const [results, setResults] = useState<Record<string, AlertDelivery>>({});
  const test = useMutation({
    mutationFn: (c: AlertChannel) =>
      unwrap(api.POST("/alerts/channels/{id}/test", { params: { path: { id: c.id } } })),
    onSuccess: (r, c) => {
      setResults((m) => ({ ...m, [c.id]: r }));
      if (r.ok) toast.success(`Test message sent through ${c.name}`);
      else toast.error(`The test through ${c.name} failed: ${r.error}`);
      void qc.invalidateQueries({ queryKey: ["alerts", "history"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const remove = useMutation({
    mutationFn: (c: AlertChannel) => unwrap(api.DELETE("/alerts/channels/{id}", { params: { path: { id: c.id } } })),
    onSuccess: () => {
      toast.success("Channel deleted");
      setDel(null);
      void qc.invalidateQueries({ queryKey: ["alerts"] });
    },
    onError: (e) => toast.error(e.message),
  });
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Channels"
          actions={
            writable && (
              <AddMenu
                onPick={(k) => {
                  setEditing(null);
                  setEdit(newChannel(k));
                }}
              />
            )
          }
        />
        {channels.length === 0 ? (
          <Empty title="No channel yet">Alerts are recorded in the history, but nothing is sent until you add a channel.</Empty>
        ) : (
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>Name</Th>
                  <Th>Type</Th>
                  <Th>Sends to</Th>
                  <Th>State</Th>
                  <Th>Last test</Th>
                  <Th />
                </tr>
              </thead>
              <tbody>
                {channels.map((c) => {
                  const r = results[c.id];
                  return (
                    <tr key={c.id}>
                      <Td className="font-medium">{c.name}</Td>
                      <Td>{kindLabel(c.type)}</Td>
                      <Td className="text-fg-muted">{channelSummary(c)}</Td>
                      <Td>
                        <div className="flex flex-wrap gap-1">
                          <Badge tone={c.enabled ? "ok" : "neutral"}>{c.enabled ? "enabled" : "disabled"}</Badge>
                          {c.secret_set && <Badge>secret stored</Badge>}
                        </div>
                      </Td>
                      <Td className="text-[12px]">
                        {r ? (
                          r.ok ? (
                            <span className="text-ok">delivered</span>
                          ) : (
                            <span className="text-err">{r.error}</span>
                          )
                        ) : (
                          <span className="text-fg-subtle">not tested</span>
                        )}
                      </Td>
                      <Td>
                        {writable && (
                          <div className="flex justify-end gap-1.5">
                            <Button
                              size="sm"
                              loading={test.isPending && test.variables?.id === c.id}
                              onClick={() => test.mutate(c)}
                              title="Send a test message through this channel now"
                            >
                              <Send className="size-3.5" /> Send test
                            </Button>
                            <Button
                              size="sm"
                              onClick={() => {
                                setEditing(c);
                                setEdit(inputFrom(c));
                              }}
                            >
                              <Pencil className="size-3.5" /> Edit
                            </Button>
                            <Button size="sm" variant="ghost" onClick={() => setDel(c)} aria-label={`Delete ${c.name}`}>
                              <Trash2 className="size-3.5" />
                            </Button>
                          </div>
                        )}
                      </Td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          </div>
        )}
      </Card>
      <Callout tone="info" title="Secrets stay write-only">
        Passwords, webhook URLs and bot tokens are stored encrypted and never shown again: to change one, enter a new
        value; leave the field empty to keep the stored one.
      </Callout>
      {edit && (
        <ChannelDialog
          form={edit}
          existing={editing}
          onClose={() => setEdit(null)}
          onSaved={() => {
            setEdit(null);
            void qc.invalidateQueries({ queryKey: ["alerts"] });
          }}
        />
      )}
      <Confirm
        open={!!del}
        onOpenChange={(v) => !v && setDel(null)}
        title="Delete this channel?"
        confirmLabel="Delete"
        danger
        loading={remove.isPending}
        onConfirm={() => del && remove.mutate(del)}
      >
        {del?.name} and its stored secret are removed. Rules that named only this channel then send to every enabled
        channel.
      </Confirm>
    </div>
  );
}

function AddMenu({ onPick }: { onPick: (k: ChannelKind) => void }) {
  const [k, setK] = useState<ChannelKind>("email");
  return (
    <div className="flex items-center gap-2">
      <Select value={k} onChange={(e) => setK(e.target.value as ChannelKind)} aria-label="Channel type" className="h-7.5 text-xs">
        {CHANNEL_KINDS.map((x) => (
          <option key={x} value={x}>
            {kindLabel(x)}
          </option>
        ))}
      </Select>
      <Button variant="primary" size="sm" onClick={() => onPick(k)}>
        <Plus className="size-3.5" /> Add channel
      </Button>
    </div>
  );
}

function ChannelDialog({
  form,
  existing,
  onClose,
  onSaved,
}: {
  form: AlertChannelInput;
  existing: AlertChannel | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [c, setC] = useState<AlertChannelInput>(form);
  const [toText, setToText] = useState((form.to ?? []).join(", "));
  const set = (p: Partial<AlertChannelInput>) => setC((x) => ({ ...x, ...p }));
  const body: AlertChannelInput = {
    ...c,
    to: toText
      .split(/[,\s;]+/)
      .map((s) => s.trim())
      .filter(Boolean),
  };
  const problem = channelError(body, !!existing?.secret_set);
  const save = useMutation({
    mutationFn: () =>
      existing
        ? unwrap(api.PUT("/alerts/channels/{id}", { params: { path: { id: existing.id } }, body }))
        : unwrap(api.POST("/alerts/channels", { body })),
    onSuccess: () => {
      toast.success(existing ? "Channel saved" : "Channel added");
      onSaved();
    },
  });
  const kind = c.type;
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={`${existing ? "Edit" : "Add"} ${kindLabel(kind)} channel`}
      description="Save it, then use Send test to check that a message arrives."
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" loading={save.isPending} disabled={!!problem} title={problem} onClick={() => save.mutate()}>
            <Save className="size-3.5" /> Save
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <ErrorBox error={save.error} />
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Name">
            <Input value={c.name} onChange={(e) => set({ name: e.target.value })} placeholder="On-call" maxLength={64} />
          </Field>
          <Field label="Enabled" hint="A disabled channel receives no alerts; a test can still be sent.">
            <div className="flex h-8.5 items-center">
              <Switch checked={c.enabled} onCheckedChange={(v) => set({ enabled: v })} label="Enabled" />
            </div>
          </Field>
        </div>
        {kind === "email" && (
          <>
            <div className="grid gap-3 sm:grid-cols-3">
              <Field label="SMTP server">
                <Input value={c.host ?? ""} onChange={(e) => set({ host: e.target.value })} placeholder="smtp.example.net" />
              </Field>
              <Field label="Security" hint="STARTTLS upgrades the connection; TLS is encrypted from the start.">
                <Select
                  value={c.security ?? "starttls"}
                  onChange={(e) => set({ security: e.target.value as "starttls" | "tls" | "none", port: securityPort(e.target.value) })}
                >
                  <option value="starttls">STARTTLS</option>
                  <option value="tls">TLS</option>
                  <option value="none">None (unencrypted)</option>
                </Select>
              </Field>
              <Field label="Port">
                <Input type="number" min={1} max={65535} value={c.port ?? ""} onChange={(e) => set({ port: Number(e.target.value) })} />
              </Field>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Username" hint="Leave empty when the server needs no sign-in.">
                <Input value={c.username ?? ""} onChange={(e) => set({ username: e.target.value })} autoComplete="off" />
              </Field>
              <SecretField c={c} existing={existing} set={set} />
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="From">
                <Input value={c.from ?? ""} onChange={(e) => set({ from: e.target.value })} placeholder="EasyIMS <alerts@example.net>" />
              </Field>
              <Field label="To" hint="One or more addresses, separated by commas.">
                <Input value={toText} onChange={(e) => setToText(e.target.value)} placeholder="ops@example.net" />
              </Field>
            </div>
            <label className="flex items-center gap-2 text-[13px]">
              <Switch checked={!!c.skip_verify} onCheckedChange={(v) => set({ skip_verify: v })} label="Skip the certificate check" />
              Skip the server certificate check (self-signed servers only)
            </label>
          </>
        )}
        {(kind === "webhook" || kind === "slack") && (
          <>
            <SecretField c={c} existing={existing} set={set} />
            <p className="text-xs text-fg-muted">
              {kind === "slack"
                ? "Messages are posted as {\"text\": ...} to the incoming webhook."
                : "Each alert is a JSON POST with source, title, message, severity, state (firing, reminder, resolved, event, test), rule, key and time."}
            </p>
          </>
        )}
        {kind === "ntfy" && (
          <>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Server" hint="Your own ntfy server, or https://ntfy.sh.">
                <Input value={c.server ?? ""} onChange={(e) => set({ server: e.target.value })} />
              </Field>
              <Field label="Topic" hint="Anyone who knows a topic on a public server can read it: pick a long, random one.">
                <Input value={c.topic ?? ""} onChange={(e) => set({ topic: e.target.value })} />
              </Field>
            </div>
            <SecretField c={c} existing={existing} set={set} />
          </>
        )}
        {kind === "telegram" && (
          <>
            <Field label="Chat ID" hint="A number (groups are negative) or @channelname. Message the bot first so it may write to you.">
              <Input value={c.chat_id ?? ""} onChange={(e) => set({ chat_id: e.target.value })} placeholder="-1001234567890" />
            </Field>
            <SecretField c={c} existing={existing} set={set} />
          </>
        )}
        {problem && <p className="text-xs text-fg-muted">{problem}</p>}
      </div>
    </Dialog>
  );
}

function SecretField({
  c,
  existing,
  set,
}: {
  c: AlertChannelInput;
  existing: AlertChannel | null;
  set: (p: Partial<AlertChannelInput>) => void;
}) {
  const stored = !!existing?.secret_set;
  return (
    <Field
      label={secretLabel(c.type)}
      hint={stored ? "A value is stored and never shown. Leave empty to keep it, or enter a new one." : "Stored encrypted; never shown again."}
    >
      <Input
        type="password"
        autoComplete="new-password"
        value={c.secret ?? ""}
        onChange={(e) => set({ secret: e.target.value })}
        placeholder={stored ? "stored" : ""}
      />
    </Field>
  );
}

/* ---------- Rules ---------- */

const intOr0 = (v: string) => {
  const n = parseInt(v, 10);
  return Number.isNaN(n) ? 0 : n;
};

function RulesTab({ channels, writable }: { channels: AlertChannel[]; writable: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["alerts", "rules"], queryFn: () => unwrap(api.GET("/alerts/rules")) });
  const [work, setWork] = useState<AlertRule[] | null>(null);
  useEffect(() => {
    if (q.data && work === null) setWork(q.data.rules);
  }, [q.data, work]);
  const saved = q.data?.rules ?? [];
  const dirty = work !== null && !sameRules(work, saved);
  const problems = (work ?? []).map(ruleError).filter(Boolean);
  const save = useMutation({
    mutationFn: (rules: AlertRule[]) =>
      unwrap(
        api.PUT("/alerts/rules", {
          body: {
            rules: rules.map((r) => ({
              id: r.id,
              enabled: r.enabled,
              severity: r.severity,
              hold_minutes: r.hold_minutes,
              repeat_minutes: r.repeat_minutes,
              notify_resolved: r.notify_resolved,
              channels: r.channels,
              threshold: r.threshold,
              window_minutes: r.window_minutes,
            })),
          },
        }),
      ),
    onSuccess: (r) => {
      toast.success("Rules saved");
      setWork(r.rules);
      void qc.invalidateQueries({ queryKey: ["alerts", "rules"] });
    },
  });
  if (q.isPending || work === null) {
    return q.error ? (
      <ErrorBox error={q.error} />
    ) : (
      <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
        <Spinner /> Loading…
      </Card>
    );
  }
  const patch = (id: string, p: Partial<AlertRule>) => setWork(work.map((r) => (r.id === id ? { ...r, ...p } : r)));
  return (
    <>
      {channels.filter((c) => c.enabled).length === 0 && (
        <Callout tone="warn" title="No enabled channel" className="mb-4">
          Rules still run and fill the history, but nothing is sent until a channel is added and enabled.
        </Callout>
      )}
      <ErrorBox error={save.error} className="mb-4" />
      <fieldset disabled={!writable} className="min-w-0 space-y-3">
        {work.map((r) => (
          <RuleCard key={r.id} r={r} channels={channels} patch={(p) => patch(r.id, p)} />
        ))}
      </fieldset>
      <PageActionBar>
        {!writable && <Badge>read-only</Badge>}
        {dirty && (
          <Badge tone="warn">
            <Dot tone="warn" /> unsaved changes
          </Badge>
        )}
        {problems.length > 0 && <Badge tone="err">{problems[0]}</Badge>}
        {writable && dirty && (
          <Button variant="ghost" size="sm" onClick={() => setWork(saved)} disabled={save.isPending}>
            <Undo2 className="size-3.5" /> Discard
          </Button>
        )}
        {writable && (
          <Button
            variant="primary"
            size="sm"
            disabled={!dirty || problems.length > 0}
            loading={save.isPending}
            onClick={() => save.mutate(work)}
            title="Alert rules take effect as soon as they are saved; there is nothing to deploy"
          >
            <Save className="size-3.5" /> Save
          </Button>
        )}
      </PageActionBar>
    </>
  );
}

function RuleCard({
  r,
  channels,
  patch,
}: {
  r: AlertRule;
  channels: AlertChannel[];
  patch: (p: Partial<AlertRule>) => void;
}) {
  const err = ruleError(r);
  const toggleChannel = (id: string) =>
    patch({ channels: r.channels.includes(id) ? r.channels.filter((x) => x !== id) : [...r.channels, id] });
  return (
    <Card>
      <div className="flex items-start gap-3 px-4 py-3">
        <div className="pt-0.5">
          <Switch checked={r.enabled} onCheckedChange={(v) => patch({ enabled: v })} label={`${r.title} enabled`} />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="text-sm font-semibold">{r.title}</h3>
            <Badge tone={severityTone(r.severity)}>{r.severity}</Badge>
          </div>
          <p className="text-[13px] text-fg-muted">{r.description}</p>
          <p className="mt-0.5 text-xs text-fg-subtle">{ruleSummary(r)}</p>
        </div>
      </div>
      {r.enabled && (
        <div className="space-y-3 border-t border-line px-4 py-3">
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Field label="Severity">
              <Select value={r.severity} onChange={(e) => patch({ severity: e.target.value as AlertRule["severity"] })}>
                <option value="info">Info</option>
                <option value="warning">Warning</option>
                <option value="critical">Critical</option>
              </Select>
            </Field>
            {!r.event && (
              <>
                <Field label="Hold-down (minutes)" hint="The condition must last this long before an alert is sent. 0 sends at once.">
                  <Input type="number" min={0} max={1440} value={r.hold_minutes} onChange={(e) => patch({ hold_minutes: intOr0(e.target.value) })} />
                </Field>
                <Field label="Repeat every (minutes)" hint="A reminder while the condition lasts. 0 sends none.">
                  <Input type="number" min={0} max={10080} value={r.repeat_minutes} onChange={(e) => patch({ repeat_minutes: intOr0(e.target.value) })} />
                </Field>
                <Field label="Resolved message">
                  <div className="flex h-8.5 items-center gap-2 text-[13px]">
                    <Switch checked={r.notify_resolved} onCheckedChange={(v) => patch({ notify_resolved: v })} label="Send a resolved message" />
                    {r.notify_resolved ? "Send one when it clears" : "Don't"}
                  </div>
                </Field>
              </>
            )}
            {r.threshold_label && (
              <Field label={r.threshold_label}>
                <Input type="number" min={1} value={r.threshold ?? 0} onChange={(e) => patch({ threshold: intOr0(e.target.value) })} />
              </Field>
            )}
            {r.window_label && (
              <Field label={r.window_label}>
                <Input type="number" min={1} max={1440} value={r.window_minutes ?? 0} onChange={(e) => patch({ window_minutes: intOr0(e.target.value) })} />
              </Field>
            )}
          </div>
          {err && <p className="text-xs text-err">{err}</p>}
          <Field label="Send to" hint="Tick none to send to every enabled channel.">
            <div className="flex flex-wrap gap-x-4 gap-y-1.5">
              {channels.length === 0 && <span className="text-xs text-fg-subtle">No channels yet.</span>}
              {channels.map((c) => (
                <label key={c.id} className="flex items-center gap-1.5 text-[13px]">
                  <input type="checkbox" checked={r.channels.includes(c.id)} onChange={() => toggleChannel(c.id)} />
                  {c.name}
                  {!c.enabled && <span className="text-xs text-fg-subtle">(disabled)</span>}
                </label>
              ))}
            </div>
          </Field>
        </div>
      )}
    </Card>
  );
}

/* ---------- History ---------- */

const PAGE = 25;

function HistoryTab() {
  const [state, setState] = useState("");
  const [failed, setFailed] = useState(false);
  const [offset, setOffset] = useState(0);
  const active = useLiveQuery({
    topic: "status:alerts",
    queryKey: ["alerts", "active"],
    queryFn: () => unwrap(api.GET("/alerts/active")),
    refetchInterval: 5000,
  });
  const hist = useQuery({
    queryKey: ["alerts", "history", state, failed, offset],
    queryFn: () =>
      unwrap(
        api.GET("/alerts/history", {
          params: { query: { limit: PAGE, offset, state: state as "firing", failed } },
        }),
      ),
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });
  const total = hist.data?.total ?? 0;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader title="Active now" />
        <ErrorBox error={active.error} className="m-3" />
        {active.data && active.data.length === 0 ? (
          <div className="px-4 py-3 text-[13px] text-fg-muted">Nothing is wrong that an enabled rule watches.</div>
        ) : (
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>Alert</Th>
                  <Th>Rule</Th>
                  <Th>Severity</Th>
                  <Th>Since</Th>
                  <Th>State</Th>
                </tr>
              </thead>
              <tbody>
                {(active.data ?? []).map((a) => (
                  <tr key={a.rule + a.key}>
                    <Td>
                      <div className="font-medium">{a.title}</div>
                      <div className="text-xs text-fg-muted">{a.detail}</div>
                    </Td>
                    <Td>{a.rule_title}</Td>
                    <Td>
                      <Badge tone={severityTone(a.severity)}>{a.severity}</Badge>
                    </Td>
                    <Td className="whitespace-nowrap text-[12px]">{fmtTime(a.since)}</Td>
                    <Td>{a.firing ? <Badge tone="err">firing</Badge> : <Badge tone="warn">waiting out the hold-down</Badge>}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        )}
      </Card>
      <Card>
        <CardHeader
          title="Sent alerts"
          actions={
            <div className="flex items-center gap-3">
              <Select
                value={state}
                onChange={(e) => {
                  setState(e.target.value);
                  setOffset(0);
                }}
                aria-label="Kind of message"
                className="h-7.5 text-xs"
              >
                <option value="">All messages</option>
                <option value="firing">Firing</option>
                <option value="reminder">Reminders</option>
                <option value="resolved">Resolved</option>
                <option value="event">Events</option>
                <option value="test">Tests</option>
              </Select>
              <label className="flex items-center gap-1.5 text-xs">
                <input
                  type="checkbox"
                  checked={failed}
                  onChange={(e) => {
                    setFailed(e.target.checked);
                    setOffset(0);
                  }}
                />
                Failed deliveries only
              </label>
            </div>
          }
        />
        <ErrorBox error={hist.error} className="m-3" />
        {hist.data && hist.data.items.length === 0 ? (
          <Empty title="Nothing sent yet">Alerts, resolved messages and channel tests appear here, one line per channel.</Empty>
        ) : (
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>When</Th>
                  <Th>What</Th>
                  <Th>Channel</Th>
                  <Th>Result</Th>
                </tr>
              </thead>
              <tbody>
                {(hist.data?.items ?? []).map((e) => (
                  <tr key={e.id}>
                    <Td className="whitespace-nowrap text-[12px]">{fmtTime(e.at)}</Td>
                    <Td>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge tone={stateTone(e.state)}>{stateLabel(e.state)}</Badge>
                        <Badge tone={severityTone(e.severity)}>{e.severity}</Badge>
                        <span className="font-medium">{e.title}</span>
                      </div>
                      {e.detail && <div className="mt-0.5 text-xs text-fg-muted">{e.detail}</div>}
                    </Td>
                    <Td>
                      {e.channel_name ? (
                        <>
                          {e.channel_name} <span className="text-xs text-fg-subtle">({e.channel_type})</span>
                        </>
                      ) : (
                        <span className="text-fg-subtle">none</span>
                      )}
                    </Td>
                    <Td>
                      {e.ok ? <Badge tone="ok">delivered</Badge> : <span className="text-[12px] text-err">{e.error || "failed"}</span>}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        )}
        {total > PAGE && (
          <div className="flex items-center justify-between border-t border-line px-4 py-2 text-xs text-fg-muted">
            <span>
              {offset + 1} to {Math.min(offset + PAGE, total)} of {total}
            </span>
            <div className="flex gap-2">
              <Button size="sm" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>
                Newer
              </Button>
              <Button size="sm" disabled={offset + PAGE >= total} onClick={() => setOffset(offset + PAGE)}>
                Older
              </Button>
            </div>
          </div>
        )}
      </Card>
    </div>
  );
}
