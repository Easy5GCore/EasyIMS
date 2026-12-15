// The Overview's top row: services running, IMS subscribers, problems and
// the test phone.
import { useQuery } from "@tanstack/react-query";
import { PhoneCall, ShieldAlert, Server, UsersRound } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative } from "@/lib/utils";
import { Spinner } from "@/components/ui";
import { idleByDesign, useServices } from "@/routes/services";
import { useHealth } from "@/routes/health";
import { useTestPhone } from "@/components/testphone/TestPhoneCard";
import { stateLabel, stateTone } from "@/lib/testphone";
import { useImsOverview } from "./ImsTraffic";
import { KpiCard, N } from "./parts";

export function Kpis() {
  const can = useCan();
  const services = useServices();
  const health = useHealth(can("services.read"));
  const ov = useImsOverview(can("services.read"));
  const subs = useQuery({
    queryKey: ["subscribers", "total"],
    queryFn: () =>
      unwrap(api.GET("/subscribers", { params: { query: { limit: 1 } } })),
    enabled: can("subscribers.read"),
    refetchInterval: 30_000,
  });
  const tp = useTestPhone();

  const svc = (services.data ?? []).filter((s) => s.load_state !== "not-found");
  const idle = svc.filter(idleByDesign);
  const counted = svc.filter((s) => !idleByDesign(s));
  const running = counted.filter((s) => s.active_state === "active").length;
  const failed = counted.filter((s) => s.active_state === "failed").length;
  const down = counted.length - running - failed;

  const problems = (health.data?.functions ?? []).flatMap((f) =>
    f.problems.map((p) => `${f.name}: ${p}`),
  );
  const reg = ov.data?.registered;

  const t = tp.data;
  const tpShown = t && !(t.state === "disabled" && !t.last);

  return (
    <div className="mb-4 grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
      <KpiCard
        label="Services running"
        icon={<Server />}
        tone={failed ? "err" : down ? "warn" : "ok"}
        to="/services"
        value={
          services.isLoading ? (
            <Spinner />
          ) : (
            <span>
              {running}
              <span className="text-fg-subtle">/{counted.length}</span>
            </span>
          )
        }
        sub={
          failed ? (
            <>
              <N tone="err">{failed}</N> failed
              {down ? (
                <>
                  {" "}
                  · <N tone="warn">{down}</N> stopped
                </>
              ) : null}
            </>
          ) : down ? (
            <>
              <N tone="warn">{down}</N> stopped
            </>
          ) : (
            <>
              all operational
              {idle.length ? (
                <>
                  {" "}
                  · <N>{idle.length}</N> idle
                </>
              ) : null}
            </>
          )
        }
        tip="Systemd units EasyIMS manages that are running, out of those that should be. A unit that is stopped by design isn't counted: one that isn't enabled at boot (an optional component that is switched off, such as the charging gateway) or that runs only on demand (the network guard runs while a network change waits for confirmation). Those are the idle ones."
      />
      <KpiCard
        label="IMS subscribers"
        icon={<UsersRound />}
        tone="info"
        to={can("subscribers.read") ? "/subscribers" : undefined}
        value={
          reg?.available ? (
            <span>
              {reg.value.toLocaleString()}
              {subs.data && (
                <span className="text-fg-subtle">
                  /{subs.data.total.toLocaleString()}
                </span>
              )}
            </span>
          ) : (
            "—"
          )
        }
        sub={
          reg?.available
            ? "registered / provisioned"
            : (reg?.reason ?? "registered now")
        }
        tip="Registered: UEs the P-CSCF holds a registered contact for right now (one per UE). Provisioned: subscribers in the subscriber database (the packet core's list, as EasyIMS reads it), registered in the IMS or not."
      />
      <KpiCard
        label="Problems"
        icon={<ShieldAlert />}
        tone={problems.length ? "warn" : "ok"}
        to="/health"
        value={health.data ? problems.length : "—"}
        sub={
          problems.length ? (
            <span className="text-warn">{problems[0]}</span>
          ) : (
            "no problems found"
          )
        }
        tip="Problems the Health page lists across the IMS functions: configuration the deployed IMS doesn't match, peers down, functions needing attention. Select to open Health."
      />
      {tpShown ? (
        <KpiCard
          label="Test phone"
          icon={<PhoneCall />}
          tone={stateTone(t.state)}
          to="/testphone"
          value={stateLabel(t.state)}
          sub={
            <>
              <N tone={t.ok_24h === t.runs_24h ? "ok" : "err"}>{t.ok_24h}</N>/
              {t.runs_24h} passed
              {t.last ? <> · {fmtRelative(t.last.finished_at)}</> : null}
            </>
          }
          tip="The built-in test phone: two synthetic lines register, call each other through the P-CSCF and the media proxy, and hang up. The figures are the runs that passed out of those in the last 24 hours, and when the last run finished."
        />
      ) : (
        <KpiCard
          label="Test phone"
          icon={<PhoneCall />}
          to={can("testphone.read") ? "/testphone" : undefined}
          value="Off"
          sub="never run"
          tip="The built-in test phone is switched off. Turn it on from the Test phone page to have the IMS call itself on a schedule."
        />
      )}
    </div>
  );
}
