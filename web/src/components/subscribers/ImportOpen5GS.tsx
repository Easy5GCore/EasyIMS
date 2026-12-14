import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, MinusCircle, XCircle } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtBytes } from "@/lib/utils";
import { CopyButton } from "@/components/apidocs/common";
import { uploadFile, UploadProgress } from "@/components/backup/common";
import {
  Badge,
  Button,
  Callout,
  Dialog,
  ErrorBox,
  Field,
  Input,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

type Candidate = Schemas["Candidate"];
type Result = Schemas["Result"];
type Dump = Schemas["Open5GSDump"];
type Source = "mongodb" | "dump";

/** How to get a dump of Open5GS's subscribers; every command only reads. */
export const dumpCommands: { title: string; note?: string; cmd: string }[] = [
  {
    title: "Open5GS installed from packages (on its host)",
    cmd: "mongodump --db open5gs --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip",
  },
  {
    title: "MongoDB in Docker",
    note: "Replace <mongo container> with the container's name (docker ps).",
    cmd: "docker exec <mongo container> mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz",
  },
  {
    title: "A remote MongoDB with a password",
    note: "mongodump asks for the password, so it stays out of the shell history and the process list.",
    cmd: 'mongodump --uri "mongodb://USER@MONGO-HOST:27017/open5gs?authSource=admin" --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip',
  },
  {
    title: "MongoDB in Kubernetes",
    note: "Replace the namespace and pod (kubectl get pods -A | grep mongo).",
    cmd: "kubectl exec -n <namespace> <mongodb pod> -- mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz",
  },
  {
    title: "A dump directory",
    note: "Upload dump/open5gs/subscribers.bson, or a tar or zip of the dump directory.",
    cmd: "mongodump --db open5gs --collection subscribers --out ./dump",
  },
];

function DumpHelp() {
  return (
    <details className="rounded-md border border-line bg-surface-2 px-3 py-2 text-[13px]">
      <summary className="cursor-pointer font-medium">
        How to make a dump
      </summary>
      <p className="mt-2 text-fg-muted">
        Any of these makes a file this dialog reads. They only read Open5GS.
        The file holds every subscriber's keys: move it like a secret and
        delete it once imported.
      </p>
      <div className="mt-2 space-y-3">
        {dumpCommands.map((c) => (
          <div key={c.title}>
            <div className="flex items-center gap-2">
              <span className="text-[12.5px] font-medium">{c.title}</span>
              <CopyButton text={c.cmd} className="ml-auto" />
            </div>
            <pre className="mono mt-1 overflow-x-auto rounded border border-line bg-bg p-2 text-[11.5px] whitespace-pre-wrap break-all">
              {c.cmd}
            </pre>
            {c.note && <p className="mt-0.5 text-xs text-fg-subtle">{c.note}</p>}
          </div>
        ))}
      </div>
    </details>
  );
}

/** ImportOpen5GS reads subscribers from an Open5GS MongoDB (read-only) and creates the chosen ones in the HSS. */
export function ImportOpen5GS({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const { data: conn } = useQuery({
    queryKey: ["open5gs-connection"],
    queryFn: () => unwrap(api.GET("/open5gs/connection")),
  });
  const [source, setSource] = useState<Source>("mongodb");
  const [uri, setUri] = useState("");
  const [save, setSave] = useState(true);
  const [file, setFile] = useState<File>();
  const [progress, setProgress] = useState<[number, number]>();
  const [dump, setDump] = useState<Dump>();
  const [db, setDb] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [results, setResults] = useState<Result[]>();

  const upload = useMutation({
    mutationFn: () =>
      uploadFile<Dump>("/open5gs/dumps", file!, (d, t) =>
        setProgress([d, t]),
      ),
    onSuccess: (d) => {
      setDump(d);
      setDb(d.default);
    },
  });
  // A dump held on the server is forgotten when the dialog closes.
  const close = () => {
    if (dump && !results)
      void api.DELETE("/open5gs/dumps/{id}", {
        params: { path: { id: dump.id } },
      });
    onClose();
  };
  const scan = useMutation({
    mutationFn: () =>
      source === "dump"
        ? unwrap(
            api.POST("/open5gs/dumps/{id}/scan", {
              params: { path: { id: dump!.id } },
              body: { database: db || undefined },
            }),
          )
        : unwrap(
            api.POST("/open5gs/scan", {
              body: { uri: uri || undefined, save: !!uri && save },
            }),
          ),
    onSuccess: (r) => {
      setPicked(
        new Set(
          r.candidates
            .filter((c) => !c.problem && !c.in_hss)
            .map((c) => c.imsi),
        ),
      );
      void qc.invalidateQueries({ queryKey: ["open5gs-connection"] });
    },
  });
  const doImport = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/open5gs/import", {
          body:
            source === "dump"
              ? { dump: dump!.id, database: db || undefined, imsis: [...picked] }
              : { uri: uri || undefined, imsis: [...picked] },
        }),
      ),
    onSuccess: (r) => {
      setResults(r.results);
      void qc.invalidateQueries({ queryKey: ["subscribers"] });
    },
  });

  const cands: Candidate[] = scan.data?.candidates ?? [];
  const importable = useMemo(
    () => cands.filter((c) => !c.problem && !c.in_hss),
    [cands],
  );
  const toggle = (imsi: string) =>
    setPicked((p) => {
      const n = new Set(p);
      if (n.has(imsi)) n.delete(imsi);
      else n.add(imsi);
      return n;
    });
  const counts = results?.reduce<Record<string, number>>(
    (a, r) => ((a[r.status] = (a[r.status] ?? 0) + 1), a),
    {},
  );

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && close()}
      title="Import subscribers from Open5GS"
      description="Reads the Open5GS subscriber database, live or from a dump file; nothing in Open5GS is changed. Keys go from Open5GS to the HSS on the server and are never shown."
      wide
      footer={
        results ? (
          <Button onClick={onClose}>Done</Button>
        ) : (
          <>
            <Button variant="ghost" onClick={close}>
              Cancel
            </Button>
            {scan.data ? (
              <Button
                disabled={picked.size === 0}
                loading={doImport.isPending}
                onClick={() => doImport.mutate()}
              >
                Import {picked.size} subscriber{picked.size === 1 ? "" : "s"}
              </Button>
            ) : source === "dump" && !dump ? (
              <Button
                disabled={!file}
                loading={upload.isPending}
                onClick={() => upload.mutate()}
              >
                Upload
              </Button>
            ) : (
              <Button
                disabled={source === "mongodb" && !uri && !conn?.saved}
                loading={scan.isPending}
                onClick={() => scan.mutate()}
              >
                Read {source === "dump" ? "the dump" : "Open5GS"}
              </Button>
            )}
          </>
        )
      }
    >
      <ErrorBox
        error={upload.error ?? scan.error ?? doImport.error}
        className="mb-3"
      />
      {results ? (
        <div className="space-y-3">
          <p className="text-[13px]">
            {counts?.created ?? 0} created · {counts?.skipped ?? 0} skipped ·{" "}
            {counts?.failed ?? 0} failed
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
                    <Td>
                      <span className="inline-flex items-center gap-1.5">
                        {r.status === "created" ? (
                          <CheckCircle2 className="size-4 text-ok" />
                        ) : r.status === "skipped" ? (
                          <MinusCircle className="size-4 text-warn" />
                        ) : (
                          <XCircle className="size-4 text-err" />
                        )}
                        {r.status}
                        {r.detail && (
                          <span className="text-fg-muted">· {r.detail}</span>
                        )}
                      </span>
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        </div>
      ) : !scan.data && source === "dump" ? (
        <div className="space-y-4">
          <Segmented
            value={source}
            onChange={setSource}
            options={[
              { value: "mongodb", label: "MongoDB connection" },
              { value: "dump", label: "From a dump file" },
            ]}
          />
          {!dump ? (
            <>
              <Field
                label="Dump file"
                hint="mongodump --archive (gzipped or not), a subscribers.bson (or .bson.gz), or a tar, tar.gz or zip of a dump directory. Read in memory on the server only, kept for 30 minutes or until the import, never written to disk."
              >
                <Input
                  type="file"
                  onChange={(e) => setFile(e.target.files?.[0])}
                />
              </Field>
              {upload.isPending && progress && (
                <UploadProgress done={progress[0]} total={progress[1]} />
              )}
              <DumpHelp />
            </>
          ) : (
            <>
              <p className="text-[13px]">
                <span className="mono">{dump.name}</span>: {dump.format},{" "}
                {fmtBytes(dump.size)}.
              </p>
              {dump.databases.length > 1 ? (
                <Field
                  label="Database"
                  hint="The dump holds more than one database with a subscribers collection. Open5GS's is open5gs unless db_uri in its configuration names another."
                >
                  <Select value={db} onChange={(e) => setDb(e.target.value)}>
                    {dump.databases.map((d) => (
                      <option key={d.name} value={d.name}>
                        {d.name} ({d.subscribers} subscribers)
                      </option>
                    ))}
                  </Select>
                </Field>
              ) : (
                <p className="text-[13px] text-fg-muted">
                  {dump.databases[0]?.subscribers ?? 0} subscribers in{" "}
                  {dump.databases[0]?.name ?? "the dump"}.
                </p>
              )}
            </>
          )}
          {scan.isPending && (
            <p className="flex items-center gap-2 text-[13px] text-fg-muted">
              <Spinner /> Reading subscribers…
            </p>
          )}
        </div>
      ) : !scan.data ? (
        <div className="space-y-4">
          <Segmented
            value={source}
            onChange={setSource}
            options={[
              { value: "mongodb", label: "MongoDB connection" },
              { value: "dump", label: "From a dump file" },
            ]}
          />
          <Field
            label="MongoDB URI"
            hint={
              conn?.saved ? (
                <>
                  Leave empty to use the saved connection{" "}
                  <span className="mono">{conn.uri}</span>.
                </>
              ) : (
                "As in Open5GS's hss.yaml db_uri, e.g. mongodb://10.0.0.5/open5gs. MongoDB must accept connections from this host."
              )
            }
          >
            <Input
              className="mono"
              autoComplete="off"
              spellCheck={false}
              placeholder={
                conn?.saved ? conn.uri : "mongodb://host:27017/open5gs"
              }
              value={uri}
              onChange={(e) => setUri(e.target.value.trim())}
            />
          </Field>
          {uri && (
            <Switch
              checked={save}
              onCheckedChange={setSave}
              label="Remember this connection (stored encrypted)"
            />
          )}
          {scan.isPending && (
            <p className="flex items-center gap-2 text-[13px] text-fg-muted">
              <Spinner /> Reading subscribers…
            </p>
          )}
        </div>
      ) : (
        <div className="space-y-3">
          <div className="flex items-center gap-3 text-[13px]">
            <span>
              {cands.length} in {source === "dump" ? "the dump" : "Open5GS"} (
              {scan.data.database}) · {importable.length} can be imported
            </span>
            <Button
              size="sm"
              variant="ghost"
              className="ml-auto"
              onClick={() => setPicked(new Set(importable.map((c) => c.imsi)))}
            >
              Select all
            </Button>
            <Button
              size="sm"
              variant="ghost"
              onClick={() => setPicked(new Set())}
            >
              Select none
            </Button>
          </div>
          {cands.length === 0 ? (
            <Callout tone="info">Open5GS has no subscribers.</Callout>
          ) : (
            <div className="max-h-[50vh] overflow-auto rounded-md border border-line">
              <Table>
                <thead>
                  <tr>
                    <Th className="w-8" />
                    <Th>IMSI</Th>
                    <Th>MSISDN</Th>
                    <Th>Keys</Th>
                    <Th>Status</Th>
                  </tr>
                </thead>
                <tbody>
                  {cands.map((c) => {
                    const ok = !c.problem && !c.in_hss;
                    return (
                      <tr
                        key={c.imsi}
                        className={
                          ok
                            ? "cursor-pointer hover:bg-surface-2"
                            : "opacity-70"
                        }
                        onClick={() => ok && toggle(c.imsi)}
                      >
                        <Td>
                          <input
                            type="checkbox"
                            className="accent-accent"
                            disabled={!ok}
                            checked={picked.has(c.imsi)}
                            onChange={() => toggle(c.imsi)}
                            onClick={(e) => e.stopPropagation()}
                          />
                        </Td>
                        <Td className="mono">{c.imsi}</Td>
                        <Td className="mono">{c.msisdns.join(", ") || "—"}</Td>
                        <Td>
                          {c.key_type ? (
                            <Badge>{c.key_type.toUpperCase()}</Badge>
                          ) : (
                            "—"
                          )}
                        </Td>
                        <Td>
                          {c.in_hss ? (
                            <Badge tone="info">already in HSS</Badge>
                          ) : c.problem ? (
                            <span className="text-[12.5px] text-warn">
                              {c.problem}
                            </span>
                          ) : (
                            <Badge tone="ok">ready</Badge>
                          )}
                        </Td>
                      </tr>
                    );
                  })}
                </tbody>
              </Table>
            </div>
          )}
        </div>
      )}
    </Dialog>
  );
}
