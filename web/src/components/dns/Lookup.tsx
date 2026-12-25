import { useMutation } from "@tanstack/react-query";
import { Search } from "lucide-react";
import { useState } from "react";
import { api, unwrap } from "@/lib/api";
import {
  errorWords,
  flagWords,
  LOOKUP_TYPES,
  SERVER_WORDS,
  statusWords,
  typeWords,
  validLookup,
} from "@/lib/easydns";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Field,
  Input,
  ErrorBox,
  Segmented,
  Select,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { KV } from "./shared";

type Server = "ns1" | "ns2" | "auth" | "recursive";
const SERVERS: Server[] = ["ns1", "ns2", "auth", "recursive"];

export function LookupTab({ firstName }: { firstName?: string }) {
  const [name, setName] = useState(firstName ?? "");
  const [type, setType] = useState<string>("A");
  const [server, setServer] = useState<Server>("ns1");
  const [norec, setNorec] = useState(true);
  const problem = validLookup(name, type);
  const ask = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/dns/lookup", {
          body: {
            name: name.trim().replace(/\.$/, ""),
            type: type as (typeof LOOKUP_TYPES)[number],
            server,
            norec,
          },
        }),
      ),
  });
  const r = ask.data;
  const st = r ? statusWords(r.status) : undefined;
  const errCode = ask.error
    ? ((ask.error as { code?: string }).code ?? "")
    : "";
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Ask EasyDNS"
          description="The question goes through the core, which asks the EasyDNS server and reports what it answered. The core limits how often you can ask."
        />
        <form
          className="space-y-4 p-4"
          onSubmit={(e) => {
            e.preventDefault();
            if (!problem) ask.mutate();
          }}
        >
          <div className="grid gap-4 sm:grid-cols-[1fr_9rem]">
            <Field label="Name" hint={problem && name ? problem : "Such as pcscf.ims.mnc001.mcc001.3gppnetwork.org"}>
              <Input
                className="mono"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="pcscf.ims.mnc001.mcc001.3gppnetwork.org"
              />
            </Field>
            <Field label="Type">
              <Select value={type} onChange={(e) => setType(e.target.value)}>
                {LOOKUP_TYPES.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
          <p className="-mt-2 text-xs text-fg-subtle">{typeWords(type)}</p>
          <div className="flex flex-wrap items-center gap-6">
            <Field label="Server">
              <Segmented<Server>
                value={server}
                onChange={setServer}
                options={SERVERS.map((s) => ({ value: s, label: s, title: SERVER_WORDS[s] }))}
              />
            </Field>
            <label className="flex items-center gap-2 text-[13px]">
              <Switch checked={norec} onCheckedChange={setNorec} />
              <span>
                No Recursion{" "}
                <span className="text-fg-subtle">
                  (answer only from the zones the server holds)
                </span>
              </span>
            </label>
          </div>
          <p className="text-xs text-fg-subtle">{SERVER_WORDS[server]}</p>
          <div>
            <Button type="submit" variant="primary" size="sm" loading={ask.isPending} disabled={!!problem}>
              <Search className="size-3.5" /> Look Up
            </Button>
          </div>
        </form>
      </Card>
      <ErrorBox error={ask.error} />
      {errCode && errorWords(errCode) && (
        <p className="text-[13px] text-fg-muted">{errorWords(errCode)}</p>
      )}
      {r && st && (
        <Card>
          <CardHeader
            title="Answer"
            actions={<Badge tone={st.tone}>{r.status || "no status"}</Badge>}
          />
          <div className="space-y-3 p-4">
            <p className="text-[13px] text-fg-muted">{st.text}</p>
            {r.error && <p className="text-[13px] text-err">{r.error}</p>}
            <dl className="grid gap-x-8 gap-y-1.5 sm:grid-cols-2">
              <KV label="Server">{r.server}</KV>
              <KV label="Address Asked" mono>
                {r.address}
              </KV>
              <KV label="Round Trip">{r.rtt_ms} ms</KV>
              <KV label="Flags">
                {r.flags.length === 0
                  ? "None"
                  : r.flags.map((f) => (
                      <span key={f} className="mr-1.5" title={flagWords(f)}>
                        <Badge>{f}</Badge>
                      </span>
                    ))}
              </KV>
            </dl>
            {r.flags.length > 0 && (
              <ul className="space-y-0.5 text-xs text-fg-subtle">
                {r.flags.map((f) => (
                  <li key={f}>
                    <span className="mono">{f}</span>: {flagWords(f)}
                  </li>
                ))}
              </ul>
            )}
            <RRs title="Answer" rows={r.answer} />
            <RRs title="Authority" rows={r.authority} />
          </div>
        </Card>
      )}
    </div>
  );
}

function RRs({
  title,
  rows,
}: {
  title: string;
  rows: { name: string; type: string; ttl: number; data: string }[];
}) {
  if (rows.length === 0)
    return (
      <p className="text-[13px] text-fg-muted">{title}: no records.</p>
    );
  return (
    <div className="overflow-x-auto rounded-md border border-line">
      <Table>
        <thead>
          <tr>
            <Th>{title}</Th>
            <Th>Type</Th>
            <Th>TTL</Th>
            <Th>Data</Th>
          </tr>
        </thead>
        <tbody>
          {rows.map((x, i) => (
            <tr key={i}>
              <Td className="mono text-[12.5px]">{x.name}</Td>
              <Td className="mono text-[12.5px]">{x.type}</Td>
              <Td className="mono text-[12.5px]">{x.ttl}</Td>
              <Td className="mono text-[12.5px] break-all">{x.data}</Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
  );
}
