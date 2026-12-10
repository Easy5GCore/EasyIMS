import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, MinusCircle, XCircle } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import {
  Badge,
  Button,
  Callout,
  Dialog,
  ErrorBox,
  Field,
  Input,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

type Candidate = Schemas["Candidate"];
type Result = Schemas["Result"];

/** ImportOpen5GS reads subscribers from an Open5GS MongoDB (read-only) and creates the chosen ones in the HSS. */
export function ImportOpen5GS({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const { data: conn } = useQuery({
    queryKey: ["open5gs-connection"],
    queryFn: () => unwrap(api.GET("/open5gs/connection")),
  });
  const [uri, setUri] = useState("");
  const [save, setSave] = useState(true);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [results, setResults] = useState<Result[]>();

  const scan = useMutation({
    mutationFn: () =>
      unwrap(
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
          body: { uri: uri || undefined, imsis: [...picked] },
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
      onOpenChange={(v) => !v && onClose()}
      title="Import subscribers from Open5GS"
      description="Reads the Open5GS subscriber database; nothing in Open5GS is changed. Keys go straight from Open5GS to the HSS and are never shown."
      wide
      footer={
        results ? (
          <Button onClick={onClose}>Done</Button>
        ) : (
          <>
            <Button variant="ghost" onClick={onClose}>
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
            ) : (
              <Button
                disabled={!uri && !conn?.saved}
                loading={scan.isPending}
                onClick={() => scan.mutate()}
              >
                Read Open5GS
              </Button>
            )}
          </>
        )
      }
    >
      <ErrorBox error={scan.error ?? doImport.error} className="mb-3" />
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
      ) : !scan.data ? (
        <div className="space-y-4">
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
              {cands.length} in Open5GS ({scan.data.database}) ·{" "}
              {importable.length} can be imported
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
