import { Link } from "@tanstack/react-router";
import { ArrowRight, ExternalLink, Globe } from "lucide-react";
import type { ReactNode } from "react";
import { api, unwrap } from "@/lib/api";
import { BANNER_TEXT, bannerShown, MODE_WORDS, modeLabel, type Tone } from "@/lib/easydns";
import { fmtRelative } from "@/lib/utils";
import { Badge, Callout, Card, CardHeader } from "@/components/ui";
import { useLiveQuery } from "@/lib/live";

/** useDNSServers reads the DNS state the sidebar, the config index and the
 * DNS page share: EasyIMS's DNS mode and what the core says of EasyDNS. */
export function useDNSServers() {
  return useLiveQuery({
    topic: "status:dns-servers",
    queryKey: ["dns-servers"],
    queryFn: () => unwrap(api.GET("/dns/servers")),
    refetchInterval: 5000,
    staleTime: 10_000,
  });
}

/** KV is a "Label: Value" row. */
export function KV({
  label,
  children,
  mono,
}: {
  label: string;
  children: ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-[13px]">
      <dt className="shrink-0 text-fg-muted">{label}:</dt>
      <dd className={mono ? "mono min-w-0 break-all text-fg" : "min-w-0 text-fg"}>
        {children}
      </dd>
    </div>
  );
}

export function toneOf(t: Tone): "neutral" | "ok" | "warn" | "err" | "info" {
  return t;
}

/** DNSBanner: EasyDNS is linked and EasyIMS is still local. */
export function DNSBanner({ className }: { className?: string }) {
  const { data } = useDNSServers();
  if (!bannerShown(data)) return null;
  return (
    <Callout tone="info" title={BANNER_TEXT} className={className}>
      <span className="text-[13px]">
        The core owns an EasyDNS pair. Handing EasyIMS's DNS over to it retires
        this BIND's zones; BIND stays as a cache for this host.{" "}
        <Link
          to="/dns"
          search={{ tab: "handover" }}
          className="inline-flex items-center gap-1 text-accent hover:underline"
        >
          Open The Handover <ArrowRight className="size-3" />
        </Link>
      </span>
    </Callout>
  );
}

/** EasyDNSLink is the card first under the page header on every tab: whether
 * the core owns an EasyDNS pair, EasyIMS's DNS mode and the way to the core's
 * DNS page. compact is one row, for the tabs that are not about the servers. */
export function EasyDNSLink({ compact }: { compact?: boolean }) {
  const { data: s } = useDNSServers();
  if (!s) return null;
  const open = s.core_dns_page_url ? (
    <a
      href={s.core_dns_page_url}
      target="_blank"
      rel="noreferrer"
      className="inline-flex h-8 items-center gap-1.5 rounded-md border border-line px-3 text-[13px] font-medium text-accent hover:bg-surface-2"
    >
      Open The Core's DNS Page <ExternalLink className="size-3.5" />
    </a>
  ) : null;
  if (compact)
    return (
      <Card>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-2.5 text-[13px]">
          <span className="flex items-center gap-2 font-semibold">
            <Globe className="size-4" /> EasyDNS Link
            <Badge tone={s.easydns_linked ? "ok" : "neutral"}>
              {s.easydns_linked ? "Linked" : "Not Linked"}
            </Badge>
          </span>
          <span className="text-fg-muted">
            EasyIMS DNS Mode: <span className="text-fg">{modeLabel(s.mode)}</span>
          </span>
          <span className="text-fg-muted">
            Core Linked: <span className="text-fg">{s.linked ? "Yes" : "No"}</span>
          </span>
          <span className="ml-auto">{open}</span>
        </div>
      </Card>
    );
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            <Globe className="size-4" /> EasyDNS Link
            <Badge tone={s.easydns_linked ? "ok" : "neutral"}>
              {s.easydns_linked ? "Linked" : "Not Linked"}
            </Badge>
          </span>
        }
        description={MODE_WORDS[s.mode]?.text}
        actions={open}
      />
      <dl className="grid gap-x-8 gap-y-1.5 p-4 sm:grid-cols-2">
        <KV label="EasyIMS DNS Mode">
          <Badge tone={s.mode === "easydns" ? "ok" : "neutral"}>{modeLabel(s.mode)}</Badge>
        </KV>
        <KV label="Core Linked">
          <Badge tone={s.linked ? "ok" : "neutral"}>{s.linked ? "Yes" : "No"}</Badge>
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
          <Badge tone={s.ims_zones ? "ok" : "neutral"}>{s.ims_zones ? "Yes" : "No"}</Badge>
        </KV>
        {s.read_at && <KV label="Manifest Read">{fmtRelative(s.read_at)}</KV>}
      </dl>
    </Card>
  );
}
