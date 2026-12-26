import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { toast } from "sonner";
import {
  CalendarClock,
  CheckCircle2,
  Download,
  Fingerprint,
  KeyRound,
  MoreHorizontal,
  Pencil,
  PlugZap,
  Play,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  XCircle,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtBytes, fmtRelative, fmtTime } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Textarea,
  Th,
} from "@/components/ui";
import { CopyButton } from "@/components/apidocs/common";
import {
  emptyPassphrase,
  NewPassphraseFields,
  passphraseProblem,
} from "./common";
import { withBase } from "@/lib/env";
import { useLiveQuery } from "@/lib/live";

type Settings = Schemas["BackupScheduleSettings"];
type Entry = Schemas["ScheduleEntry"];
type Target = Schemas["BackupTarget"];
type TargetInput = Schemas["BackupTargetInput"];
type Status = Schemas["BackupStatus"];
type KindStatus = Schemas["BackupKindStatus"];
type Run = Schemas["BackupRun"];
type Kind = "full" | "subscribers";

const kindLabel: Record<Kind, string> = {
  full: "Full backup",
  subscribers: "Subscriber backup",
};
const weekdays = [
  "Sunday",
  "Monday",
  "Tuesday",
  "Wednesday",
  "Thursday",
  "Friday",
  "Saturday",
];
const typeLabel: Record<string, string> = {
  sftp: "SFTP",
  s3: "S3-compatible",
  path: "Local or mounted path",
};

const statusKey = ["backup-status"] as const;
const scheduleKey = ["backup-schedule"] as const;
const targetsKey = ["backup-targets"] as const;
const runsKey = ["backup-runs"] as const;

/**
 * ScheduledBackups is the Backup & restore tab's schedule section
 * (ADR-0034): status, schedules and encryption, targets, recent runs.
 */
export function ScheduledBackups() {
  return (
    <div className="space-y-5">
      <StatusCard />
      <ScheduleCard />
      <TargetsCard />
      <RunsCard />
    </div>
  );
}

/* ---------- status ---------- */

function StatusCard() {
  const qc = useQueryClient();
  const q = useLiveQuery({
    topic: "status:backup",
    queryKey: statusKey,
    queryFn: () => unwrap(api.GET("/backup/status")),
    refetchInterval: 5000,
  });
  const [jobs, setJobs] = useState<Partial<Record<Kind, number>>>({});
  const run = useMutation({
    mutationFn: (kind: Kind) =>
      unwrap(api.POST("/backup/schedule/run", { body: { kind } })),
    onSuccess: (r, kind) => {
      setJobs((j) => ({ ...j, [kind]: r.job_id }));
      void qc.invalidateQueries({ queryKey: statusKey });
      toast.success(`${kindLabel[kind]} started (job ${r.job_id})`);
    },
  });
  const st: Status | undefined = q.data;
  return (
    <Card>
      <CardHeader
        title="Scheduled backups"
        description={
          st
            ? `Schedules run at the host's local time (${st.timezone}). A failed upload or a missing backup shows here, on the Overview and on the Health page.`
            : "Backups made on a schedule, and copied off this host."
        }
      />
      <div className="space-y-3 px-4 py-4">
        <ErrorBox error={q.error ?? run.error} />
        {!st ? (
          <Spinner />
        ) : (
          <>
            {st.problems.length > 0 && (
              <Callout tone="warn" title="Needs attention">
                <ul className="list-disc space-y-1 pl-4">
                  {st.problems.map((p) => (
                    <li key={p}>{p}</li>
                  ))}
                </ul>
              </Callout>
            )}
            <div className="grid gap-3 md:grid-cols-2">
              {st.kinds.map((k) => (
                <KindCard
                  key={k.kind}
                  k={k}
                  job={jobs[k.kind as Kind]}
                  running={run.isPending && run.variables === k.kind}
                  onRun={() => run.mutate(k.kind as Kind)}
                />
              ))}
            </div>
          </>
        )}
      </div>
    </Card>
  );
}

function KindCard({
  k,
  job,
  running,
  onRun,
}: {
  k: KindStatus;
  job?: number;
  running: boolean;
  onRun: () => void;
}) {
  const last = k.last_run;
  const good = k.last_good;
  return (
    <div className="rounded-md border border-line p-3 text-[13px]">
      <div className="flex items-center gap-2">
        <span className="font-medium">{kindLabel[k.kind as Kind]}</span>
        {k.running ? (
          <Badge tone="info">running</Badge>
        ) : !k.enabled ? (
          <Badge>no schedule</Badge>
        ) : k.stale || k.problems.length > 0 ? (
          <Badge tone="warn">needs attention</Badge>
        ) : (
          <Badge tone="ok">scheduled</Badge>
        )}
        <Button
          size="sm"
          className="ml-auto"
          loading={running}
          disabled={k.running}
          onClick={onRun}
        >
          <Play className="size-3.5" /> Run now
        </Button>
      </div>
      <dl className="mt-2 grid grid-cols-[110px_1fr] gap-y-1">
        <dt className="text-fg-muted">Last good</dt>
        <dd>
          {good?.finished ? (
            <>
              {fmtTime(good.finished)}{" "}
              <span className="text-fg-subtle">
                ({fmtRelative(good.finished)}
                {good.name ? `, ${good.name}` : ""})
              </span>
            </>
          ) : (
            "never"
          )}
        </dd>
        <dt className="text-fg-muted">Last run</dt>
        <dd>
          {last?.finished ? (
            <span className="inline-flex flex-wrap items-center gap-1.5">
              {last.ok ? (
                <CheckCircle2 className="size-3.5 text-ok" />
              ) : (
                <XCircle className="size-3.5 text-err" />
              )}
              {fmtTime(last.finished)} ·{" "}
              {last.trigger === "schedule" ? "schedule" : "run now"}
              {last.job_id ? (
                <Link
                  to="/jobs/$id"
                  params={{ id: String(last.job_id) }}
                  className="text-accent hover:underline"
                >
                  job {last.job_id}
                </Link>
              ) : null}
            </span>
          ) : last ? (
            "running…"
          ) : (
            "never"
          )}
        </dd>
        <dt className="text-fg-muted">Next run</dt>
        <dd>{k.next_run ? fmtTime(k.next_run) : "—"}</dd>
      </dl>
      {last && !last.ok && last.error && (
        <p className="mt-2 text-xs text-err">{last.error}</p>
      )}
      {job && (
        <p className="mt-2 text-xs text-fg-muted">
          Started:{" "}
          <Link
            to="/jobs/$id"
            params={{ id: String(job) }}
            className="text-accent hover:underline"
          >
            job {job}
          </Link>
        </p>
      )}
    </div>
  );
}

/* ---------- schedules and encryption ---------- */

function ScheduleCard() {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: scheduleKey,
    queryFn: () => unwrap(api.GET("/backup/schedule")),
  });
  const targets = useQuery({
    queryKey: targetsKey,
    queryFn: () => unwrap(api.GET("/backup/targets")),
  });
  const [draft, setDraft] = useState<Settings>();
  const [pass, setPass] = useState(emptyPassphrase);
  const [changePass, setChangePass] = useState(false);
  const [keyDialog, setKeyDialog] = useState(false);
  useEffect(() => {
    if (q.data && !draft) setDraft(q.data);
  }, [q.data, draft]);
  const save = useMutation({
    mutationFn: (s: Settings) =>
      unwrap(api.PUT("/backup/schedule", { body: s })),
    onSuccess: (d) => {
      qc.setQueryData(scheduleKey, d);
      setDraft(d);
      setPass(emptyPassphrase);
      setChangePass(false);
      void qc.invalidateQueries({ queryKey: statusKey });
      toast.success("Schedules saved");
    },
  });
  if (!draft) return q.error ? <ErrorBox error={q.error} /> : null;
  const enc = draft.encryption;
  const anyEnabled = draft.full.enabled || draft.subscribers.enabled;
  const needPass =
    enc.mode === "passphrase" && (!enc.passphrase_set || changePass);
  const passBad = needPass && (changePass || anyEnabled) && !!passphraseProblem(pass);
  const ageBad = enc.mode === "age" && !(enc.recipient ?? "").trim().startsWith("age1");
  const setEntry = (kind: Kind, e: Entry) => setDraft({ ...draft, [kind]: e });
  const dirty =
    JSON.stringify(draft) !== JSON.stringify(q.data) || changePass;
  const submit = () => {
    const body: Settings = {
      ...draft,
      encryption: {
        ...enc,
        passphrase: needPass && pass.value ? pass.value : undefined,
      },
    };
    save.mutate(body);
  };
  return (
    <Card>
      <CardHeader
        title="Schedules and encryption"
        description="Each kind runs daily or weekly at a local time, is kept on this host (see Settings below) and is copied to the targets chosen. A schedule that is switched on never runs for a time that has already passed."
      />
      <div className="space-y-5 px-4 py-4">
        {(["full", "subscribers"] as Kind[]).map((kind) => (
          <ScheduleRow
            key={kind}
            kind={kind}
            entry={draft[kind]}
            targets={targets.data ?? []}
            onChange={(e) => setEntry(kind, e)}
          />
        ))}

        <div className="space-y-3 border-t border-line pt-4">
          <div>
            <p className="text-[13px] font-medium">Encryption</p>
            <p className="text-xs text-fg-subtle">
              Nobody is there to type a passphrase when a backup runs on its
              own, so choose how it is encrypted. Backups are standard age
              files either way.
            </p>
          </div>
          <Segmented
            value={enc.mode as "passphrase" | "age"}
            onChange={(m) =>
              setDraft({ ...draft, encryption: { ...enc, mode: m } })
            }
            options={[
              { value: "passphrase", label: "Stored passphrase" },
              { value: "age", label: "Age public key" },
            ]}
          />
          {enc.mode === "passphrase" ? (
            <div className="space-y-3">
              <p className="text-xs text-fg-muted">
                EasyIMS keeps the passphrase in its secret store (sealed with
                the host's key) and uses it to encrypt each scheduled backup.
                It can't be read back from the web UI or the API. Anyone who
                gets root on this host can read it, so for backups that must
                stay closed even then, use an age public key.
              </p>
              {enc.passphrase_set && !changePass ? (
                <div className="flex items-center gap-3 text-[13px]">
                  <Badge tone="ok">passphrase stored</Badge>
                  <Button size="sm" onClick={() => setChangePass(true)}>
                    Change it…
                  </Button>
                </div>
              ) : (
                <>
                  <NewPassphraseFields value={pass} onChange={setPass} />
                  {changePass && (
                    <Button size="sm" variant="ghost" onClick={() => { setChangePass(false); setPass(emptyPassphrase); }}>
                      Keep the stored passphrase
                    </Button>
                  )}
                </>
              )}
              <Callout tone="warn" title="Keep a copy of the passphrase">
                A restore on a new host (or after losing this one) needs it,
                and the stored copy is lost with this host. Write it down in a
                password manager now.
              </Callout>
            </div>
          ) : (
            <div className="space-y-3">
              <p className="text-xs text-fg-muted">
                The host keeps only the public key: it can make backups but
                can't open them. The matching identity file (the secret key)
                is what a restore needs, so keep it somewhere safe and away
                from this host.
              </p>
              <Field
                label="Age public key"
                hint="One key per line, starting with age1. Generate a pair here, or with “easyimsctl backup keygen” or the age-keygen tool."
              >
                <Textarea
                  className="mono text-[12.5px]"
                  rows={2}
                  spellCheck={false}
                  value={enc.recipient ?? ""}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      encryption: { ...enc, recipient: e.target.value },
                    })
                  }
                />
              </Field>
              <Button size="sm" onClick={() => setKeyDialog(true)}>
                <KeyRound className="size-3.5" /> Generate a key pair…
              </Button>
            </div>
          )}
        </div>
        <ErrorBox error={save.error} />
        <div className="flex items-center justify-end gap-3">
          {(passBad || ageBad) && anyEnabled && (
            <span className="text-xs text-fg-subtle">
              {ageBad
                ? "Enter an age public key (age1…)."
                : passphraseProblem(pass)}
            </span>
          )}
          <Button
            variant="primary"
            disabled={!dirty || (anyEnabled && (passBad || ageBad))}
            loading={save.isPending}
            onClick={submit}
          >
            Save
          </Button>
        </div>
      </div>
      {keyDialog && (
        <AgeKeyDialog
          onClose={() => setKeyDialog(false)}
          onUse={(recipient) => {
            setDraft({
              ...draft,
              encryption: { ...enc, mode: "age", recipient },
            });
            setKeyDialog(false);
          }}
        />
      )}
    </Card>
  );
}

function ScheduleRow({
  kind,
  entry,
  targets,
  onChange,
}: {
  kind: Kind;
  entry: Entry;
  targets: Target[];
  onChange: (e: Entry) => void;
}) {
  const set = (p: Partial<Entry>) => onChange({ ...entry, ...p });
  return (
    <div className="space-y-3">
      <div className="flex items-center gap-3">
        <Switch
          checked={entry.enabled}
          onCheckedChange={(v) => set({ enabled: v })}
          label={`Make ${kindLabel[kind].toLowerCase()}s on a schedule`}
        />
        <p className="text-[13px] font-medium">{kindLabel[kind]}</p>
        {kind === "subscribers" && (
          <span className="text-xs text-fg-subtle">
            holds every subscriber's SIM keys
          </span>
        )}
      </div>
      <div
        className={
          entry.enabled
            ? "grid gap-3 pl-11 sm:grid-cols-4"
            : "grid gap-3 pl-11 opacity-60 sm:grid-cols-4"
        }
      >
        <Field label="Repeat">
          <Select
            value={entry.frequency}
            onChange={(e) =>
              set({ frequency: e.target.value as Entry["frequency"] })
            }
          >
            <option value="daily">Daily</option>
            <option value="weekly">Weekly</option>
          </Select>
        </Field>
        {entry.frequency === "weekly" && (
          <Field label="On">
            <Select
              value={entry.weekday}
              onChange={(e) => set({ weekday: Number(e.target.value) })}
            >
              {weekdays.map((d, i) => (
                <option key={d} value={i}>
                  {d}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <Field label="At (host time)">
          <Input
            type="time"
            value={entry.time}
            onChange={(e) => set({ time: e.target.value })}
          />
        </Field>
        {kind === "full" && (
          <Field label="Call traces and job history">
            <div className="flex h-8.5 items-center gap-2">
              <Switch
                checked={entry.include_history}
                onCheckedChange={(v) => set({ include_history: v })}
                label="Include call traces and job history"
              />
              <span className="text-xs text-fg-subtle">
                {entry.include_history ? "included (larger)" : "left out"}
              </span>
            </div>
          </Field>
        )}
      </div>
      <div className="pl-11">
        <p className="mb-1 text-xs font-medium text-fg-muted">
          Copy to these targets
        </p>
        {targets.length === 0 ? (
          <p className="text-xs text-fg-subtle">
            No targets yet: backups stay on this host. Add one below.
          </p>
        ) : (
          <div className="flex flex-wrap gap-x-5 gap-y-1.5">
            {targets.map((t) => (
              <label key={t.id} className="flex items-center gap-2 text-[13px]">
                <input
                  type="checkbox"
                  className="accent-accent"
                  checked={entry.targets.includes(t.id)}
                  onChange={(e) =>
                    set({
                      targets: e.target.checked
                        ? [...entry.targets, t.id]
                        : entry.targets.filter((x) => x !== t.id),
                    })
                  }
                />
                {t.name}
                {!t.enabled && <Badge>disabled</Badge>}
              </label>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

function AgeKeyDialog({
  onClose,
  onUse,
}: {
  onClose: () => void;
  onUse: (recipient: string) => void;
}) {
  const gen = useMutation({
    mutationFn: () => unwrap(api.POST("/backup/schedule/age-key")),
  });
  const [saved, setSaved] = useState(false);
  const k = gen.data;
  const download = () => {
    if (!k) return;
    const url = URL.createObjectURL(
      new Blob([k.identity], { type: "text/plain" }),
    );
    const a = document.createElement("a");
    a.href = url;
    a.download = k.file_name;
    a.click();
    URL.revokeObjectURL(url);
  };
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Generate an age key pair"
      description="The secret half is shown once and is not kept on this host."
      wide
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          {!k ? (
            <Button variant="primary" loading={gen.isPending} onClick={() => gen.mutate()}>
              <KeyRound className="size-3.5" /> Generate
            </Button>
          ) : (
            <Button variant="primary" disabled={!saved} onClick={() => onUse(k.recipient)}>
              Use this public key
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-3">
        <ErrorBox error={gen.error} />
        {!k ? (
          <p className="text-[13px] text-fg-muted">
            A key pair lets this host encrypt backups without being able to open
            them. You keep the identity file; restoring a backup needs it.
          </p>
        ) : (
          <>
            <Field label="Public key (goes into the schedule)">
              <div className="flex items-center gap-2">
                <Input readOnly className="mono text-[12.5px]" value={k.recipient} />
                <CopyButton text={k.recipient} />
              </div>
            </Field>
            <Field
              label="Identity file (secret: keep it away from this host)"
              hint="Store it in a password manager or on offline media. Without it, backups made to this public key can't be opened by anyone."
            >
              <Textarea readOnly rows={4} className="mono text-[12px]" value={k.identity} />
            </Field>
            <div className="flex items-center gap-2">
              <Button size="sm" onClick={download}>
                <Download className="size-3.5" /> Download {k.file_name}
              </Button>
              <CopyButton text={k.identity} label="Copy the identity" />
            </div>
            <label className="flex items-start gap-2 text-[13px]">
              <input
                type="checkbox"
                className="mt-0.5 accent-accent"
                checked={saved}
                onChange={(e) => setSaved(e.target.checked)}
              />
              <span>
                I saved the identity file somewhere safe. It can't be shown
                again.
              </span>
            </label>
          </>
        )}
      </div>
    </Dialog>
  );
}

/* ---------- targets ---------- */

function TargetsCard() {
  const q = useQuery({
    queryKey: targetsKey,
    queryFn: () => unwrap(api.GET("/backup/targets")),
  });
  const [edit, setEdit] = useState<Target | "new" | null>(null);
  return (
    <Card>
      <CardHeader
        title="Targets"
        description="Where scheduled backups are copied. Every copy is verified by size and SHA-256 before it counts, and each target keeps only as many files as its retention says (only this host's backup files are ever deleted there)."
        actions={
          <Button size="sm" onClick={() => setEdit("new")}>
            <Plus className="size-3.5" /> Add a target
          </Button>
        }
      />
      <div className="p-0">
        <ErrorBox error={q.error} className="m-4" />
        {q.data && q.data.length === 0 ? (
          <Empty title="No targets">
            Scheduled backups stay on this host until you add an SFTP server, an
            S3-compatible bucket or a mounted folder.
          </Empty>
        ) : (
          <div className="divide-y divide-line">
            {q.data?.map((t) => (
              <TargetRow key={t.id} t={t} onEdit={() => setEdit(t)} />
            ))}
          </div>
        )}
      </div>
      {edit && (
        <TargetDialog
          target={edit === "new" ? undefined : edit}
          onClose={() => setEdit(null)}
        />
      )}
    </Card>
  );
}

function where(t: Target) {
  if (t.type === "sftp")
    return `${t.user}@${t.host}:${t.port || 22}/${(t.dir ?? "").replace(/^\//, "")}`;
  if (t.type === "s3")
    return `${t.endpoint} · ${t.bucket}${t.prefix ? "/" + t.prefix.replace(/^\/|\/$/g, "") : ""}`;
  return t.path ?? "";
}

function TargetRow({ t, onEdit }: { t: Target; onEdit: () => void }) {
  const qc = useQueryClient();
  const [hostKey, setHostKey] = useState(false);
  const [files, setFiles] = useState(false);
  const [del, setDel] = useState(false);
  const [rotate, setRotate] = useState(false);
  const test = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/backup/targets/{id}/test", { params: { path: { id: t.id } } }),
      ),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: targetsKey });
      if (r.ok) toast.success(r.message);
    },
  });
  const remove = useMutation({
    mutationFn: () =>
      unwrap(
        api.DELETE("/backup/targets/{id}", { params: { path: { id: t.id } } }),
      ),
    onSuccess: () => {
      setDel(false);
      void qc.invalidateQueries({ queryKey: targetsKey });
      void qc.invalidateQueries({ queryKey: scheduleKey });
    },
  });
  const rot = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/backup/targets/{id}/rotate-key", {
          params: { path: { id: t.id } },
        }),
      ),
    onSuccess: () => {
      setRotate(false);
      void qc.invalidateQueries({ queryKey: targetsKey });
    },
  });
  const needsKey = t.type === "sftp" && !t.host_key_fingerprint;
  const last = t.last_test;
  return (
    <div className="space-y-2 px-4 py-3 text-[13px]">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{t.name}</span>
        <Badge>{typeLabel[t.type]}</Badge>
        {!t.enabled && <Badge tone="warn">disabled</Badge>}
        <span className="mono truncate text-xs text-fg-muted">{where(t)}</span>
        <div className="ml-auto flex items-center gap-1.5">
          <Button
            size="sm"
            loading={test.isPending}
            disabled={needsKey}
            title={needsKey ? "Fetch and accept the host key first" : undefined}
            onClick={() => test.mutate()}
          >
            <PlugZap className="size-3.5" /> Test connection
          </Button>
          <Menu
            trigger={
              <Button size="icon" variant="ghost" aria-label="More actions">
                <MoreHorizontal className="size-4" />
              </Button>
            }
          >
            <MenuItem onSelect={onEdit}>
              <Pencil className="size-3.5" /> Edit
            </MenuItem>
            {t.type === "sftp" && (
              <MenuItem onSelect={() => setHostKey(true)}>
                <Fingerprint className="size-3.5" /> Fetch host key
              </MenuItem>
            )}
            {t.type === "sftp" && t.auth === "key" && (
              <MenuItem onSelect={() => setRotate(true)}>
                <KeyRound className="size-3.5" /> Rotate SSH key
              </MenuItem>
            )}
            <MenuItem onSelect={() => setFiles(true)}>
              <CalendarClock className="size-3.5" /> Backups on the target
            </MenuItem>
            <MenuSeparator />
            <MenuItem danger onSelect={() => setDel(true)}>
              <Trash2 className="size-3.5" /> Delete
            </MenuItem>
          </Menu>
        </div>
      </div>
      <p className="text-xs text-fg-subtle">
        Keeps {t.keep_full || "all"} full and {t.keep_subscribers || "all"}{" "}
        subscriber backups
        {t.type === "sftp" && t.host_key_fingerprint && (
          <>
            {" "}
            · host key <span className="mono">{t.host_key_fingerprint}</span>
          </>
        )}
      </p>
      {needsKey && (
        <Callout tone="warn" title="Host key not accepted yet">
          EasyIMS only connects to a server whose host key it pinned. Use More
          actions, Fetch host key, compare the fingerprint with the server's,
          and accept it.
        </Callout>
      )}
      {t.type === "sftp" && t.auth === "key" && t.authorized_keys_line && (
        <details className="text-xs">
          <summary className="cursor-pointer text-fg-muted">
            Public key to add to the account's authorized_keys
          </summary>
          <div className="mt-1.5 flex items-start gap-2">
            <pre className="mono flex-1 rounded-md border border-line bg-bg p-2 break-all whitespace-pre-wrap">
              {t.authorized_keys_line}
            </pre>
            <CopyButton text={t.authorized_keys_line} />
          </div>
        </details>
      )}
      {test.data && !test.data.ok && (
        <p className="text-xs text-err">Test failed: {test.data.message}</p>
      )}
      <ErrorBox error={test.error ?? remove.error ?? rot.error} />
      {last && !test.data && (
        <p className={last.ok ? "text-xs text-ok" : "text-xs text-err"}>
          Last test {fmtRelative(last.at)}: {last.ok ? "passed" : "failed"}.{" "}
          <span className="text-fg-muted">{last.message}</span>
        </p>
      )}
      {hostKey && <HostKeyDialog t={t} onClose={() => setHostKey(false)} />}
      {files && <FilesDialog t={t} onClose={() => setFiles(false)} />}
      <Confirm
        open={del}
        onOpenChange={setDel}
        danger
        title={`Delete the target “${t.name}”?`}
        confirmLabel="Delete"
        loading={remove.isPending}
        onConfirm={() => remove.mutate()}
      >
        Scheduled backups stop being copied there and its stored credentials
        are removed. Files already on the target stay.
      </Confirm>
      <Confirm
        open={rotate}
        onOpenChange={setRotate}
        title="Generate a new SSH key?"
        confirmLabel="Generate"
        loading={rot.isPending}
        onConfirm={() => rot.mutate()}
      >
        Uploads fail until you add the new public key to the account.
      </Confirm>
    </div>
  );
}

function HostKeyDialog({ t, onClose }: { t: Target; onClose: () => void }) {
  const qc = useQueryClient();
  const fetchKey = useQuery({
    queryKey: ["backup-target-host-key", t.id],
    queryFn: () =>
      unwrap(
        api.POST("/backup/targets/{id}/host-key/fetch", {
          params: { path: { id: t.id } },
        }),
      ),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const info = fetchKey.data;
  const accept = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/backup/targets/{id}/host-key/accept", {
          params: { path: { id: t.id } },
          body: { fingerprint: info?.fingerprint ?? "" },
        }),
      ),
    onSuccess: () => {
      toast.success("Host key accepted");
      void qc.invalidateQueries({ queryKey: targetsKey });
      onClose();
    },
  });
  const changed = !!info && !!info.pinned && !info.matches;
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={`Host key · ${t.host}:${t.port || 22}`}
      description="Compare the fingerprint with the server's own before accepting it. EasyIMS refuses to connect if the key changes later."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="ghost"
            loading={fetchKey.isFetching}
            onClick={() => fetchKey.refetch()}
          >
            <RefreshCw className="size-3.5" /> Fetch again
          </Button>
          <Button
            variant={changed ? "danger" : "primary"}
            disabled={!info || info.matches}
            loading={accept.isPending}
            onClick={() => accept.mutate()}
          >
            <ShieldCheck className="size-3.5" />
            {changed ? "Replace the pinned key" : "Accept this key"}
          </Button>
        </>
      }
    >
      {fetchKey.isLoading ? (
        <Spinner />
      ) : fetchKey.error ? (
        <ErrorBox error={fetchKey.error} />
      ) : info ? (
        <div className="space-y-3 text-sm">
          {changed && (
            <Callout tone="err" title="This is not the key EasyIMS accepted before">
              The server was reinstalled or its keys were replaced, or someone
              is intercepting the connection. Only replace the pinned key if you
              know why it changed.
            </Callout>
          )}
          {info.matches && (
            <Callout tone="ok" title="This is the accepted key">
              The server presents the key EasyIMS already trusts.
            </Callout>
          )}
          <div className="grid grid-cols-[120px_1fr] gap-y-1.5">
            <span className="text-fg-muted">Fingerprint</span>
            <span className="mono break-all">{info.fingerprint}</span>
            <span className="text-fg-muted">Key type</span>
            <span className="mono">{info.type}</span>
          </div>
          <p className="text-xs text-fg-muted">
            On the server, <span className="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</span>{" "}
            shows the fingerprint to compare (use the file for the key type
            shown).
          </p>
        </div>
      ) : null}
      <ErrorBox error={accept.error} className="mt-3" />
    </Dialog>
  );
}

function FilesDialog({ t, onClose }: { t: Target; onClose: () => void }) {
  const q = useQuery({
    queryKey: ["backup-target-files", t.id],
    queryFn: () =>
      unwrap(
        api.GET("/backup/targets/{id}/files", { params: { path: { id: t.id } } }),
      ),
    gcTime: 0,
    retry: false,
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={`Backups on ${t.name}`}
      description="Backup files EasyIMS made, as the target lists them. Download one to keep a copy or to restore it from the Backup & restore tab with Upload and restore."
      footer={<Button onClick={onClose}>Close</Button>}
    >
      {q.isLoading ? (
        <Spinner />
      ) : q.error ? (
        <ErrorBox error={q.error} />
      ) : q.data?.length === 0 ? (
        <Empty title="No backups there yet" />
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>File</Th>
              <Th className="text-right">Size</Th>
              <Th>Written</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {q.data?.map((o) => (
              <tr key={o.name}>
                <Td className="mono text-[12.5px]">{o.name}</Td>
                <Td className="text-right whitespace-nowrap tabular-nums">
                  {fmtBytes(o.size)}
                </Td>
                <Td className="whitespace-nowrap">{fmtTime(o.mod_time)}</Td>
                <Td className="text-right whitespace-nowrap">
                  <a
                    href={withBase(`/api/v1/backup/targets/${encodeURIComponent(t.id)}/files/${encodeURIComponent(o.name)}/download`)}
                    download={o.name}
                    className="inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium hover:bg-surface-3"
                  >
                    <Download className="size-3.5" /> Download
                  </a>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </Dialog>
  );
}

const blankTarget: TargetInput = {
  name: "",
  type: "sftp",
  enabled: true,
  keep_full: 7,
  keep_subscribers: 14,
  port: 22,
  auth: "key",
  verify_download: true,
};

function TargetDialog({
  target,
  onClose,
}: {
  target?: Target;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [d, setD] = useState<TargetInput>(
    target
      ? {
          name: target.name,
          type: target.type,
          enabled: target.enabled,
          keep_full: target.keep_full,
          keep_subscribers: target.keep_subscribers,
          host: target.host,
          port: target.port,
          user: target.user,
          dir: target.dir,
          auth: target.auth,
          endpoint: target.endpoint,
          region: target.region,
          bucket: target.bucket,
          prefix: target.prefix,
          path_style: target.path_style,
          access_key: target.access_key,
          verify_download: target.verify_download ?? true,
          path: target.path,
        }
      : blankTarget,
  );
  const set = (p: Partial<TargetInput>) => setD((x) => ({ ...x, ...p }));
  const save = useMutation({
    mutationFn: () =>
      target
        ? unwrap(
            api.PUT("/backup/targets/{id}", {
              params: { path: { id: target.id } },
              body: d,
            }),
          )
        : unwrap(api.POST("/backup/targets", { body: d })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: targetsKey });
      onClose();
    },
  });
  const num = (v: string) => Math.max(0, Math.floor(Number(v) || 0));
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && !save.isPending && onClose()}
      wide
      title={target ? `Edit ${target.name}` : "Add a backup target"}
      description="Secrets are write-only: leave a password or secret key empty to keep the stored one."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={!d.name.trim()}
            loading={save.isPending}
            onClick={() => save.mutate()}
          >
            {target ? "Save" : "Add"}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Name">
            <Input value={d.name} onChange={(e) => set({ name: e.target.value })} />
          </Field>
          <Field label="Type">
            <Select
              value={d.type}
              disabled={!!target}
              onChange={(e) => set({ type: e.target.value as TargetInput["type"] })}
            >
              <option value="sftp">SFTP (over SSH)</option>
              <option value="s3">S3-compatible (S3, MinIO, Ceph, B2…)</option>
              <option value="path">Local or mounted path</option>
            </Select>
          </Field>
        </div>

        {d.type === "sftp" && (
          <div className="grid gap-3 sm:grid-cols-3">
            <Field label="Server">
              <Input value={d.host ?? ""} onChange={(e) => set({ host: e.target.value })} />
            </Field>
            <Field label="Port">
              <Input
                type="number"
                min={1}
                max={65535}
                value={d.port ?? 22}
                onChange={(e) => set({ port: num(e.target.value) })}
              />
            </Field>
            <Field label="Account">
              <Input value={d.user ?? ""} onChange={(e) => set({ user: e.target.value })} />
            </Field>
            <Field
              label="Remote directory"
              hint="Created when missing. Relative to the account's start directory unless it begins with /."
            >
              <Input value={d.dir ?? ""} onChange={(e) => set({ dir: e.target.value })} />
            </Field>
            <Field label="Log in with">
              <Select
                value={d.auth ?? "key"}
                onChange={(e) => set({ auth: e.target.value as TargetInput["auth"] })}
              >
                <option value="key">An SSH key EasyIMS generates</option>
                <option value="password">A password</option>
              </Select>
            </Field>
            {d.auth === "password" && (
              <Field
                label="Password"
                hint={target?.password_set ? "A password is stored." : undefined}
              >
                <Input
                  type="password"
                  autoComplete="new-password"
                  value={d.password ?? ""}
                  onChange={(e) => set({ password: e.target.value })}
                />
              </Field>
            )}
            {d.auth !== "password" && (
              <p className="self-end text-xs text-fg-subtle">
                After adding, the public key to install on the account is shown
                on the target. The account may be limited to SFTP.
              </p>
            )}
          </div>
        )}

        {d.type === "s3" && (
          <div className="grid gap-3 sm:grid-cols-3">
            <Field
              label="Endpoint"
              hint="host[:port], or a URL such as http://minio.example:9000. https unless http:// is given."
            >
              <Input value={d.endpoint ?? ""} onChange={(e) => set({ endpoint: e.target.value })} />
            </Field>
            <Field label="Bucket">
              <Input value={d.bucket ?? ""} onChange={(e) => set({ bucket: e.target.value })} />
            </Field>
            <Field label="Region" hint="Optional for most S3-compatible stores.">
              <Input value={d.region ?? ""} onChange={(e) => set({ region: e.target.value })} />
            </Field>
            <Field label="Folder in the bucket (prefix)">
              <Input value={d.prefix ?? ""} onChange={(e) => set({ prefix: e.target.value })} />
            </Field>
            <Field label="Access key">
              <Input
                autoComplete="off"
                value={d.access_key ?? ""}
                onChange={(e) => set({ access_key: e.target.value })}
              />
            </Field>
            <Field
              label="Secret key"
              hint={target?.secret_set ? "A secret key is stored." : undefined}
            >
              <Input
                type="password"
                autoComplete="new-password"
                value={d.secret_key ?? ""}
                onChange={(e) => set({ secret_key: e.target.value })}
              />
            </Field>
            <label className="flex items-start gap-2 text-[13px] sm:col-span-3">
              <input
                type="checkbox"
                className="mt-0.5 accent-accent"
                checked={!!d.path_style}
                onChange={(e) => set({ path_style: e.target.checked })}
              />
              <span>
                Path-style requests (<span className="mono">endpoint/bucket</span>
                ): MinIO and most self-hosted stores need this; AWS S3 doesn't.
              </span>
            </label>
            <label className="flex items-start gap-2 text-[13px] sm:col-span-3">
              <input
                type="checkbox"
                className="mt-0.5 accent-accent"
                checked={d.verify_download !== false}
                onChange={(e) => set({ verify_download: e.target.checked })}
              />
              <span>
                Download each upload again to check its SHA-256. Without it the
                upload is verified by its size and the checksum the server
                checked, and the download traffic is saved.
              </span>
            </label>
          </div>
        )}

        {d.type === "path" && (
          <Field
            label="Directory on this host"
            hint="An absolute path, for example a mounted NFS share or a USB disk. EasyIMS's agent writes there as root; system directories and the host's own backup directory are refused."
          >
            <Input
              className="mono"
              value={d.path ?? ""}
              onChange={(e) => set({ path: e.target.value })}
            />
          </Field>
        )}

        <div className="grid gap-3 border-t border-line pt-4 sm:grid-cols-3">
          <Field
            label="Full backups to keep"
            hint="Older ones on this target are deleted after each upload. 0 keeps all."
          >
            <Input
              type="number"
              min={0}
              max={1000}
              value={d.keep_full}
              onChange={(e) => set({ keep_full: num(e.target.value) })}
            />
          </Field>
          <Field label="Subscriber backups to keep">
            <Input
              type="number"
              min={0}
              max={1000}
              value={d.keep_subscribers}
              onChange={(e) => set({ keep_subscribers: num(e.target.value) })}
            />
          </Field>
          <div className="flex items-end gap-2 pb-1.5">
            <Switch
              checked={d.enabled}
              onCheckedChange={(v) => set({ enabled: v })}
              label="Use this target"
            />
            <span className="text-[13px]">Use this target</span>
          </div>
        </div>
        <ErrorBox error={save.error} />
      </div>
    </Dialog>
  );
}

/* ---------- recent runs ---------- */

function RunsCard() {
  const q = useQuery({
    queryKey: runsKey,
    queryFn: () => unwrap(api.GET("/backup/runs")),
    refetchInterval: 20000,
  });
  const runs: Run[] = q.data ?? [];
  if (runs.length === 0) return null;
  return (
    <Card>
      <CardHeader
        title="Recent runs"
        description="Scheduled and Run now backups, with each upload's outcome. The job has the full log."
      />
      <Table>
        <thead>
          <tr>
            <Th>Started</Th>
            <Th>Kind</Th>
            <Th>Result</Th>
            <Th>Uploads</Th>
            <Th className="text-right">Size</Th>
          </tr>
        </thead>
        <tbody>
          {runs.map((r) => (
            <tr key={`${r.kind}-${r.started}`}>
              <Td className="whitespace-nowrap">
                {fmtTime(r.started)}{" "}
                <span className="text-xs text-fg-subtle">
                  {r.trigger === "schedule" ? "schedule" : "run now"}
                </span>
              </Td>
              <Td>{kindLabel[r.kind as Kind]}</Td>
              <Td>
                {!r.finished ? (
                  <Badge tone="info">running</Badge>
                ) : r.ok ? (
                  <Badge tone="ok">ok</Badge>
                ) : (
                  <Badge tone="err">failed</Badge>
                )}
                {r.job_id ? (
                  <Link
                    to="/jobs/$id"
                    params={{ id: String(r.job_id) }}
                    className="ml-2 text-xs text-accent hover:underline"
                  >
                    job {r.job_id}
                  </Link>
                ) : null}
                {r.error && <p className="mt-0.5 text-xs text-err">{r.error}</p>}
              </Td>
              <Td className="text-[12.5px]">
                {r.uploads.length === 0 ? (
                  <span className="text-fg-subtle">host only</span>
                ) : (
                  r.uploads.map((u) => (
                    <div key={u.target_id}>
                      {u.ok ? (
                        <CheckCircle2 className="mr-1 inline size-3.5 text-ok" />
                      ) : (
                        <XCircle className="mr-1 inline size-3.5 text-err" />
                      )}
                      {u.target_name}
                      {u.ok && !!u.pruned?.length && (
                        <span className="text-fg-subtle">
                          {" "}
                          · {u.pruned.length} old deleted
                        </span>
                      )}
                      {u.error && <span className="text-err"> · {u.error}</span>}
                    </div>
                  ))
                )}
              </Td>
              <Td className="text-right whitespace-nowrap tabular-nums">
                {r.size ? fmtBytes(r.size) : "—"}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </Card>
  );
}
