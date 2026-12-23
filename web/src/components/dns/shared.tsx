import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { ArrowRight } from "lucide-react";
import type { ReactNode } from "react";
import { api, unwrap } from "@/lib/api";
import { BANNER_TEXT, bannerShown, type Tone } from "@/lib/easydns";
import { Callout } from "@/components/ui";

/** useDNSServers reads the DNS state the sidebar, the config index and the
 * DNS page share: EasyIMS's DNS mode and what the core says of EasyDNS. */
export function useDNSServers() {
  return useQuery({
    queryKey: ["dns-servers"],
    queryFn: () => unwrap(api.GET("/dns/servers")),
    refetchInterval: 30_000,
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
