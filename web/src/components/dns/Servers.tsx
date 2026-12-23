import { ExternalLink } from "lucide-react";
import { type Schemas } from "@/lib/api";
import { fmtRelative } from "@/lib/utils";
import {
  MODE_WORDS,
  modeLabel,
  nodeName,
  purposeWords,
  roleTone,
  SERVER_WORDS,
} from "@/lib/easydns";
import { Badge, Card, CardHeader, Empty } from "@/components/ui";
import { KV } from "./shared";

const titleCase = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

type Servers = Schemas["DNSServers"];
type Node = Schemas["ClusterNode"];

function NodeCard({ n, ns }: { n: Node; ns: string }) {
  return (
    <Card>
      <CardHeader
        title={nodeName(n.id)}
        actions={
          <>
            <Badge tone={roleTone(n.role)}>{titleCase(n.role)}</Badge>
            {n.answering !== undefined && (
              <Badge tone={n.answering ? "ok" : "err"}>
                {n.answering ? "Answering" : "Not Answering"}
              </Badge>
            )}
          </>
        }
      />
      <dl className="space-y-1.5 p-4">
        <KV label="Name Server" mono>
          {n.ns_name || "unknown"}{" "}
          <span className="text-fg-subtle">({ns})</span>
        </KV>
        <KV label="Address" mono>
          {n.loopback || "unknown"}
        </KV>
        {n.management && (
          <KV label="Management Address" mono>
            {n.management}
          </KV>
        )}
        {n.version && <KV label="Version">{n.version}</KV>}
        {n.last_heard && (
          <KV label="Last Heard">{fmtRelative(n.last_heard)}</KV>
        )}
        {n.detail && <KV label="Detail">{n.detail}</KV>}
      </dl>
    </Card>
  );
}

export function ServersTab({ s }: { s: Servers }) {
  const pair = s.pair;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="EasyIMS DNS"
          description={MODE_WORDS[s.mode]?.text}
          actions={
            <>
              <Badge tone={s.mode === "easydns" ? "ok" : "neutral"}>
                {modeLabel(s.mode)}
              </Badge>
              {s.core_dns_page_url && (
                <a
                  href={s.core_dns_page_url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline"
                >
                  Open The Core's DNS Page <ExternalLink className="size-3" />
                </a>
              )}
            </>
          }
        />
        <dl className="grid gap-x-8 gap-y-1.5 p-4 sm:grid-cols-2">
          <KV label="Mode">{modeLabel(s.mode)}</KV>
          <KV label="Core Linked">
            <Badge tone={s.linked ? "ok" : "neutral"}>
              {s.linked ? "Yes" : "No"}
            </Badge>
          </KV>
          <KV label="Core DNS Mode">
            {s.core_dns_mode ? modeLabel(s.core_dns_mode) : "Unknown"}
          </KV>
          <KV label="EasyDNS Owned By The Core">
            <Badge tone={s.easydns_linked ? "ok" : "neutral"}>
              {s.easydns_linked ? "Yes" : "No"}
            </Badge>
          </KV>
          <KV label="Core Publishes The IMS Zones">
            <Badge tone={s.ims_zones ? "ok" : "neutral"}>
              {s.ims_zones ? "Yes" : "No"}
            </Badge>
          </KV>
          {s.read_at && (
            <KV label="Manifest Read">{fmtRelative(s.read_at)}</KV>
          )}
        </dl>
      </Card>

      {!s.easydns_linked ? (
        <Card>
          <Empty title="The core owns no EasyDNS">
            {s.linked
              ? "Adopt an EasyDNS pair on the core's DNS page; EasyIMS then shows it here and can hand its DNS over."
              : "Pair EasyIMS with the core on the Packet Core page first."}
          </Empty>
        </Card>
      ) : (
        <>
          <div className="grid gap-4 md:grid-cols-2">
            {pair && pair.nodes.length > 0
              ? pair.nodes.map((n, i) => (
                  <NodeCard key={n.id} n={n} ns={s.servers[i] ?? "no address"} />
                ))
              : s.servers.map((a, i) => (
                  <Card key={a}>
                    <CardHeader title={`ns${i + 1}`} />
                    <dl className="space-y-1.5 p-4">
                      <KV label="Address" mono>
                        {a}
                      </KV>
                      <KV label="Name Server" mono>
                        {s.names[i] ?? "unknown"}
                      </KV>
                    </dl>
                  </Card>
                ))}
          </div>
          <Card>
            <CardHeader
              title="Floating Addresses"
              description="The addresses the active node holds: name servers and resolvers use these, so a node failing does not change them."
            />
            <dl className="space-y-2 p-4">
              {(pair?.floating?.length
                ? pair.floating.map((f) => ({
                    address: f.address,
                    purpose: f.purpose,
                    holder: f.holder,
                  }))
                : [
                    s.auth && { address: s.auth, purpose: "dns-auth", holder: "" },
                    s.recursive && {
                      address: s.recursive,
                      purpose: "dns-recursive",
                      holder: "",
                    },
                  ].filter(Boolean)
              ).map((f) => {
                const x = f as { address: string; purpose: string; holder?: string };
                return (
                  <div key={x.address} className="text-[13px]">
                    <KV label={x.purpose === "dns-auth" ? "Authoritative" : x.purpose === "dns-recursive" ? "Recursive" : x.purpose} mono>
                      {x.address}
                      {x.holder && (
                        <span className="ml-2 font-sans text-fg-muted">
                          held by {nodeName(x.holder)}
                        </span>
                      )}
                    </KV>
                    <p className="text-xs text-fg-subtle">{purposeWords(x.purpose)}</p>
                  </div>
                );
              })}
            </dl>
          </Card>
          <Card>
            <CardHeader title="Lookup Servers" description="What the Lookup tab can ask." />
            <dl className="space-y-1.5 p-4">
              {Object.entries(SERVER_WORDS).map(([k, w]) => (
                <KV key={k} label={k}>
                  <span className="text-fg-muted">{w}</span>
                </KV>
              ))}
            </dl>
          </Card>
        </>
      )}
    </div>
  );
}
