// The DNS page: EasyIMS's DNS now lives with the EasyDNS pair the core owns.
// Tabs: the EasyDNS servers, the records EasyIMS publishes, a lookup through
// the core, the handover (and back), and, while EasyIMS is still local, its
// own BIND. Words for every code are in lib/easydns.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Globe, RefreshCw, Undo2, ArrowRightLeft } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import {
  checksSummary,
  DNS_TAB_LABELS,
  dnsTabs,
  modeLabel,
  type DNSTab,
} from "@/lib/easydns";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Confirm,
  ErrorBox,
  PageActionBar,
  PageHeader,
  Segmented,
  Spinner,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DNSBanner, EasyDNSLink, useDNSServers } from "@/components/dns/shared";
import { ServersTab } from "@/components/dns/Servers";
import { RecordsTab } from "@/components/dns/Records";
import { LookupTab } from "@/components/dns/Lookup";
import { HandoverTab, useHandover } from "@/components/dns/Handover";
import { BindTab } from "@/components/dns/Bind";

export { validateDNSSearch } from "@/lib/easydns";

export function DNSPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { tab?: DNSTab };
  const servers = useDNSServers();
  const handover = useHandover();
  const mode = servers.data?.mode ?? "local";
  const tabs = dnsTabs(mode);
  const tab: DNSTab = search.tab && tabs.includes(search.tab) ? search.tab : "servers";
  const setTab = (t: DNSTab) =>
    void navigate({ to: "/dns", search: { tab: t }, replace: true });
  const [jobId, setJobId] = useState<number>();
  const [confirm, setConfirm] = useState<"apply" | "revert">();

  const refresh = () => {
    for (const k of ["dns-servers", "dns-records", "dns-handover", "dns-bind", "ims-site", "components"])
      void qc.invalidateQueries({ queryKey: [k] });
  };
  const run = useMutation({
    mutationFn: (what: "apply" | "revert") =>
      unwrap(
        what === "apply"
          ? api.POST("/dns/handover/apply", { body: { confirm: true } })
          : api.POST("/dns/handover/revert", { body: { confirm: true } }),
      ),
    onSuccess: (r) => {
      setJobId(r.job_id);
      setConfirm(undefined);
      setTab("handover");
      refresh();
    },
    onError: () => setConfirm(undefined),
  });
  // Follow the job's end: the mode and the checks change with it.
  const p = handover.data;
  const sum = p ? checksSummary(p.checks) : undefined;

  return (
    <Page>
      <PageHeader
        icon={<Globe className="size-4.5" />}
        title="DNS"
        description="EasyIMS's names (pcscf, icscf, scscf, hss, tas and the SIP and Diameter records) are served by the EasyDNS pair the core owns. EasyIMS publishes its zone records to the core; the core stays EasyDNS's only owner."
        actions={<HistoryButton kind="site" />}
      />
      <div className="mb-4">
        <EasyDNSLink compact={tab !== "servers"} />
      </div>
      <DNSBanner className="mb-4" />
      <ErrorBox error={servers.error ?? run.error} className="mb-4" />
      <div className="mb-4 flex justify-center">
        <Segmented<DNSTab>
          value={tab}
          onChange={setTab}
          options={tabs.map((t) => ({ value: t, label: DNS_TAB_LABELS[t] }))}
        />
      </div>

      {servers.isLoading && <Spinner />}
      {servers.data && tab === "servers" && <ServersTab s={servers.data} />}
      {tab === "records" && <RecordsTab />}
      {tab === "lookup" && <LookupTab />}
      {tab === "handover" && <HandoverTab jobId={jobId} />}
      {tab === "bind" && <BindTab />}

      <PageActionBar>
        <Badge tone={mode === "easydns" ? "ok" : "neutral"}>
          EasyIMS DNS Mode: {modeLabel(mode)}
        </Badge>
        {servers.data && (
          <Badge tone={servers.data.easydns_linked ? "ok" : "neutral"}>
            EasyDNS: {servers.data.easydns_linked ? "Linked" : "Not Linked"}
          </Badge>
        )}
        {mode === "local" && sum && sum.tone !== "neutral" && (
          <Badge tone={sum.tone}>Checks: {sum.text}</Badge>
        )}
        {!writable && <Badge>Read-Only</Badge>}
        <Button variant="outline" size="sm" onClick={refresh}>
          <RefreshCw className="size-3.5" /> Check Again
        </Button>
        {writable && mode === "local" && (
          <Button
            variant="primary"
            size="sm"
            disabled={!p?.can_apply || run.isPending}
            loading={run.isPending && confirm === "apply"}
            onClick={() => setConfirm("apply")}
            title={p?.can_apply ? "" : "Every check on the Handover tab must hold first"}
          >
            <ArrowRightLeft className="size-3.5" /> Hand Over To EasyDNS
          </Button>
        )}
        {writable && mode === "easydns" && (
          <Button
            variant="outline"
            size="sm"
            disabled={!p?.can_revert || run.isPending}
            onClick={() => setConfirm("revert")}
          >
            <Undo2 className="size-3.5" /> Take DNS Back
          </Button>
        )}
      </PageActionBar>

      <Confirm
        open={confirm === "apply"}
        onOpenChange={(v) => !v && setConfirm(undefined)}
        title="Hand over DNS to EasyDNS?"
        confirmLabel="Hand Over"
        loading={run.isPending}
        onConfirm={() => run.mutate("apply")}
      >
        EasyDNS becomes the only authoritative server for the IMS and EPC zones.
        BIND keeps running on this host as a forward-only cache that asks the
        EasyDNS name servers. It runs as one deployment: if any check
        fails afterwards, everything is put back in reverse order and the local
        BIND answers again.
      </Confirm>
      <Confirm
        open={confirm === "revert"}
        onOpenChange={(v) => !v && setConfirm(undefined)}
        title="Take DNS back from EasyDNS?"
        confirmLabel="Take Back"
        loading={run.isPending}
        onConfirm={() => {
          run.mutate("revert");
          toast.message("Giving BIND its zones back.");
        }}
      >
        BIND gets its zones back and answers for them itself again. EasyDNS stops
        serving EasyIMS's names once the core hears the change.
      </Confirm>
    </Page>
  );
}
