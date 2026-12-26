import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArchiveRestore,
  CheckCircle2,
  Download,
  HardDriveDownload,
  MinusCircle,
  Trash2,
  XCircle,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtBytes, fmtRelative, fmtTime } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  Segmented,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import {
  emptyPassphrase,
  NewPassphraseFields,
  PassphraseInput,
  passphraseProblem,
  uploadFile,
  UploadProgress,
} from "@/components/backup/common";
import { fmtCounts } from "@/components/backup/FullBackups";
import { withBase } from "@/lib/env";

type Opened = Schemas["SubscriberBackupOpened"];
type Row = Schemas["SubscriberBackupRow"];
type Result = Schemas["SubscriberBackupResult"];
type Mode = "add_missing" | "add_update" | "replace";

const statusLabel: Record<
  Row["status"],
  { label: string; tone: "ok" | "info" | "warn" | "neutral" }
> = {
  new: { label: "not on this host", tone: "info" },
  identical: { label: "identical", tone: "ok" },
  different: { label: "different", tone: "warn" },
  only_here: { label: "only on this host", tone: "neutral" },
};

// Field names Differences reports, in words.
const fieldLabel: Record<string, string> = {
  keys: "keys",
  amf: "AMF",
  sim_secrets: "SIM secrets",
  mmtel: "supplementary services",
};

const modes: { value: Mode; label: string; hint: string }[] = [
  {
    value: "add_missing",
    label: "Add missing",
    hint: "Creates the subscribers this host doesn't have. Subscribers on this host are not changed. The safe choice.",
  },
  {
    value: "add_update",
    label: "Add and update",
    hint: "Also makes the subscribers that differ match the backup (keys, numbers, profile, services). A key's sequence number (SQN) only moves forward. Subscribers only on this host stay.",
  },
  {
    value: "replace",
    label: "Replace all",
    hint: "Makes this host's subscribers exactly the backup's: also deletes the subscribers that aren't in it.",
  },
];

/** SubscriberBackups makes, lists and restores subscriber-only backups (with their keys). */
export function SubscriberBackups({ onClose }: { onClose: () => void }) {
  const can = useCan();
  const [tab, setTab] = useState<"backup" | "restore">("backup");
  const [restoreFrom, setRestoreFrom] = useState<string>();
  const canRestore = can("subscribers.write");
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Subscriber backups"
      description="Every subscriber with its keys (K, OPc or OP, AMF, SQN), SIM secrets, numbers, HSS and IMS profile, and supplementary services: to move subscribers between EasyIMS hosts or put them back. Encrypted with a passphrase; keys never reach the browser."
      wide
    >
      <div className="space-y-4">
        {canRestore && (
          <Segmented
            value={tab}
            onChange={(t) => {
              setTab(t);
              if (t === "backup") setRestoreFrom(undefined);
            }}
            options={[
              { value: "backup", label: "Back up" },
              { value: "restore", label: "Restore" },
            ]}
          />
        )}
        {tab === "backup" ? (
          <BackupPane
            onRestore={
              canRestore
                ? (name) => {
                    setRestoreFrom(name);
                    setTab("restore");
                  }
                : undefined
            }
          />
        ) : (
          <RestorePane name={restoreFrom} />
        )}
      </div>
    </Dialog>
  );
}

function BackupPane({ onRestore }: { onRestore?: (name: string) => void }) {
  const qc = useQueryClient();
  const [pass, setPass] = useState(emptyPassphrase);
  const list = useQuery({
    queryKey: ["backups", "subscribers"],
    queryFn: () => unwrap(api.GET("/backups/subscribers")),
  });
  const create = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/backups/subscribers", {
          body: { passphrase: pass.value },
        }),
      ),
    onSuccess: () => {
      setPass(emptyPassphrase);
      void qc.invalidateQueries({ queryKey: ["backups", "subscribers"] });
    },
  });
  const del = useMutation({
    mutationFn: (name: string) =>
      unwrap(
        api.DELETE("/backups/subscribers/{name}", {
          params: { path: { name } },
        }),
      ),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ["backups", "subscribers"] }),
  });
  const problem = passphraseProblem(pass);
  return (
    <div className="space-y-4">
      <NewPassphraseFields value={pass} onChange={setPass} />
      <ErrorBox error={create.error ?? del.error} />
      <div className="flex items-center justify-end gap-3">
        {problem && pass.value && (
          <span className="text-xs text-fg-subtle">{problem}</span>
        )}
        <Button
          variant="primary"
          disabled={!!problem}
          loading={create.isPending}
          onClick={() => create.mutate()}
        >
          <HardDriveDownload className="size-3.5" /> Back up subscribers
        </Button>
      </div>
      <div className="rounded-md border border-line">
        {list.isPending ? (
          <div className="p-4">
            <Spinner />
          </div>
        ) : !list.data?.length ? (
          <Empty title="No subscriber backups on this host" />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Backup</Th>
                <Th>Holds</Th>
                <Th className="text-right">Size</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {list.data.map((b) => (
                <tr key={b.name}>
                  <Td>
                    <div className="mono text-[12px]">{b.name}</div>
                    <div
                      className="text-xs text-fg-muted"
                      title={fmtTime(b.created)}
                    >
                      {fmtRelative(b.created)} · {b.created_by || "—"}
                    </div>
                  </Td>
                  <Td className="text-[12.5px]">
                    {fmtCounts(b.counts, ["subscribers", "mmtel_services"])}
                  </Td>
                  <Td className="text-right text-[12.5px] whitespace-nowrap tabular-nums">
                    {fmtBytes(b.size)}
                  </Td>
                  <Td className="text-right whitespace-nowrap">
                    <a
                      href={withBase(`/api/v1/backups/subscribers/${encodeURIComponent(b.name)}/download`)}
                      download={b.name}
                      className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-xs font-medium hover:bg-surface-3"
                    >
                      <Download className="size-3.5" /> Download
                    </a>
                    {onRestore && (
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => onRestore(b.name)}
                      >
                        <ArchiveRestore className="size-3.5" /> Restore…
                      </Button>
                    )}
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={`Delete ${b.name}`}
                      loading={del.isPending && del.variables === b.name}
                      onClick={() => del.mutate(b.name)}
                    >
                      <Trash2 className="size-3.5" />
                    </Button>
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </div>
    </div>
  );
}

function RestorePane({ name }: { name?: string }) {
  const qc = useQueryClient();
  const [file, setFile] = useState<File>();
  const [pass, setPass] = useState("");
  const [progress, setProgress] = useState<[number, number]>();
  const [mode, setMode] = useState<Mode>("add_missing");
  const [confirm, setConfirm] = useState("");
  const [filter, setFilter] = useState<Row["status"] | "all">("all");
  const [results, setResults] = useState<Result[]>();
  const open = useMutation({
    mutationFn: async (): Promise<Opened> => {
      let upload: string | undefined;
      if (!name) {
        const r = await uploadFile<Schemas["BackupUpload"]>(
          "/backups/subscribers/upload",
          file!,
          (d, t) => setProgress([d, t]),
        );
        upload = r.id;
      }
      return unwrap(
        api.POST("/backups/subscribers/open", {
          body: name ? { name, passphrase: pass } : { upload, passphrase: pass },
        }),
      );
    },
  });
  const restore = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/backups/subscribers/restore", {
          body: {
            session: open.data!.session,
            mode,
            confirm: mode === "replace" ? confirm.trim() : undefined,
          },
        }),
      ),
    onSuccess: (r) => {
      setResults(r.results);
      void qc.invalidateQueries({ queryKey: ["subscribers"] });
    },
  });
  const o = open.data;
  // An opened backup is held on the server until it is restored; leaving
  // the pane (another backup, the other tab, closing the dialog) forgets it.
  const session = results ? undefined : o?.session;
  useEffect(() => {
    if (!session) return;
    return () => {
      void api.DELETE("/backups/subscribers/open/{session}", {
        params: { path: { session } },
      });
    };
  }, [session]);
  const rows = useMemo(
    () =>
      (o?.rows ?? []).filter((r) => filter === "all" || r.status === filter),
    [o, filter],
  );
  const counts = results?.reduce<Record<string, number>>(
    (a, r) => ((a[r.status] = (a[r.status] ?? 0) + 1), a),
    {},
  );

  if (results) {
    return (
      <div className="space-y-3">
        <p className="text-[13px]">
          {["created", "updated", "unchanged", "skipped", "deleted", "failed"]
            .filter((k) => counts?.[k])
            .map((k) => `${counts![k]} ${k}`)
            .join(" · ") || "Nothing to do."}
        </p>
        <div className="max-h-[50vh] overflow-auto rounded-md border border-line">
          <Table>
            <thead>
              <tr>
                <Th>IMSI</Th>
                <Th>Result</Th>
              </tr>
            </thead>
            <tbody>
              {results.map((r) => (
                <tr key={r.imsi}>
                  <Td className="mono">{r.imsi}</Td>
                  <Td className="text-[12.5px]">
                    <span className="inline-flex items-center gap-1.5">
                      {r.status === "failed" ? (
                        <XCircle className="size-4 text-err" />
                      ) : r.status === "skipped" ||
                        r.status === "unchanged" ? (
                        <MinusCircle className="size-4 text-fg-subtle" />
                      ) : (
                        <CheckCircle2 className="size-4 text-ok" />
                      )}
                      {r.status}
                      {r.detail && (
                        <span className="text-fg-muted">· {r.detail}</span>
                      )}
                    </span>
                    {r.warnings.map((w) => (
                      <p key={w} className="text-xs text-warn">
                        {w}
                      </p>
                    ))}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      </div>
    );
  }

  if (!o) {
    return (
      <div className="space-y-4">
        <ErrorBox error={open.error} />
        {name ? (
          <Field label="Backup">
            <p className="mono text-[13px]">{name}</p>
          </Field>
        ) : (
          <Field
            label="Backup file"
            hint="An .easyims-subscribers file. It is read on the server; keys never reach the browser."
          >
            <Input
              type="file"
              accept=".easyims-subscribers"
              onChange={(e) => setFile(e.target.files?.[0])}
            />
          </Field>
        )}
        <PassphraseInput value={pass} onChange={setPass} />
        {open.isPending && progress && (
          <UploadProgress done={progress[0]} total={progress[1]} />
        )}
        <div className="flex justify-end">
          <Button
            variant="primary"
            disabled={(!name && !file) || !pass}
            loading={open.isPending}
            onClick={() => open.mutate()}
          >
            Open and compare
          </Button>
        </div>
      </div>
    );
  }

  const s = o.summary;
  const replaceDeletes = s.only_here;
  return (
    <div className="space-y-4">
      <p className="text-[13px] text-fg-muted">
        Made {fmtTime(o.manifest.created)} on {o.manifest.hostname} by{" "}
        {o.manifest.created_by || "—"} (EasyIMS {o.manifest.easyims_version}
        ).
      </p>
      {o.warnings.length > 0 && (
        <Callout tone="warn">
          <ul className="list-disc space-y-0.5 pl-4">
            {o.warnings.map((w) => (
              <li key={w}>{w}</li>
            ))}
          </ul>
        </Callout>
      )}
      <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
        <Segmented
          value={filter}
          onChange={setFilter}
          options={[
            { value: "all", label: `All ${o.rows.length}` },
            { value: "new", label: `New ${s.new}` },
            { value: "identical", label: `Identical ${s.identical}` },
            { value: "different", label: `Different ${s.different}` },
            { value: "only_here", label: `Only here ${s.only_here}` },
          ]}
        />
      </div>
      <div className="max-h-[32vh] overflow-auto rounded-md border border-line">
        <Table>
          <thead>
            <tr>
              <Th>IMSI</Th>
              <Th>MSISDN</Th>
              <Th>Compared with this host</Th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.imsi}>
                <Td className="mono text-[12.5px]">{r.imsi}</Td>
                <Td className="mono text-[12.5px]">{r.msisdn || "—"}</Td>
                <Td className="text-[12.5px]">
                  <Badge tone={statusLabel[r.status].tone}>
                    {statusLabel[r.status].label}
                  </Badge>
                  {r.fields.length > 0 && (
                    <span className="ml-2 text-fg-muted">
                      {r.fields.map((f) => fieldLabel[f] ?? f).join(", ")}
                    </span>
                  )}
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </div>
      <fieldset className="space-y-2">
        <legend className="mb-1 text-[13px] font-medium">How to restore</legend>
        {modes.map((m) => (
          <label key={m.value} className="flex items-start gap-2 text-[13px]">
            <input
              type="radio"
              name="restore-mode"
              className="mt-0.5 accent-accent"
              checked={mode === m.value}
              onChange={() => setMode(m.value)}
            />
            <span>
              <span className="font-medium">{m.label}</span>
              <span className="block text-xs text-fg-subtle">{m.hint}</span>
            </span>
          </label>
        ))}
      </fieldset>
      {mode === "replace" && (
        <Field
          label="Type REPLACE to confirm"
          hint={`${replaceDeletes} subscriber${replaceDeletes === 1 ? "" : "s"} only on this host will be deleted, with their keys and services.`}
        >
          <Input
            className="mono"
            autoComplete="off"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
          />
        </Field>
      )}
      <ErrorBox error={restore.error} />
      <div className="flex justify-end">
        <Button
          variant={mode === "replace" ? "danger" : "primary"}
          disabled={mode === "replace" && confirm.trim() !== "REPLACE"}
          loading={restore.isPending}
          onClick={() => restore.mutate()}
        >
          <ArchiveRestore className="size-3.5" /> Restore subscribers
        </Button>
      </div>
    </div>
  );
}
