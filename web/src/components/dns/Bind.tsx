import { Link } from "@tanstack/react-router";
import { FileCog } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { modeLabel } from "@/lib/easydns";
import { Badge, Button, Card, CardHeader, ErrorBox, Spinner } from "@/components/ui";
import { KV } from "./shared";
import { useLiveQuery } from "@/lib/live";

const DNS_MODE_WORDS: Record<string, string> = {
  bind: "BIND is the IMS's DNS: it serves the IMS, EPC and 5GC zones on this host.",
  hosts: "The IMS names are in /etc/hosts; BIND is not used.",
  easydns: "Handed over: EasyDNS serves the zones. BIND keeps running as a forward-only cache for this host, with no zones.",
};

export function BindTab() {
  const q = useLiveQuery({
    topic: "status:dns-bind",
    queryKey: ["dns-bind"],
    queryFn: () => unwrap(api.GET("/dns/bind")),
    refetchInterval: 5000,
  });
  if (q.isLoading) return <Spinner />;
  if (!q.data) return <ErrorBox error={q.error} />;
  const b = q.data;
  const running = b.active_state === "active";
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="EasyIMS BIND (Local)"
          description="The BIND server on this host: it serves the IMS zones while EasyIMS's DNS is local, and is a forward-only cache for this host once EasyDNS serves them."
          actions={
            <Link to="/config/$component" params={{ component: "dns" }}>
              <Button size="sm" variant="outline">
                <FileCog className="size-3.5" /> Open The BIND Component Editor
              </Button>
            </Link>
          }
        />
        <dl className="grid gap-x-8 gap-y-1.5 p-4 sm:grid-cols-2">
          <KV label="EasyIMS DNS Mode">{modeLabel(b.mode)}</KV>
          <KV label="Setup Mode">{b.dns_mode}</KV>
          <KV label="Role">
            {b.dns_mode === "easydns" ? "Forward-Only Cache" : b.dns_mode === "bind" ? "Authoritative" : "Not Used"}
          </KV>
          <KV label="Service" mono>
            {b.unit}
          </KV>
          <KV label="State">
            {b.active_state ? (
              <Badge tone={running ? "ok" : b.managed ? "err" : "neutral"}>
                {b.active_state}
                {b.sub_state ? ` (${b.sub_state})` : ""}
              </Badge>
            ) : (
              "Unknown"
            )}
          </KV>
          <KV label="Starts At Boot">{b.unit_file_state || "Unknown"}</KV>
          <KV label="Serving The IMS Zones">
            <Badge tone={b.dns_mode === "bind" && running ? "ok" : "neutral"}>
              {b.dns_mode === "bind" && running ? "Yes" : "No"}
            </Badge>
          </KV>
        </dl>
        <p className="border-t border-line px-4 py-3 text-[12.5px] text-fg-muted">
          {DNS_MODE_WORDS[b.dns_mode] ?? ""}
        </p>
      </Card>
    </div>
  );
}
