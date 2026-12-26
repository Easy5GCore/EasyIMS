// The Overview's "Access" card: the same figures for 4G (VoLTE), 5G (VoNR)
// and Wi-Fi calling, side by side. Only figures that can really be split by
// access are in a column: the UEs registered and their identities (from the
// P-CSCF's record of each UE's last REGISTER) and the calls of the last 24
// hours (call records, by the access of either side). What can't be split
// (live calls, media, IPsec, the S-CSCF's bindings) is in the "All access"
// row at the bottom.
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Radio, RadioTower, ShieldCheck, Wifi } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Dot, ErrorBox, Tip } from "@/components/ui";
import { useHealth } from "@/routes/health";
import { type Overview, useImsOverview } from "./ImsTraffic";
import { Cell, N, Split, drill, type Tone } from "./parts";
import { useLiveQuery } from "@/lib/live";

export function useCallAccess(enabled: boolean) {
  return useLiveQuery({
    topic: "status:call-access-usage",
    queryKey: ["call-access-usage"],
    queryFn: () => unwrap(api.GET("/call-records-access-usage")),
    enabled,
    refetchInterval: 5000,
  });
}

function pct(n: number, of: number) {
  return of > 0 ? `${Math.round((n / of) * 100)}%` : "—";
}

type Rat = "lte" | "nr" | "wifi";

const calls24 =
  "Calls that started in the last 24 hours with a UE on this access on either side, from the call records (the built-in test phone's calls left out). A call between two accesses counts under both, so the columns don't add up to the total of all calls.";

export function AccessCard({ o }: { o: Overview }) {
  const can = useCan();
  const usage = useCallAccess(can("cdr.read"));
  const health = useHealth(can("services.read"));
  const wifi = useQuery({
    queryKey: ["wifi"],
    queryFn: () => unwrap(api.GET("/wifi")),
    enabled: can("config.read"),
    staleTime: 30_000,
  });
  const a = o.access;
  const u = usage.data;
  const ws = wifi.data;
  const epdg = health.data?.wifi.epdg;

  type Path = { tone: Tone; text: string; tip: string };
  const paths: Record<Rat, Path> = {
    lte: !ws
      ? {
          tone: "neutral",
          text: "Rx · PCRF",
          tip: "The policy path of 4G calls: Rx to the PCRF.",
        }
      : ws.rx_enabled
        ? {
            tone: "ok",
            text: "Rx · PCRF on",
            tip: "Rx to the PCRF is on: calls on 4G ask the packet core for a dedicated voice bearer (IMS setup → Packet core).",
          }
        : {
            tone: "neutral",
            text: "Rx off",
            tip: "Rx to the PCRF is off: calls on 4G use the default bearer, with no per-call policy (IMS setup → Packet core).",
          },
    nr: !ws
      ? {
          tone: "neutral",
          text: "N5 · PCF",
          tip: "The policy path of 5G calls: N5 to the PCF.",
        }
      : ws.n5_enabled
        ? {
            tone: "ok",
            text: "N5 · PCF on",
            tip: "N5 to the PCF is on: calls on 5G ask the packet core for a QoS flow (IMS setup → Packet core).",
          }
        : {
            tone: "neutral",
            text: "N5 off",
            tip: "N5 to the PCF is off: calls on 5G use the default flow, with no per-call policy (IMS setup → Packet core).",
          },
    wifi:
      a.available && a.wrong_apn > 0
        ? {
            tone: "warn",
            text: `${a.wrong_apn} refused`,
            tip: "Phones on Wi-Fi that the P-CSCF refused in the last day because the ePDG gave them an address outside the IMS pool. The Wi-Fi Calling page says what to fix.",
          }
        : epdg?.status === "fail"
          ? {
              tone: "err",
              text: "ePDG unreachable",
              tip: `The ePDG check failed: ${epdg.summary}`,
            }
          : epdg?.status === "warn"
            ? {
                tone: "warn",
                text: "ePDG warning",
                tip: `The ePDG check: ${epdg.summary}`,
              }
            : epdg?.status === "ok"
              ? {
                  tone: "ok",
                  text: "ePDG reachable",
                  tip: `The ePDG check: ${epdg.summary}`,
                }
              : a.available
                ? {
                    tone: "ok",
                    text: "Registrations allowed",
                    tip: "The P-CSCF accepts Wi-Fi registrations and has refused none in the last day. (Turn on the ePDG check on the Wi-Fi Calling page to see whether the ePDG itself answers.)",
                  }
                : {
                    tone: "neutral",
                    text: "Not known",
                    tip: a.reason ?? "The P-CSCF can't be read.",
                  },
  };

  const cols: {
    rat: Rat;
    title: string;
    icon: React.ReactNode;
    n: number;
    impus: number;
    calls?: { calls: number; answered: number; failed: number };
    ratName: string;
  }[] = [
    {
      rat: "lte",
      title: "4G · VoLTE",
      icon: <Radio />,
      n: a.lte,
      impus: a.lte_impus,
      calls: u?.lte,
      ratName: "LTE (4G)",
    },
    {
      rat: "nr",
      title: "5G · VoNR",
      icon: <RadioTower />,
      n: a.nr,
      impus: a.nr_impus,
      calls: u?.nr,
      ratName: "5G NR",
    },
    {
      rat: "wifi",
      title: "VoWiFi",
      icon: <Wifi />,
      n: a.wifi,
      impus: a.wifi_impus,
      calls: u?.wifi,
      ratName: "Wi-Fi",
    },
  ];

  const total = a.lte + a.nr + a.wifi;
  const reg = o.registered;
  const calls = o.calls;
  const ipsec = o.ipsec;
  const fig = (c: typeof reg, label: string) =>
    c.figures.find((f) => f.label === label)?.value;

  return (
    <div className="panel mb-4 overflow-hidden">
      <div className="flex items-center gap-2 px-4 py-2.5">
        <h2 className="label-caps">Access</h2>
        <span className="text-[12px] text-fg-subtle">
          4G, 5G and Wi-Fi calling side by side
        </span>
        <span className="ml-auto flex items-center gap-4">
          {can("cdr.read") && (
            <Link to="/call-records" className={drill}>
              Call records
            </Link>
          )}
          <Link to="/wifi" className={drill}>
            Wi-Fi Calling
          </Link>
          {can("subscribers.read") && (
            <Link to="/subscribers" className={drill}>
              Subscribers
            </Link>
          )}
        </span>
      </div>
      <Split className="border-t border-line xl:grid-cols-3">
        {cols.map((c) => {
          const p = paths[c.rat];
          const none = !a.available;
          const cu = c.calls;
          return (
            <div key={c.rat} className="flex min-w-0 flex-col bg-surface">
              <div className="flex items-center gap-2 px-4 py-2.5">
                <span className="grid size-7 place-items-center rounded-md bg-accent-soft text-accent [&>svg]:size-4">
                  {c.icon}
                </span>
                <h3 className="text-[13.5px] font-semibold">{c.title}</h3>
                <Tip content={p.tip}>
                  <span className="ml-auto inline-flex min-w-0 cursor-default items-center gap-1.5 text-[12px] text-fg-muted">
                    <Dot tone={p.tone} />
                    <span className="truncate">{p.text}</span>
                  </span>
                </Tip>
              </div>
              <Split className="grid-cols-2 md:max-xl:grid-cols-3 border-t border-line">
                <Cell
                  label="Registered"
                  value={none ? "—" : c.n.toLocaleString()}
                  muted={none}
                  sub={none ? undefined : `${pct(c.n, total)} of UEs`}
                  tip={`UEs on ${c.ratName} that the P-CSCF holds a registered contact for, by the access it saw in each UE's last REGISTER (P-Access-Network-Info, or the packet core's report when it sends one). A UE counts once.`}
                />
                <Cell
                  label="IMPUs"
                  value={none ? "—" : c.impus.toLocaleString()}
                  muted={none}
                  sub="public identities"
                  tip={`Distinct public identities (IMPUs) registered by UEs on ${c.ratName}: the address a UE registered, as the REGISTER's To URI. Implicit identities the S-CSCF adds aren't counted.`}
                />
                <Cell
                  label="Calls 24 h"
                  value={cu ? cu.calls.toLocaleString() : "—"}
                  muted={!cu}
                  sub={
                    cu ? (
                      <>
                        <N>{cu.answered}</N> answered
                      </>
                    ) : usage.error ? (
                      "call records unavailable"
                    ) : (
                      "needs call records access"
                    )
                  }
                  tip={calls24}
                />
                <Cell
                  label="Answered"
                  value={cu ? cu.answered.toLocaleString() : "—"}
                  muted={!cu}
                  tone={cu && cu.answered > 0 ? "ok" : "neutral"}
                  sub={
                    cu ? `${pct(cu.answered, cu.calls)} of calls` : undefined
                  }
                  tip={`Calls of the last 24 hours with a UE on ${c.ratName} that were answered (call records). Busy, unanswered, cancelled and declined calls are not answered.`}
                />
                <Cell
                  label="Failed 24 h"
                  value={cu ? cu.failed.toLocaleString() : "—"}
                  muted={!cu}
                  tone={cu && cu.failed > 0 ? "err" : "neutral"}
                  sub={cu ? "unreachable/failed" : undefined}
                  tip={`Calls of the last 24 hours with a UE on ${c.ratName} that ended unreachable or failed (call records). Busy, no answer, cancelled and declined calls are the caller's or callee's choice and aren't counted.`}
                />
                {c.rat === "wifi" ? (
                  <Cell
                    label="Refused"
                    value={a.available ? a.wrong_apn.toLocaleString() : "—"}
                    muted={!a.available}
                    tone={a.wrong_apn > 0 ? "warn" : "neutral"}
                    sub="registrations, 24 h"
                    tip="Phones that registered over Wi-Fi from an address outside every declared UE pool, which the P-CSCF refused in the last day: the ePDG isn't using the IMS APN for them. The Wi-Fi Calling page says what to fix."
                  />
                ) : (
                  <Cell
                    label="Answer rate"
                    value={cu ? pct(cu.answered, cu.calls) : "—"}
                    muted={!cu}
                    sub="of calls, 24 h"
                    tip={`Answered calls as a share of all calls of the last 24 hours with a UE on ${c.ratName}.`}
                  />
                )}
              </Split>
            </div>
          );
        })}
      </Split>
      <div className="flex items-center gap-2 border-t border-line bg-surface-2/50 px-4 py-1.5">
        <ShieldCheck className="size-3.5 text-fg-subtle" aria-hidden />
        <p className="label-caps">All access</p>
        <span className="text-[12px] text-fg-subtle">
          not split by access: the figures below can't be told apart per access
        </span>
      </div>
      <Split className="grid-cols-2 border-t border-line xl:grid-cols-4">
        <Cell
          label="Registered"
          value={reg.available ? reg.value.toLocaleString() : "—"}
          muted={!reg.available}
          sub={
            reg.available ? (
              <>
                <N>{fig(reg, "IMPUs") ?? 0}</N> IMPUs ·{" "}
                <N>{fig(reg, "at the S-CSCF") ?? 0}</N> at the S-CSCF
              </>
            ) : (
              reg.reason
            )
          }
          tip="UE contacts the P-CSCF holds as registered: one per registered UE (two for a moment while a UE re-registers with new IPsec keys). IMPUs counts every public identity they registered, implicit ones included. At the S-CSCF counts the S-CSCF's bindings: the P-CSCF drops a UE after 10 failed keepalives or when the packet core ends its signalling path, but nothing in the IMS standards (TS 24.229) has it tell the S-CSCF, which keeps the binding until it expires or the UE registers again. More at the S-CSCF than here means UEs that calls can't reach."
        />
        <Cell
          label="Active calls"
          value={calls.available ? calls.value.toLocaleString() : "—"}
          muted={!calls.available}
          sub={
            calls.available ? (
              <>
                <N>{fig(calls, "setting up") ?? 0}</N> setting up
                {calls.note ? ` · ${calls.note}` : null}
              </>
            ) : (
              calls.reason
            )
          }
          tip="Calls the P-CSCF holds a dialog for right now, answered or being set up, counted once per Call-ID: an on-net call between two UEs is one call. The P-CSCF's dialogs don't say which access each side is on, so live calls aren't split. When the dialog list is too large to read in one RPC reply, the count comes from the P-CSCF's dialog statistics, which count dialogs: the figure then says so."
        />
        <Cell
          label="IPsec UEs"
          value={ipsec.available ? ipsec.value.toLocaleString() : "—"}
          muted={!ipsec.available}
          sub={
            ipsec.available ? (
              <>
                <N>{fig(ipsec, "SAs") ?? 0}</N> SAs
              </>
            ) : (
              ipsec.reason
            )
          }
          tip="UEs with IPsec security associations on the P-CSCF's protected ports, read from the kernel; SAs counts the associations, usually four per UE. The kernel's SAs carry no access, so they aren't split."
        />
        <Cell
          label="Media sessions"
          value={o.media.available ? o.media.value.toLocaleString() : "—"}
          muted={!o.media.available}
          sub={
            o.media.available ? (
              <>
                <N>{fig(o.media, "packets/s") ?? 0}</N> packets/s
              </>
            ) : (
              o.media.reason
            )
          }
          tip="rtpengine's current sessions: a call's media stays here a little after the call ends, until rtpengine deletes it. Packets/s is rtpengine's current packet rate. Media isn't split by access."
        />
      </Split>
    </div>
  );
}

/** AccessSection loads the overview and shows the card (or why not). */
export function AccessSection() {
  const can = useCan();
  const q = useImsOverview(can("services.read"));
  if (!can("services.read")) return null;
  if (q.error) return <ErrorBox error={q.error} className="mb-4" />;
  if (!q.data)
    return (
      <div className="panel mb-4 h-[300px] animate-pulse bg-surface-2/60" />
    );
  return <AccessCard o={q.data} />;
}
