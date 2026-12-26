import { Link } from "@tanstack/react-router";
import { HeartPulse, RefreshCw } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { fmtRelative } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  PageHeader,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { FunctionCard } from "@/components/health/FunctionCard";
import {
  FunctionsHeading,
  HostCard,
  Kpis,
  ProblemList,
} from "@/components/health/Summary";
import { byGroup, groupStats, summarize } from "@/lib/healthpage";
import {
  HostChangesCard,
  SelfRecoveryCard,
} from "@/components/health/SelfCare";
import { TestPhoneCard } from "@/components/testphone/TestPhoneCard";
import { WrongAPNPanel } from "@/components/wifi/access";
import {
  AccessCounts,
  AccessSources,
  AccessTable,
  EPDGCheck,
  PoolNote,
  type WiFiHealth,
} from "@/components/wifi/status";
import { useLiveQuery } from "@/lib/live";

export function useHealth(enabled = true) {
  return useLiveQuery({
    topic: "status:health",
    queryKey: ["ims-health"],
    queryFn: () => unwrap(api.GET("/ims/health")),
    refetchInterval: 5000,
    enabled,
  });
}

/* ---------- Wi-Fi calling (ADR-0028) ---------- */

/** WiFiSection is Wi-Fi calling on the Health page: phones by access, the
 * registrations refused for the wrong APN and the ePDG check. The settings
 * and the setup checklist are on the Wi-Fi Calling page. */
function WiFiSection({ w, deployed }: { w: WiFiHealth; deployed: boolean }) {
  const a = w.access;
  return (
    <Card id="wifi" className="scroll-mt-4">
      <CardHeader
        title="Wi-Fi calling"
        description="Phones on Wi-Fi reach the packet core through its ePDG (evolved Packet Data Gateway): an encrypted tunnel over the internet. They then register with the P-CSCF as on LTE. Phones and counts come from the P-CSCF's own tables."
        actions={
          <>
            <Badge
              tone="neutral"
              title="Whether calls on Wi-Fi get a voice bearer of their own (QoS, quality of service), set on the Wi-Fi Calling page"
            >
              Call QoS on Wi-Fi:{" "}
              {a.wifi_qos === "cellular" ? "same as cellular" : "off"}
            </Badge>
            <Link
              to="/wifi"
              className="text-[12.5px] text-accent hover:underline"
            >
              Wi-Fi Calling page
            </Link>
          </>
        }
      />
      <AccessCounts a={a} className="border-b border-line" />
      <AccessSources a={a} className="border-b border-line" />
      {!a.available ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          Phones by access aren&apos;t known right now
          {a.reason ? `: ${a.reason}` : ""}.
        </p>
      ) : a.ues.length === 0 ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          No phone is registered at the P-CSCF.
        </p>
      ) : (
        <AccessTable ues={a.ues} linkWiFi />
      )}
      {a.wrong_apn.length > 0 && (
        <div className="border-t border-line p-4">
          <WrongAPNPanel entries={a.wrong_apn} help={a.wrong_apn_help} />
        </div>
      )}
      <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
        <PoolNote pools={a.ue_pools} />
      </p>
      {w.epdg ? (
        <div className="border-t border-line">
          <EPDGCheck r={w.epdg} />
        </div>
      ) : (
        deployed && (
          <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
            The ePDG check is off. Turn it on on the{" "}
            <Link
              to="/wifi"
              search={{ section: "check" }}
              className="text-accent hover:underline"
            >
              Wi-Fi Calling page
            </Link>{" "}
            to see whether phones can find and reach the ePDG.
          </p>
        )
      )}
    </Card>
  );
}

export function HealthPage() {
  const h = useHealth();
  const d = h.data;
  const now = Date.now();
  const sum = d ? summarize(d.functions, now) : undefined;
  return (
    <Page wide>
      <PageHeader
        icon={<HeartPulse className="size-4.5" />}
        title="Health"
        description="Live state of every IMS function and platform service, read from the daemons and systemd every 10 seconds."
        actions={
          <Button onClick={() => h.refetch()} loading={h.isFetching}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        }
      />
      <ErrorBox error={h.error} />
      {h.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Asking the IMS functions…
        </Card>
      )}
      {d && sum && (
        <div>
          {!d.deployed && (
            <Card className="mb-4">
              <Empty title="The IMS core isn't deployed yet">
                Run{" "}
                <Link to="/ims" className="text-accent hover:underline">
                  IMS setup
                </Link>{" "}
                to configure and start it.
              </Empty>
            </Card>
          )}
          <Kpis s={sum} />
          <ProblemList s={sum} />
          <HostCard host={d.host} />
          {d.functions.length > 0 && (
            <section className="mb-5">
              <FunctionsHeading groups={groupStats(d.functions)} />
              {/* One grid for every card, in group order: as many columns of
                  at least 30rem as fit, and every card the same height. */}
              <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,30rem),1fr))] gap-4">
                {byGroup(d.functions).map((f) => (
                  <FunctionCard key={f.key} f={f} peers={d.peers} httpPeers={d.http_peers} now={now} />
                ))}
              </div>
            </section>
          )}
          {d.watchdog && <SelfRecoveryCard w={d.watchdog} />}
          {d.host_guard && <HostChangesCard g={d.host_guard} />}
          <div className="mb-4">
            <TestPhoneCard />
          </div>
          {d.wifi && (
            <div className="mb-4">
              <WiFiSection w={d.wifi} deployed={d.deployed} />
            </div>
          )}
          <Card className="mb-4">
            <CardHeader
              title="DNS names"
              description="Every IMS name resolved the way the IMS functions resolve it."
            />
            <Table>
              <thead>
                <tr>
                  <Th>Name</Th>
                  <Th>Expected</Th>
                  <Th>Resolves to</Th>
                  <Th />
                </tr>
              </thead>
              <tbody>
                {d.dns.map((c) => (
                  <tr key={c.name}>
                    <Td className="mono text-[12.5px]">{c.name}</Td>
                    <Td className="mono text-[12.5px]">{c.expect}</Td>
                    <Td className="mono text-[12.5px]">
                      {c.error ? (
                        <span className="text-err">{c.error}</span>
                      ) : (
                        c.got.join(", ")
                      )}
                    </Td>
                    <Td>
                      <Badge tone={c.ok ? "ok" : "err"}>
                        {c.ok ? "ok" : "wrong"}
                      </Badge>
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </Card>
          <p className="text-[12px] text-fg-muted">
            Checked {fmtRelative(d.checked_at)}.
          </p>
        </div>
      )}
    </Page>
  );
}
