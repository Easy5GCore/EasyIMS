import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { RefreshCw } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtBytes, fmtDuration, fmtRelative } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Dot,
  Empty,
  ErrorBox,
  PageHeader,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { CrashAck } from "@/components/health/crashes";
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

type NF = Schemas["NFHealth"];

const statusTone = {
  ok: "ok",
  warn: "warn",
  down: "err",
  off: "neutral",
} as const;
const statusLabel = {
  ok: "Healthy",
  warn: "Needs attention",
  down: "Down",
  off: "Not running",
} as const;

export function useHealth(enabled = true) {
  return useQuery({
    queryKey: ["ims-health"],
    queryFn: () => unwrap(api.GET("/ims/health")),
    refetchInterval: 10_000,
    enabled,
  });
}

function FunctionCard({ f }: { f: NF }) {
  const tone = statusTone[f.status];
  return (
    <Card className="flex flex-col">
      <div className="flex items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <Dot tone={tone} pulse={f.status === "ok"} />
            <h3 className="text-sm font-semibold">{f.name}</h3>
          </div>
          {f.fqdn && (
            <p className="mono mt-0.5 truncate text-[11.5px] text-fg-muted">
              {f.fqdn}
            </p>
          )}
        </div>
        <Badge tone={tone}>{statusLabel[f.status]}</Badge>
      </div>
      <div className="flex-1 space-y-3 px-4 py-3">
        {f.problems.length > 0 && (
          <ul className="space-y-1">
            {f.problems.map((p) => (
              <li
                key={p}
                className={
                  f.status === "down"
                    ? "text-[12.5px] text-err"
                    : "text-[12.5px] text-warn"
                }
              >
                {p}
              </li>
            ))}
          </ul>
        )}
        {f.metrics.length > 0 && (
          <dl className="grid grid-cols-2 gap-x-4 gap-y-2">
            {f.metrics.map((m) => (
              <div key={m.label} className="min-w-0">
                <dt className="truncate text-[11.5px] text-fg-muted">
                  {m.label}
                </dt>
                <dd
                  className={
                    m.tone === "err"
                      ? "text-[15px] font-semibold tabular-nums text-err"
                      : m.tone === "warn"
                        ? "text-[15px] font-semibold tabular-nums text-warn"
                        : "text-[15px] font-semibold tabular-nums"
                  }
                >
                  {m.value}
                </dd>
              </div>
            ))}
          </dl>
        )}
        {f.crashes && <CrashAck name={f.name} crashes={f.crashes} />}
      </div>
      <div className="space-y-1 border-t border-border px-4 py-2.5 text-[11.5px] text-fg-muted">
        {(f.version || f.uptime) && (
          <div>
            {f.version}
            {f.version && f.uptime ? " · " : ""}
            {f.uptime ? `up ${fmtDuration(f.uptime)}` : ""}
          </div>
        )}
        {f.units.map((u) => (
          <div key={u.name} className="flex items-center gap-2">
            <Dot
              tone={
                u.active === "active"
                  ? "ok"
                  : u.active === "failed"
                    ? "err"
                    : "neutral"
              }
            />
            <span className="mono truncate">{u.name}</span>
            <span className="ml-auto shrink-0 tabular-nums">
              {u.active === "active" ? fmtBytes(u.memory) : u.sub}
              {u.restarts > 0 && ` · ${u.restarts} restarts`}
            </span>
          </div>
        ))}
        {f.key === "backup" ? (
          <Link
            to="/system"
            search={{ tab: "backup" }}
            className="inline-block pt-1 text-accent hover:underline"
          >
            Backup &amp; restore
          </Link>
        ) : (
          <Link
            to="/config/$component"
            params={{ component: f.component }}
            className="inline-block pt-1 text-accent hover:underline"
          >
            Configuration
          </Link>
        )}
        {f.key === "charging" && (
          <Link
            to="/charging"
            search={{ tab: "status" }}
            className="ml-3 inline-block pt-1 text-accent hover:underline"
          >
            Charging status
          </Link>
        )}
      </div>
    </Card>
  );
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
  return (
    <Page wide>
      <PageHeader
        title="Health"
        description="Live state of every IMS function, read from the daemons themselves every 10 seconds."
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
      {d && (
        <div className="space-y-5">
          {!d.deployed && (
            <Card>
              <Empty title="The IMS core isn't deployed yet">
                Run{" "}
                <Link to="/ims" className="text-accent hover:underline">
                  IMS setup
                </Link>{" "}
                to configure and start it.
              </Empty>
            </Card>
          )}
          <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
            {d.functions.map((f) => (
              <FunctionCard key={f.key} f={f} />
            ))}
          </div>
          <Card>
            <CardHeader
              title="Diameter peers"
              description="Each CSCF's Diameter connections (Cx to the HSS, Rx to the PCRF, Ro to the OCS) and the applications the peer advertises."
            />
            {d.peers.length === 0 ? (
              <p className="px-4 py-4 text-[13px] text-fg-muted">
                No Diameter peers reported.
              </p>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>From</Th>
                    <Th>Peer</Th>
                    <Th>State</Th>
                    <Th>Applications</Th>
                  </tr>
                </thead>
                <tbody>
                  {d.peers.map((p) => (
                    <tr key={p.from + p.peer}>
                      <Td>{p.from}</Td>
                      <Td className="mono text-[12.5px]">{p.peer}</Td>
                      <Td>
                        <Badge
                          tone={p.disabled ? "neutral" : p.up ? "ok" : "err"}
                        >
                          {p.disabled ? "disabled" : p.state}
                        </Badge>
                      </Td>
                      <Td className="text-[12.5px] text-fg-muted">
                        {p.apps.join(", ") || "—"}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Card>
          <TestPhoneCard />
          {d.wifi && <WiFiSection w={d.wifi} deployed={d.deployed} />}
          <Card>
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
