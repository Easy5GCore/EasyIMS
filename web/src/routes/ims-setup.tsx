import { useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Copy,
  FileDiff,
  Network,
  Play,
  Radio,
  Save,
  Server,
  ShieldCheck,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { epdgAddressError, epdgName, resolverError } from "@/lib/wifi";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
  Segmented,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DeployStep, ReviewStep } from "@/components/config/SiteDeploy";
import {
  EmergencyAckCard,
  emergencyAckKey,
  useEmergencyAck,
} from "@/components/config/EmergencyAck";
import { deployGate } from "@/lib/emergency";

type ApiSite = Schemas["Site"];
/** Site is the wizard's working copy: optional API fields are always present. */
type Site = Omit<ApiSite, "dns" | "ocs" | "n5" | "rx" | "metrics" | "wifi"> & {
  domain: string;
  epc_realm: string;
  domain_5gc: string;
  dns: { mode: "bind" | "hosts"; serve_ips: string[]; ttl: number };
  ocs: { ip: string };
  n5: ApiSite["n5"] & { pcf_ip: string };
  rx: ApiSite["rx"] & { realm: string };
  metrics: Metrics;
  wifi: {
    qos: Schemas["WiFi"]["qos"];
    epdg_probe: { enabled: boolean; address: string; resolver: string };
  };
};
type Metrics = Schemas["Metrics"];
type AddressOption = Schemas["AddressOption"];

const steps = [
  { key: "identity", title: "Network identity", icon: Radio },
  { key: "addresses", title: "Addresses", icon: Network },
  { key: "core", title: "Packet core", icon: Server },
  { key: "services", title: "Services", icon: ShieldCheck },
  { key: "review", title: "Review", icon: FileDiff },
  { key: "deploy", title: "Deploy", icon: Play },
] as const;

/** defaultMetrics mirrors DefaultMetrics on the server, for sites saved before monitoring existed. */
const defaultMetrics: Metrics = {
  enabled: true,
  retention_days: 15,
  retention_size_gb: 0,
  scrape_interval: 15,
  ports: {
    prometheus: 9090,
    node: 9100,
    pcscf: 9161,
    icscf: 9162,
    scscf: 9163,
    media: 9164,
    hss: 9191,
    mariadb: 9104,
    redis: 9121,
  },
};

/** strip removes the response-only $schema property before sending a site back. */
function strip(s: ApiSite): Site {
  const { $schema: _ignored, ...rest } = s as ApiSite & { $schema?: string };
  return {
    ...rest,
    domain: rest.domain ?? "",
    epc_realm: rest.epc_realm ?? "",
    domain_5gc: rest.domain_5gc ?? "",
    dns: {
      mode: rest.dns?.mode ?? "bind",
      serve_ips: rest.dns?.serve_ips ?? [],
      ttl: rest.dns?.ttl || 3600,
    },
    ocs: { ip: rest.ocs?.ip ?? "" },
    n5: { ...rest.n5, pcf_ip: rest.n5.pcf_ip ?? "" },
    rx: { ...rest.rx, realm: rest.rx.realm ?? "" },
    metrics: rest.metrics ?? defaultMetrics,
    // Mirrors DefaultWiFi on the server, for sites saved before Wi-Fi calling.
    wifi: {
      qos: rest.wifi?.qos ?? "off",
      epdg_probe: {
        enabled: rest.wifi?.epdg_probe?.enabled ?? false,
        address: rest.wifi?.epdg_probe?.address ?? "",
        resolver: rest.wifi?.epdg_probe?.resolver ?? "",
      },
    },
  };
}

function num(v: string) {
  const n = parseInt(v, 10);
  return Number.isNaN(n) ? 0 : n;
}

/** derived mirrors Site.Normalize on the server for the values shown as placeholders. */
function derived(s: Site) {
  const mnc3 = s.mnc.length === 2 ? "0" + s.mnc : s.mnc;
  const ok = /^\d{3}$/.test(s.mcc) && /^\d{2,3}$/.test(s.mnc);
  const domain =
    s.domain || (ok ? `ims.mnc${mnc3}.mcc${s.mcc}.3gppnetwork.org` : "");
  const epc =
    s.epc_realm || (ok ? `epc.mnc${mnc3}.mcc${s.mcc}.3gppnetwork.org` : "");
  const fivegc =
    s.domain_5gc || (ok ? `5gc.mnc${mnc3}.mcc${s.mcc}.3gppnetwork.org` : "");
  return {
    domain,
    epc,
    fivegc,
    pcrf: s.rx.peer_fqdn || (epc ? `pcrf.${epc}` : ""),
    realm: s.rx.realm || epc,
  };
}

export function IMSSetupPage() {
  const can = useCan();
  const qc = useQueryClient();
  const { data, error, isLoading } = useQuery({
    queryKey: ["ims-site"],
    queryFn: () => unwrap(api.GET("/ims/site")),
  });
  const [site, setSite] = useState<Site | null>(null);
  const [step, setStep] = useState(0);
  const [jobId, setJobId] = useState<number>();

  useEffect(() => {
    if (data && !site) setSite(strip(data.site));
  }, [data, site]);

  const save = useMutation({
    mutationFn: (s: Site) => unwrap(api.PUT("/ims/site", { body: s })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["ims-site"] }),
  });
  // ADR-0020: the admin acknowledges that there is no emergency calling
  // before the wizard deploys; the server records who and when.
  const ack = useEmergencyAck();
  const [ackTicked, setAckTicked] = useState(false);
  const gate = deployGate(ack.data, ackTicked);
  const deploy = useMutation({
    mutationFn: async ({
      s,
      overwrite,
      ackVersion,
    }: {
      s: Site;
      overwrite: string[];
      ackVersion?: number;
    }) => {
      if (ackVersion) {
        await unwrap(
          api.POST("/ims/emergency-ack", { body: { version: ackVersion } }),
        );
        void qc.invalidateQueries({ queryKey: emergencyAckKey });
      }
      return unwrap(
        api.POST("/ims/deploy", {
          params: { query: overwrite.length ? { overwrite } : {} },
          body: s,
        }),
      );
    },
    onSuccess: (r) => {
      setJobId(r.job_id);
      setStep(5);
    },
  });

  if (isLoading || !site || !data) {
    return (
      <Page>
        <ErrorBox error={error} />
        {!error && <Spinner />}
      </Page>
    );
  }

  const set = (fn: (s: Site) => void) =>
    setSite((cur) => {
      const next = structuredClone(cur!) as Site;
      fn(next);
      return next;
    });
  const writable = can("config.write");
  const missing = data.prerequisites.filter((p) => !p.installed);

  return (
    <Page>
      <PageHeader
        icon={<Radio className="size-4.5" />}
        title="IMS setup"
        description="Configure and deploy the P-, I- and S-CSCF, the HSS and the media relay as one IMS core. Every value set here can be changed later, individually, under Configuration."
        actions={
          <div className="flex items-center gap-2">
            {data.deployed ? (
              <Badge tone="ok">deployed</Badge>
            ) : (
              <Badge>not deployed</Badge>
            )}
            <HistoryButton kind="site" />
            {writable && (
              <Button
                variant="outline"
                size="sm"
                loading={save.isPending}
                onClick={() => save.mutate(site)}
              >
                <Save className="size-3.5" /> Save draft
              </Button>
            )}
          </div>
        }
      />
      <ErrorBox error={save.error} className="mb-4" />
      {missing.length > 0 && (
        <Callout
          tone="warn"
          title="Software missing on this host"
          className="mb-4"
        >
          <ul className="list-disc pl-5">
            {missing.map((m) => (
              <li key={m.name}>
                {m.name}: {m.detail}
              </li>
            ))}
          </ul>
        </Callout>
      )}

      <div className="grid gap-5 lg:grid-cols-[220px_1fr]">
        <nav className="space-y-0.5">
          {steps.map((s, i) => {
            const Icon = s.icon;
            return (
              <button
                key={s.key}
                disabled={(i === 5 && !jobId) || deploy.isPending}
                onClick={() => setStep(i)}
                className={cn(
                  "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-[13px] transition-colors disabled:opacity-40",
                  step === i
                    ? "bg-surface-3 font-medium text-fg"
                    : "text-fg-muted hover:bg-surface-2 hover:text-fg",
                )}
              >
                <span
                  className={cn(
                    "grid size-5 place-items-center rounded-full border text-[11px]",
                    step === i
                      ? "border-accent text-accent"
                      : "border-line-strong",
                  )}
                >
                  {i + 1}
                </span>
                <Icon className="size-3.5" />
                {s.title}
              </button>
            );
          })}
        </nav>

        <div className="min-w-0">
          {step === 0 && (
            <div className="space-y-4">
              <IdentityStep site={site} set={set} />
              <DNSCard site={site} set={set} />
            </div>
          )}
          {step === 1 && (
            <AddressStep site={site} set={set} addresses={data.addresses} />
          )}
          {step === 2 && <CoreStep site={site} set={set} />}
          {step === 3 && <ServicesStep site={site} set={set} />}
          {step === 4 && (
            <ReviewStep
              site={site}
              canDeploy={writable && missing.length === 0}
              deploying={deploy.isPending}
              onDeploy={(overwrite) =>
                deploy.mutate({
                  s: site,
                  overwrite,
                  ackVersion: gate.record ? ack.data?.version : undefined,
                })
              }
              error={deploy.error}
              gate={{
                blocked: gate.reason,
                node: (
                  <EmergencyAckCard
                    ack={ack.data}
                    error={ack.error}
                    ticked={ackTicked}
                    onTick={setAckTicked}
                    disabled={!writable}
                  />
                ),
              }}
            />
          )}
          {step === 5 && <DeployStep jobId={jobId} onBack={() => setStep(4)} />}

          {step < 4 && (
            <div className="mt-4 flex justify-between">
              <Button
                variant="ghost"
                disabled={step === 0}
                onClick={() => setStep(step - 1)}
              >
                <ChevronLeft className="size-4" /> Back
              </Button>
              <Button onClick={() => setStep(step + 1)}>
                {step === 3 ? "Review" : "Next"}{" "}
                <ChevronRight className="size-4" />
              </Button>
            </div>
          )}
        </div>
      </div>
    </Page>
  );
}

type StepProps = { site: Site; set: (fn: (s: Site) => void) => void };

function IdentityStep({ site, set }: StepProps) {
  const d = derived(site);
  return (
    <Card>
      <CardHeader
        title="Network identity"
        description="The PLMN and the names the IMS core uses. They must match what the packet core and the SIMs use."
      />
      <div className="grid gap-4 p-4 sm:grid-cols-2">
        <Field
          label="MCC"
          hint="Mobile country code, 3 digits (001 for test networks)"
        >
          <Input
            value={site.mcc}
            maxLength={3}
            inputMode="numeric"
            onChange={(e) =>
              set((s) => void (s.mcc = e.target.value.replace(/\D/g, "")))
            }
          />
        </Field>
        <Field
          label="MNC"
          hint="Mobile network code, 2 or 3 digits, as on the SIM"
        >
          <Input
            value={site.mnc}
            maxLength={3}
            inputMode="numeric"
            onChange={(e) =>
              set((s) => void (s.mnc = e.target.value.replace(/\D/g, "")))
            }
          />
        </Field>
        <Field
          label="IMS domain"
          hint="Home network domain of IMPIs/IMPUs. Leave empty for the 3GPP default."
        >
          <Input
            className="mono"
            value={site.domain}
            placeholder={d.domain}
            onChange={(e) =>
              set((s) => void (s.domain = e.target.value.trim()))
            }
          />
        </Field>
        <Field
          label="EPC realm"
          hint="Diameter realm of the packet core (PCRF, OCS)."
        >
          <Input
            className="mono"
            value={site.epc_realm}
            placeholder={d.epc}
            onChange={(e) =>
              set((s) => void (s.epc_realm = e.target.value.trim()))
            }
          />
        </Field>
        <Field
          label="5GC domain"
          hint="Names of 5G core functions (SCP, PCF), TS 23.003 §28."
        >
          <Input
            className="mono"
            value={site.domain_5gc}
            placeholder={d.fivegc}
            onChange={(e) =>
              set((s) => void (s.domain_5gc = e.target.value.trim()))
            }
          />
        </Field>
      </div>
      <div className="border-t border-line px-4 py-3 text-[12.5px] text-fg-muted">
        UEs register as{" "}
        <span className="mono text-fg">sip:&lt;IMSI&gt;@{d.domain || "…"}</span>
        . The configuration refers to host names such as{" "}
        <span className="mono text-fg">pcscf.{d.domain || "…"}</span>, not
        addresses.
      </div>
    </Card>
  );
}

function DNSCard({ site, set }: StepProps) {
  const d = derived(site);
  const bind = site.dns.mode === "bind";
  const [serve, setServe] = useState(site.dns.serve_ips.join(", "));
  const [key, setKey] = useState(JSON.stringify(site));
  useEffect(() => {
    const t = setTimeout(() => setKey(JSON.stringify(site)), 400);
    return () => clearTimeout(t);
  }, [site]);
  const { data: names } = useQuery({
    queryKey: ["ims-names", key],
    queryFn: () =>
      unwrap(api.POST("/ims/site/names", { body: JSON.parse(key) as Site })),
    placeholderData: keepPreviousData,
  });
  return (
    <>
      <Card>
        <CardHeader
          title="Name resolution"
          description="Every IMS function has a 3GPP-style DNS name (TS 23.003), and the configuration refers to functions by name. Only listen and bind addresses stay numeric."
        />
        <div className="space-y-4 p-4">
          <Segmented
            value={site.dns.mode}
            onChange={(v) => set((s) => void (s.dns.mode = v))}
            options={[
              { value: "bind", label: "DNS server (BIND)" },
              { value: "hosts", label: "/etc/hosts" },
            ]}
          />
          {bind ? (
            <>
              <p className="text-[12.5px] text-fg-muted">
                A local BIND server is authoritative for{" "}
                <span className="mono text-fg">{d.domain || "…"}</span>,{" "}
                <span className="mono text-fg">{d.epc || "…"}</span> and{" "}
                <span className="mono text-fg">{d.fivegc || "…"}</span>, with A,
                SIP NAPTR/SRV and Diameter SRV records (RFC 3263, RFC 6733).
                This host sends only those zones to it; it is not a general
                resolver.
              </p>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field
                  label="Also answer on"
                  hint="Addresses, comma-separated, e.g. so the packet core can use these zones. 127.0.0.1 is always used."
                >
                  <Input
                    className="mono"
                    value={serve}
                    placeholder="none"
                    onChange={(e) => {
                      setServe(e.target.value);
                      const ips = e.target.value
                        .split(/[\s,]+/)
                        .filter(Boolean);
                      set((s) => void (s.dns.serve_ips = ips));
                    }}
                  />
                </Field>
                <Field label="Record TTL (s)">
                  <Input
                    type="number"
                    value={site.dns.ttl}
                    onChange={(e) =>
                      set((s) => void (s.dns.ttl = num(e.target.value)))
                    }
                  />
                </Field>
              </div>
            </>
          ) : (
            <p className="text-[12.5px] text-fg-muted">
              The names below are written to a managed block in /etc/hosts.
              Nothing outside this host can resolve them.
            </p>
          )}
          <div className="overflow-hidden rounded-md border border-line">
            <Table>
              <thead>
                <tr>
                  <Th>Name</Th>
                  <Th>Address</Th>
                  <Th>Published in</Th>
                </tr>
              </thead>
              <tbody>
                {(names ?? []).map((n) => (
                  <tr key={n.name}>
                    <Td className="mono text-[12.5px]">{n.name}</Td>
                    <Td className="mono text-[12.5px]">{n.address}</Td>
                    <Td className="text-[12.5px] text-fg-muted">
                      {n.zone ? `zone ${n.zone}` : "/etc/hosts"}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
          <p className="text-[12px] text-fg-subtle">
            Functions whose address isn't set yet (PCRF, SCP, PCF, OCS, SMSC)
            get their name once you enter it.
          </p>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Database"
          description="The local MariaDB that the CSCFs and the HSS use."
        />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field
            label="Connection limit"
            hint="Each Kamailio process keeps its own connection; the P-CSCF alone uses about 110. Raised live on deploy, no restart."
          >
            <Input
              type="number"
              value={site.database?.max_connections ?? 1000}
              onChange={(e) =>
                set(
                  (s) =>
                    void (s.database = {
                      ...s.database,
                      max_connections: num(e.target.value),
                    }),
                )
              }
            />
          </Field>
        </div>
      </Card>
    </>
  );
}

function AddressStep({
  site,
  set,
  addresses,
}: StepProps & { addresses: AddressOption[] }) {
  const known = addresses.some((a) => a.address === site.pcscf.ip);
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="UE-facing address"
          description="The address the packet core hands to UEs as their P-CSCF. SIP signalling, IPsec and RTP media use it."
        />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field
            label="P-CSCF address"
            hint={
              addresses.length
                ? "Addresses configured on this host"
                : "No addresses found on this host"
            }
          >
            <Select
              value={known ? site.pcscf.ip : site.pcscf.ip ? "__other" : ""}
              onChange={(e) =>
                set(
                  (s) =>
                    void (s.pcscf.ip =
                      e.target.value === "__other"
                        ? s.pcscf.ip
                        : e.target.value),
                )
              }
            >
              <option value="">Choose an address…</option>
              {addresses.map((a) => (
                <option key={a.interface + a.address} value={a.address}>
                  {a.address}/{a.prefix} on {a.interface}
                  {a.up ? "" : " (down)"}
                </option>
              ))}
              <option value="__other">Other…</option>
            </Select>
          </Field>
          {!known && site.pcscf.ip !== "" && (
            <Field
              label="Other address"
              hint="Must be configured on this host before deploying."
            >
              <Input
                className="mono"
                value={site.pcscf.ip}
                onChange={(e) =>
                  set((s) => void (s.pcscf.ip = e.target.value.trim()))
                }
              />
            </Field>
          )}
          <Field label="SIP port">
            <Input
              type="number"
              value={site.pcscf.port}
              onChange={(e) =>
                set((s) => void (s.pcscf.port = num(e.target.value)))
              }
            />
          </Field>
          <Field
            label="Media address"
            hint="Leave empty to use the P-CSCF address."
          >
            <Input
              className="mono"
              value={site.media.ip}
              placeholder={site.pcscf.ip}
              onChange={(e) =>
                set((s) => void (s.media.ip = e.target.value.trim()))
              }
            />
          </Field>
          <Field label="RTP port range">
            <div className="flex items-center gap-2">
              <Input
                type="number"
                value={site.media.port_min}
                onChange={(e) =>
                  set((s) => void (s.media.port_min = num(e.target.value)))
                }
              />
              <span className="text-fg-subtle">–</span>
              <Input
                type="number"
                value={site.media.port_max}
                onChange={(e) =>
                  set((s) => void (s.media.port_max = num(e.target.value)))
                }
              />
            </div>
          </Field>
          <Field
            label="Media DSCP/TOS"
            hint="184 = EF (46), the usual marking for voice."
          >
            <Input
              type="number"
              value={site.media.tos}
              onChange={(e) =>
                set((s) => void (s.media.tos = num(e.target.value)))
              }
            />
          </Field>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="IPsec (3GPP TS 33.203)"
          description="Protects SIP between UE and P-CSCF. VoLTE handsets expect it; turn it off only for test clients."
          actions={
            <Switch
              checked={site.pcscf.ipsec}
              onCheckedChange={(v) => set((s) => void (s.pcscf.ipsec = v))}
            />
          }
        />
        {site.pcscf.ipsec && (
          <div className="grid gap-4 p-4 sm:grid-cols-3">
            <Field
              label="Protected client port"
              hint="First port; one per connection"
            >
              <Input
                type="number"
                value={site.pcscf.ipsec_client_port}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.pcscf.ipsec_client_port = num(e.target.value)),
                  )
                }
              />
            </Field>
            <Field label="Protected server port">
              <Input
                type="number"
                value={site.pcscf.ipsec_server_port}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.pcscf.ipsec_server_port = num(e.target.value)),
                  )
                }
              />
            </Field>
            <Field label="Port pairs">
              <Input
                type="number"
                value={site.pcscf.ipsec_max_conn}
                onChange={(e) =>
                  set(
                    (s) => void (s.pcscf.ipsec_max_conn = num(e.target.value)),
                  )
                }
              />
            </Field>
          </div>
        )}
      </Card>
      <Card>
        <CardHeader
          title="Internal addresses"
          description="Host-local addresses of the other roles (127.0.0.0/8 needs no interface set-up). Change them only to avoid a clash."
        />
        <div className="overflow-x-auto p-4">
          <Table>
            <thead>
              <tr>
                <Th>Role</Th>
                <Th>Address</Th>
                <Th>SIP port</Th>
                <Th>Diameter port</Th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <Td>I-CSCF</Td>
                <Td>
                  <Input
                    className="mono"
                    value={site.icscf.ip}
                    onChange={(e) =>
                      set((s) => void (s.icscf.ip = e.target.value.trim()))
                    }
                  />
                </Td>
                <Td>
                  <Input
                    type="number"
                    value={site.icscf.port}
                    onChange={(e) =>
                      set((s) => void (s.icscf.port = num(e.target.value)))
                    }
                  />
                </Td>
                <Td>
                  <Input
                    type="number"
                    value={site.icscf.diameter_port}
                    onChange={(e) =>
                      set(
                        (s) =>
                          void (s.icscf.diameter_port = num(e.target.value)),
                      )
                    }
                  />
                </Td>
              </tr>
              <tr>
                <Td>S-CSCF</Td>
                <Td>
                  <Input
                    className="mono"
                    value={site.scscf.ip}
                    onChange={(e) =>
                      set((s) => void (s.scscf.ip = e.target.value.trim()))
                    }
                  />
                </Td>
                <Td>
                  <Input
                    type="number"
                    value={site.scscf.port}
                    onChange={(e) =>
                      set((s) => void (s.scscf.port = num(e.target.value)))
                    }
                  />
                </Td>
                <Td>
                  <Input
                    type="number"
                    value={site.scscf.diameter_port}
                    onChange={(e) =>
                      set(
                        (s) =>
                          void (s.scscf.diameter_port = num(e.target.value)),
                      )
                    }
                  />
                </Td>
              </tr>
              <tr>
                <Td>HSS</Td>
                <Td>
                  <Input
                    className="mono"
                    value={site.hss.ip}
                    onChange={(e) =>
                      set((s) => void (s.hss.ip = e.target.value.trim()))
                    }
                  />
                </Td>
                <Td className="text-fg-subtle">—</Td>
                <Td>
                  <Input
                    type="number"
                    value={site.hss.diameter_port}
                    onChange={(e) =>
                      set(
                        (s) => void (s.hss.diameter_port = num(e.target.value)),
                      )
                    }
                  />
                </Td>
              </tr>
              <tr>
                <Td>P-CSCF</Td>
                <Td className="mono text-fg-muted">{site.pcscf.ip || "—"}</Td>
                <Td className="mono text-fg-muted">{site.pcscf.port}</Td>
                <Td>
                  <Input
                    type="number"
                    value={site.pcscf.diameter_port}
                    onChange={(e) =>
                      set(
                        (s) =>
                          void (s.pcscf.diameter_port = num(e.target.value)),
                      )
                    }
                  />
                </Td>
              </tr>
            </tbody>
          </Table>
        </div>
      </Card>
    </div>
  );
}

function CopyBlock({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  return (
    <div className="relative">
      <pre className="mono overflow-x-auto rounded-md border border-line bg-bg p-3 text-[12px] leading-relaxed">
        {text}
      </pre>
      <Button
        variant="ghost"
        size="icon"
        className="absolute top-1.5 right-1.5"
        title="Copy"
        onClick={() => {
          void navigator.clipboard?.writeText(text);
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        }}
      >
        {done ? (
          <CheckCircle2 className="size-3.5 text-ok" />
        ) : (
          <Copy className="size-3.5" />
        )}
      </Button>
    </div>
  );
}

function CoreStep({ site, set }: StepProps) {
  const d = derived(site);
  const open5gsPreset = () =>
    set((s) => {
      s.rx.enabled = true;
      s.rx.peer_fqdn = "pcrf.localdomain";
      s.rx.realm = "localdomain";
      s.rx.port = 3868;
    });
  return (
    <div className="space-y-4">
      <Callout tone="info" title="EasyIMS never changes the packet core">
        The values below tell the IMS core how to reach it. The settings the
        packet core needs in return are listed at the bottom of this page.
      </Callout>
      <Card>
        <CardHeader
          title="Rx to the PCRF (4G)"
          description="The P-CSCF asks the PCRF for a dedicated bearer (QCI 1) for each call."
          actions={
            <Switch
              checked={site.rx.enabled}
              onCheckedChange={(v) => set((s) => void (s.rx.enabled = v))}
            />
          }
        />
        {site.rx.enabled && (
          <div className="space-y-4 p-4">
            <div className="flex items-center gap-2 text-[12.5px] text-fg-muted">
              Preset:
              <Button size="sm" variant="outline" onClick={open5gsPreset}>
                Open5GS defaults
              </Button>
              <span>pcrf.localdomain, realm localdomain, port 3868</span>
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="PCRF address"
                hint="IP address the P-CSCF connects to"
              >
                <Input
                  className="mono"
                  value={site.rx.peer_ip}
                  onChange={(e) =>
                    set((s) => void (s.rx.peer_ip = e.target.value.trim()))
                  }
                />
              </Field>
              <Field label="PCRF Diameter port">
                <Input
                  type="number"
                  value={site.rx.port}
                  onChange={(e) =>
                    set((s) => void (s.rx.port = num(e.target.value)))
                  }
                />
              </Field>
              <Field
                label="PCRF Diameter identity"
                hint="Must equal the PCRF's Origin-Host"
              >
                <Input
                  className="mono"
                  value={site.rx.peer_fqdn}
                  placeholder={d.pcrf}
                  onChange={(e) =>
                    set((s) => void (s.rx.peer_fqdn = e.target.value.trim()))
                  }
                />
              </Field>
              <Field label="PCRF realm">
                <Input
                  className="mono"
                  value={site.rx.realm}
                  placeholder={d.realm}
                  onChange={(e) =>
                    set((s) => void (s.rx.realm = e.target.value.trim()))
                  }
                />
              </Field>
            </div>
          </div>
        )}
      </Card>
      <Card>
        <CardHeader
          title="N5 to the PCF (5G)"
          description="For VoNR the P-CSCF uses Npcf_PolicyAuthorization through an SCP. With Rx also on, Rx is tried first."
          actions={
            <Switch
              checked={site.n5.enabled}
              onCheckedChange={(v) => set((s) => void (s.n5.enabled = v))}
            />
          }
        />
        {site.n5.enabled && (
          <div className="grid gap-4 p-4 sm:grid-cols-3">
            <Field label="SCP address">
              <Input
                className="mono"
                value={site.n5.scp_ip}
                onChange={(e) =>
                  set((s) => void (s.n5.scp_ip = e.target.value.trim()))
                }
              />
            </Field>
            <Field label="SCP port">
              <Input
                type="number"
                value={site.n5.scp_port}
                onChange={(e) =>
                  set((s) => void (s.n5.scp_port = num(e.target.value)))
                }
              />
            </Field>
            <Field
              label="P-CSCF HTTP/2 port"
              hint="Local port for PCF notifications"
            >
              <Input
                type="number"
                value={site.n5.bind_port}
                onChange={(e) =>
                  set((s) => void (s.n5.bind_port = num(e.target.value)))
                }
              />
            </Field>
            <Field
              label="PCF address"
              hint={`Optional; publishes pcf.${d.fivegc || "…"}. Set it when the PCF is not on the SCP's address: its notifications come straight from it`}
            >
              <Input
                className="mono"
                value={site.n5.pcf_ip}
                onChange={(e) =>
                  set((s) => void (s.n5.pcf_ip = e.target.value.trim()))
                }
              />
            </Field>
            <Field
              label="Audio QoS reference"
              hint="Optional; must be in the PCF's qos_profiles"
            >
              <Input
                className="mono"
                placeholder="By media type (5QI 1)"
                value={site.n5.qos_reference_audio ?? ""}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.n5.qos_reference_audio = e.target.value.trim()),
                  )
                }
              />
            </Field>
            <Field
              label="Video QoS reference"
              hint="Optional; must be in the PCF's qos_profiles"
            >
              <Input
                className="mono"
                placeholder="By media type (5QI 2)"
                value={site.n5.qos_reference_video ?? ""}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.n5.qos_reference_video = e.target.value.trim()),
                  )
                }
              />
            </Field>
            <div className="flex items-start gap-3 sm:col-span-3">
              <Switch
                checked={site.n5.registration_session ?? true}
                onCheckedChange={(v) =>
                  set((s) => void (s.n5.registration_session = v))
                }
                label="Signalling session at registration"
              />
              <div className="text-[13px]">
                <div className="font-medium">
                  Signalling session at registration
                </div>
                <p className="text-fg-muted">
                  Create an N5 application session for each registered 5G
                  UE&apos;s IMS signalling (no media, no QoS flow change), kept
                  while it stays registered. The PCF then tells the P-CSCF when
                  the UE&apos;s PDU session ends.
                </p>
              </div>
            </div>
          </div>
        )}
      </Card>
      <WiFiCard site={site} set={set} />
      <Card>
        <CardHeader
          title="Charging (OCS)"
          description={`Optional. Publishes ocs.${d.epc || "…"} for the S-CSCF's Ro interface; online charging itself stays off.`}
        />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field label="OCS address">
            <Input
              className="mono"
              value={site.ocs.ip}
              onChange={(e) =>
                set((s) => void (s.ocs.ip = e.target.value.trim()))
              }
            />
          </Field>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="What the packet core needs"
          description="Make these changes on the Open5GS host yourself."
        />
        <div className="space-y-4 p-4 text-[13px]">
          <div className="space-y-1.5">
            <p>
              <span className="mono">smf.yaml</span>: hand the P-CSCF address to
              UEs on the <span className="mono">ims</span> APN/DNN.
            </p>
            <CopyBlock
              text={`smf:\n  p-cscf:\n    - ${site.pcscf.ip || "<P-CSCF address>"}`}
            />
          </div>
          {site.rx.enabled && (
            <div className="space-y-1.5">
              <p>
                <span className="mono">/etc/freeDiameter/pcrf.conf</span>: the
                PCRF only accepts known peers.
              </p>
              <CopyBlock
                text={`ConnectPeer = "pcscf.${d.domain || "<ims-domain>"}" { ConnectTo = "${site.pcscf.ip || "<P-CSCF address>"}"; Port = ${site.pcscf.diameter_port}; No_TLS; };`}
              />
            </div>
          )}
          <p className="text-fg-muted">
            Subscribers need the <span className="mono">ims</span> APN/DNN
            (QCI/5QI 5) and the same IMSI, K and OPc in Open5GS and in the IMS
            HSS.
          </p>
        </div>
      </Card>
    </div>
  );
}

/**
 * WiFiCard is how the IMS treats phones that call over Wi-Fi (ADR-0028):
 * per-call QoS, and the optional read-only ePDG check shown on Health.
 */
function WiFiCard({ site, set }: StepProps) {
  const w = site.wifi;
  const probe = w.epdg_probe;
  const plmnName = epdgName(site.mcc, site.mnc);
  const addrErr = epdgAddressError(probe.address);
  const resErr = resolverError(probe.resolver);
  const noPolicy = w.qos === "cellular" && !site.rx.enabled && !site.n5.enabled;
  return (
    <Card>
      <CardHeader
        title="Wi-Fi calling"
        description="Phones can call over Wi-Fi through the packet core's ePDG (evolved Packet Data Gateway), which ends an encrypted tunnel the phone opens over the internet. The phone then registers with the P-CSCF, this IMS's entry point, as it does on LTE. EasyIMS never sets up the ePDG: these settings are how the IMS treats those phones."
      />
      <div className="space-y-4 p-4">
        <Field
          label="QoS for phones on Wi-Fi"
          hint="QoS (quality of service) here means a voice bearer: a path through the packet core reserved for one call. Changing this restarts the P-CSCF."
        >
          <Select
            className="w-full"
            value={w.qos}
            onChange={(e) =>
              set(
                (s) =>
                  void (s.wifi.qos = e.target.value as Site["wifi"]["qos"]),
              )
            }
          >
            <option value="off">
              Off: calls use the tunnel&apos;s default bearer (recommended)
            </option>
            <option value="cellular">
              Same as cellular: a voice bearer per call over Rx/N5. The ePDG
              must support dedicated bearers (vectorcore-ePDG does, osmo-epdg doesn&apos;t).
            </option>
          </Select>
        </Field>
        {noPolicy && (
          <Callout tone="warn">
            Rx and N5 are both off, so calls on Wi-Fi get no voice bearer
            either way. Turn one of them on above, or leave QoS off.
          </Callout>
        )}

        <div className="flex items-start gap-3">
          <Switch
            checked={probe.enabled}
            onCheckedChange={(v) =>
              set((s) => void (s.wifi.epdg_probe.enabled = v))
            }
            label="ePDG check"
          />
          <div className="text-[13px]">
            <div className="font-medium">ePDG check</div>
            <p className="text-fg-muted">
              Shows on the Health page whether phones can find and reach the
              ePDG. It is read-only: one DNS lookup of the ePDG&apos;s name,
              then one IKE_SA_INIT to each address, the first message of the
              IKEv2 (Internet Key Exchange) handshake a phone sends to open its
              tunnel. No tunnel is set up and nothing changes on the ePDG. The
              result is kept for a minute. This changes no files and restarts
              nothing.
            </p>
          </div>
        </div>
        {(probe.enabled || addrErr || resErr) && (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field
              label="ePDG address"
              error={addrErr}
              hint="An IP address or host name. Leave empty to check the name phones build from the MCC and MNC."
            >
              <Input
                className="mono"
                value={probe.address}
                placeholder={plmnName}
                aria-invalid={!!addrErr}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.wifi.epdg_probe.address = e.target.value.trim()),
                  )
                }
              />
            </Field>
            <Field
              label="DNS server"
              error={resErr}
              hint="Ideally the one your Wi-Fi network gives phones, such as the router's address: phones look the ePDG up there. Leave empty to use this host's resolver."
            >
              <Input
                className="mono"
                value={probe.resolver}
                placeholder="This host's resolver"
                aria-invalid={!!resErr}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.wifi.epdg_probe.resolver = e.target.value.trim()),
                  )
                }
              />
            </Field>
          </div>
        )}

        <Callout tone="neutral" title="Before offering Wi-Fi calling">
          <ul className="list-disc space-y-1 pl-4">
            <li>
              Emergency calls can&apos;t complete over Wi-Fi: EasyIMS refuses
              every emergency call (design record ADR-0020), so the phone has
              to place it over a mobile network instead.
            </li>
            <li>
              In the US, an operator that offers Wi-Fi calling with PSTN service
              (calls to and from ordinary phone numbers) must collect a
              Registered Location for each line (47 CFR 9.11).
            </li>
          </ul>
        </Callout>
      </div>
      <ul className="list-disc space-y-1.5 border-t border-line py-3 pr-4 pl-8 text-[12.5px] text-fg-muted">
        <li>
          There is no Wi-Fi APN (access point name) or Wi-Fi address pool.
          Phones on Wi-Fi get their address from the IMS APN&apos;s pool, as on
          LTE. A registration over Wi-Fi from outside the UE (phone) address
          pools declared under{" "}
          <Link to="/network" search={{ tab: "routes" }} className="text-accent hover:underline">
            Network → Routes
          </Link>{" "}
          is refused: it means the ePDG used another APN.
        </li>
        <li>
          IPv6: keep the IMS APN IPv4-only. The P-CSCF listens on IPv4, and a
          phone on Wi-Fi prefers IPv6 when the APN offers it.
        </li>
      </ul>
    </Card>
  );
}

function ServicesStep({ site, set }: StepProps) {
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader title="Registration" />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field
            label="Authentication"
            hint="What the S-CSCF asks the HSS for when it challenges a REGISTER. HSS-Selected lets the HSS choose (pyHSS chooses IMS AKA); AKAv1-MD5 asks for IMS AKA. MD5 digest is not offered: pyHSS would answer it with the subscriber's secret key K, and SIM-based UEs use IMS AKA."
          >
            <Select
              value={site.scscf.auth_algorithm}
              onChange={(e) =>
                set(
                  (s) =>
                    void (s.scscf.auth_algorithm = e.target
                      .value as Site["scscf"]["auth_algorithm"]),
                )
              }
            >
              <option value="HSS-Selected">HSS-Selected</option>
              <option value="AKAv1-MD5">AKAv1-MD5</option>
            </Select>
          </Field>
          <Field label="Maximum registration time (s)">
            <Input
              type="number"
              value={site.pcscf.registration_expires}
              onChange={(e) =>
                set(
                  (s) =>
                    void (s.pcscf.registration_expires = num(e.target.value)),
                )
              }
            />
          </Field>
          <Field label="P-CSCF TCP workers">
            <Input
              type="number"
              value={site.pcscf.tcp_processes}
              onChange={(e) =>
                set((s) => void (s.pcscf.tcp_processes = num(e.target.value)))
              }
            />
          </Field>
          <Field label="S-CSCF TCP workers">
            <Input
              type="number"
              value={site.scscf.tcp_processes}
              onChange={(e) =>
                set((s) => void (s.scscf.tcp_processes = num(e.target.value)))
              }
            />
          </Field>
          <div className="sm:col-span-2">
            <Switch
              checked={site.pcscf.nat_ping}
              onCheckedChange={(v) => set((s) => void (s.pcscf.nat_ping = v))}
              label="Keep NAT bindings open (OPTIONS pings to registered UEs)"
            />
          </div>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Application server"
          description="Published in DNS as tas.<domain> (A and SIP SRV records) and named in the SIP trace. The S-CSCF sends a request there only when a subscriber's iFC names sip:tas.<domain>; EasyIMS's default iFCs don't. Leave the address empty until you run one."
        />
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field label="AS address">
            <Input
              className="mono"
              value={site.scscf.as_ip}
              onChange={(e) =>
                set((s) => void (s.scscf.as_ip = e.target.value.trim()))
              }
            />
          </Field>
          <Field label="AS port">
            <Input
              type="number"
              value={site.scscf.as_port}
              onChange={(e) =>
                set((s) => void (s.scscf.as_port = num(e.target.value)))
              }
            />
          </Field>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="SMS over IMS"
          description={
            <>
              The S-CSCF relays SMS (SIP MESSAGE) to the SMSC: the built-in
              one on this host, or an external SMSC. The built-in SMSC's
              settings, messages and queue are on the{" "}
              <Link to="/sms" className="text-accent hover:underline">
                SMS page
              </Link>
              .
            </>
          }
          actions={
            <Switch
              checked={site.smsc.enabled}
              onCheckedChange={(v) => set((s) => void (s.smsc.enabled = v))}
            />
          }
        />
        {site.smsc.enabled && (
          <div className="px-4 pt-4">
            <Segmented
              value={site.smsc.mode === "external" ? "external" : "builtin"}
              onChange={(v) => set((s) => void (s.smsc.mode = v))}
              options={[
                { value: "builtin", label: "Built-in SMSC" },
                { value: "external", label: "External SMSC" },
              ]}
            />
          </div>
        )}
        {site.smsc.enabled && site.smsc.mode === "external" && (
          <div className="grid gap-4 p-4 sm:grid-cols-2">
            <Field label="SMSC address">
              <Input
                className="mono"
                value={site.smsc.ip}
                onChange={(e) =>
                  set((s) => void (s.smsc.ip = e.target.value.trim()))
                }
              />
            </Field>
            <Field label="SMSC port">
              <Input
                type="number"
                value={site.smsc.port}
                onChange={(e) =>
                  set((s) => void (s.smsc.port = num(e.target.value)))
                }
              />
            </Field>
          </div>
        )}
        {site.smsc.enabled && site.smsc.mode !== "external" && (
          <p className="p-4 text-[12.5px] text-fg-muted">
            The built-in SMSC listens on{" "}
            <span className="mono">
              {site.smsc.ip}:{site.smsc.port}
            </span>{" "}
            (loopback). Its other settings are on the{" "}
            <Link to="/sms" search={{ section: "settings" }} className="text-accent hover:underline">
              SMS page
            </Link>
            .
          </p>
        )}
      </Card>
      <MonitoringCard site={site} set={set} />
    </div>
  );
}

const metricsPorts: {
  key: keyof Metrics["ports"];
  label: string;
  hint?: string;
}[] = [
  { key: "prometheus", label: "Prometheus", hint: "Web and API" },
  { key: "node", label: "Host", hint: "Node exporter" },
  { key: "pcscf", label: "P-CSCF", hint: "Kamailio statistics" },
  { key: "icscf", label: "I-CSCF", hint: "Kamailio statistics" },
  { key: "scscf", label: "S-CSCF", hint: "Kamailio statistics" },
  { key: "media", label: "Media", hint: "rtpengine /metrics" },
  { key: "hss", label: "HSS", hint: "pyHSS metric service" },
  { key: "tas", label: "TAS", hint: "Kamailio statistics (MMTel)" },
  { key: "mariadb", label: "MariaDB", hint: "MariaDB exporter" },
  { key: "redis", label: "Redis", hint: "Redis exporter" },
];

function MonitoringCard({ site, set }: StepProps) {
  const m = site.metrics;
  return (
    <Card>
      <CardHeader
        title="Monitoring"
        description="Prometheus collects metrics from every IMS function and the host; Grafana shows them under Dashboards. Every metrics endpoint listens on 127.0.0.1 only."
        actions={
          <Switch
            checked={m.enabled}
            onCheckedChange={(v) => set((s) => void (s.metrics.enabled = v))}
            label="Monitoring"
          />
        }
      />
      {m.enabled && (
        <div className="space-y-4 p-4">
          <div className="grid gap-4 sm:grid-cols-3">
            <Field
              label="Keep metrics for (days)"
              hint="Older samples are deleted."
            >
              <Input
                type="number"
                min={1}
                max={3650}
                value={m.retention_days}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.metrics.retention_days = num(e.target.value)),
                  )
                }
              />
            </Field>
            <Field
              label="Size limit (GB)"
              hint="0 for no limit; the oldest samples go first."
            >
              <Input
                type="number"
                min={0}
                value={m.retention_size_gb}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.metrics.retention_size_gb = num(e.target.value)),
                  )
                }
              />
            </Field>
            <Field
              label="Scrape interval (s)"
              hint="How often every endpoint is read."
            >
              <Input
                type="number"
                min={5}
                max={300}
                value={m.scrape_interval}
                onChange={(e) =>
                  set(
                    (s) =>
                      void (s.metrics.scrape_interval = num(e.target.value)),
                  )
                }
              />
            </Field>
          </div>
          <div>
            <p className="label-caps mb-2">Loopback ports</p>
            <div className="grid gap-4 sm:grid-cols-3 lg:grid-cols-5">
              {metricsPorts.map((p) => (
                <Field key={p.key} label={p.label} hint={p.hint}>
                  <Input
                    type="number"
                    min={1024}
                    max={65535}
                    value={m.ports[p.key]}
                    onChange={(e) =>
                      set(
                        (s) =>
                          void (s.metrics.ports[p.key] = num(e.target.value)),
                      )
                    }
                  />
                </Field>
              ))}
            </div>
          </div>
        </div>
      )}
    </Card>
  );
}
