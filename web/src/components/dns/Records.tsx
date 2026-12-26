import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Send } from "lucide-react";
import { toast } from "sonner";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative } from "@/lib/utils";
import { errorWords, modeLabel, pushView, typeWords } from "@/lib/easydns";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  Spinner,
  Table,
  Td,
  Th,
  Tip,
} from "@/components/ui";
import { KV } from "./shared";
import { useLiveQuery } from "@/lib/live";

export function RecordsTab() {
  const can = useCan();
  const qc = useQueryClient();
  const q = useLiveQuery({
    topic: "status:dns-records",
    queryKey: ["dns-records"],
    queryFn: () => unwrap(api.GET("/dns/records")),
    refetchInterval: 5000,
  });
  const publish = useMutation({
    mutationFn: () => unwrap(api.POST("/dns/publish")),
    onSuccess: () => {
      toast.success("The records were sent to the core.");
      void qc.invalidateQueries({ queryKey: ["dns-records"] });
      void qc.invalidateQueries({ queryKey: ["dns-servers"] });
    },
  });
  if (q.isLoading) return <Spinner />;
  if (!q.data) return <ErrorBox error={q.error} />;
  const r = q.data;
  const v = pushView(r.push, r.up_to_date, r.core_easydns);
  const hint = errorWords(r.push.error_code);
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Publication To The Core"
          description="EasyIMS sends the zone records below to the core, which puts them into EasyDNS. It sends when they change, after a core failover, and at least every ten minutes."
          actions={
            <>
              <Badge tone={v.tone}>{v.label}</Badge>
              {can("config.write") && (
                <Button
                  size="sm"
                  variant="outline"
                  loading={publish.isPending}
                  disabled={!r.core_easydns || !r.deployed}
                  onClick={() => publish.mutate()}
                >
                  <Send className="size-3.5" /> Publish Now
                </Button>
              )}
            </>
          }
        />
        <div className="space-y-2 p-4">
          <p className="text-[13px] text-fg-muted">{v.text}</p>
          {hint && <p className="text-[13px] text-fg-muted">{hint}</p>}
          <ErrorBox error={publish.error} />
          <dl className="grid gap-x-8 gap-y-1.5 sm:grid-cols-2">
            <KV label="EasyIMS DNS Mode">{modeLabel(r.mode)}</KV>
            <KV label="Records">{r.count}</KV>
            <KV label="Last Push">
              {r.push.at ? fmtRelative(r.push.at) : "Never"}
            </KV>
            <KV label="Stored On The Core">
              <Badge tone={r.push.stored ? "ok" : "neutral"}>
                {r.push.stored ? "Yes" : "No"}
              </Badge>
            </KV>
            <KV label="Served Through EasyDNS">
              <Badge tone={r.push.published ? "ok" : "neutral"}>
                {r.push.published ? "Yes" : "No"}
              </Badge>
            </KV>
            {r.push.core_mode && (
              <KV label="Core DNS Mode">{modeLabel(r.push.core_mode)}</KV>
            )}
            {r.push.node && (
              <KV label="Core Node">{`Node ${r.push.node.toUpperCase()}`}</KV>
            )}
            {r.push.etag && (
              <KV label="Entity Tag" mono>
                {r.push.etag}
              </KV>
            )}
            {r.push.error_at && (
              <KV label="Last Failure">{fmtRelative(r.push.error_at)}</KV>
            )}
          </dl>
          {r.push.notes.length > 0 && (
            <ul className="list-disc pl-5 text-[13px] text-fg-muted">
              {r.push.notes.map((n) => (
                <li key={n}>{n}</li>
              ))}
            </ul>
          )}
        </div>
      </Card>

      {!r.deployed || r.zones.length === 0 ? (
        <Card>
          <Empty title="No zones yet">
            Deploy the IMS core in IMS Setup: the zones and records come from
            its settings.
          </Empty>
        </Card>
      ) : (
        r.zones.map((z) => (
          <Card key={z.name}>
            <CardHeader
              title={<span className="mono">{z.name}</span>}
              description={`${z.records.length} records, TTL ${z.ttl} s. Names are absolute (they end in a dot), as EasyDNS stores them.`}
            />
            <div className="overflow-x-auto">
              <Table>
                <thead>
                  <tr>
                    <Th>Name</Th>
                    <Th>Type</Th>
                    <Th>TTL</Th>
                    <Th>Data</Th>
                    <Th>Where It Comes From</Th>
                  </tr>
                </thead>
                <tbody>
                  {z.records.map((rec, i) => (
                    <tr key={`${rec.name}-${rec.type}-${i}`}>
                      <Td className="mono text-[12.5px]">{rec.name}</Td>
                      <Td>
                        <Tip content={typeWords(rec.type)}>
                          <span className="mono text-[12.5px]">{rec.type}</span>
                        </Tip>
                      </Td>
                      <Td className="mono text-[12.5px]">{rec.ttl}</Td>
                      <Td className="mono text-[12.5px] break-all">
                        {rec.rdata}
                      </Td>
                      <Td className="text-[12.5px] text-fg-muted">
                        {rec.reason}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            </div>
          </Card>
        ))
      )}

      {r.local.length > 0 && (
        <Card>
          <CardHeader
            title="Names That Stay On This Host"
            description="Loopback addresses mean nothing to another host, so they are never published. After the handover they live in the managed block of /etc/hosts."
          />
          <Table>
            <thead>
              <tr>
                <Th>Name</Th>
                <Th>Address</Th>
              </tr>
            </thead>
            <tbody>
              {r.local.map((l) => (
                <tr key={l.name}>
                  <Td className="mono text-[12.5px]">{l.name}</Td>
                  <Td className="mono text-[12.5px]">{l.address}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </Card>
      )}
    </div>
  );
}
