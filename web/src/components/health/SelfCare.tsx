import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative, fmtTime } from "@/lib/utils";
import {
  needsAttention,
  sameCfg,
  setUnitRecovery,
  unitName,
  watchLabel,
  watchTone,
  type WatchCfg,
  type WatchState,
} from "@/lib/selfcare";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  ErrorBox,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

type Watchdog = Schemas["WatchdogState"];
type Guard = Schemas["HostGuardState"];

/**
 * SelfRecoveryCard shows what the agent's watchdog does (ADR-0040): each
 * service's state, the log of what it recovered and why, and the switches
 * (global, and per service). The switches are saved on their own (they take
 * effect at once and are not part of the IMS configuration).
 */
export function SelfRecoveryCard({ w }: { w: Watchdog }) {
  const can = useCan();
  const qc = useQueryClient();
  const saved: WatchCfg = w.config;
  const [cfg, setCfg] = useState<WatchCfg>(saved);
  useEffect(() => setCfg(saved), [saved.enabled, saved.off.join(",")]); // eslint-disable-line react-hooks/exhaustive-deps
  const dirty = !sameCfg(cfg, saved);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/ims/watchdog", { body: cfg })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["ims-health"] }),
  });
  const editable = can("config.write");
  const attention = needsAttention(w.components as { state: WatchState }[]);
  return (
    <Card id="self-recovery" className="mb-4 scroll-mt-4">
      <CardHeader
        title="Self-recovery"
        description="The agent watches the services EasyIMS runs. It restarts one that failed or stopped without being asked, and one that runs but no longer answers its own liveness check. Every action is limited to a few attempts per hour, spaced apart and logged here; after that it stops and raises a warning. It never touches the packet core."
        actions={
          <label className="flex items-center gap-2 text-[12.5px]">
            Automatic recovery
            <Switch
              checked={cfg.enabled}
              disabled={!editable}
              label="Automatic recovery"
              onCheckedChange={(v) => setCfg({ ...cfg, enabled: v })}
            />
          </label>
        }
      />
      {!w.running && (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          The watchdog has not sampled the services yet.
        </p>
      )}
      {attention > 0 && (
        <div className="border-b border-line p-3">
          <Callout tone="warn">
            {attention} service{attention === 1 ? "" : "s"} need
            {attention === 1 ? "s" : ""} a look. Where the watchdog gave up, it
            has used its attempts for the hour: fix the cause, then start the
            service on the Services page.
          </Callout>
        </div>
      )}
      <Table>
        <thead>
          <tr>
            <Th>Service</Th>
            <Th>State</Th>
            <Th>Liveness check</Th>
            <Th>Attempts / hour</Th>
            <Th>Last recovery</Th>
            <Th>Recover automatically</Th>
          </tr>
        </thead>
        <tbody>
          {w.components.map((c) => {
            const on = !cfg.off.includes(c.unit);
            return (
              <tr key={c.unit}>
                <Td className="mono text-[12.5px]">{unitName(c.unit)}</Td>
                <Td>
                  <Badge tone={watchTone(c.state as WatchState)}>
                    {watchLabel(c.state as WatchState)}
                  </Badge>
                  {c.reason && (
                    <div className="mt-0.5 max-w-[26rem] text-[12px] text-fg-muted">
                      {c.reason}
                    </div>
                  )}
                </Td>
                <Td className="text-[12.5px]">
                  {c.check ? (
                    <>
                      {c.check}
                      {c.check_ok != null && (
                        <>
                          {": "}
                          <span className={c.check_ok ? "text-ok" : "text-err"}>
                            {c.check_ok ? "answering" : "not answering"}
                          </span>
                        </>
                      )}
                    </>
                  ) : (
                    <span className="text-fg-muted">systemd state only</span>
                  )}
                </Td>
                <Td className="text-[12.5px]">
                  {c.attempts} / {c.max_attempts}
                </Td>
                <Td className="text-[12.5px]">
                  {c.last_at ? (
                    <>
                      {fmtRelative(c.last_at)}
                      {c.last_ok === false && (
                        <span className="text-err"> (did not hold)</span>
                      )}
                      <div className="text-[12px] text-fg-muted">
                        {c.last_reason}
                      </div>
                    </>
                  ) : (
                    <span className="text-fg-muted">never</span>
                  )}
                </Td>
                <Td>
                  <Switch
                    checked={on}
                    disabled={!editable || !cfg.enabled}
                    label={`Recover ${unitName(c.unit)} automatically`}
                    onCheckedChange={(v) =>
                      setCfg(setUnitRecovery(cfg, c.unit, v))
                    }
                  />
                </Td>
              </tr>
            );
          })}
        </tbody>
      </Table>
      {editable && (
        <div className="flex items-center justify-end gap-2 border-t border-line px-4 py-2.5">
          <ErrorBox error={save.error} />
          <Button disabled={!dirty} onClick={() => setCfg(saved)}>
            Revert
          </Button>
          <Button
            variant="primary"
            disabled={!dirty}
            loading={save.isPending}
            onClick={() => save.mutate()}
          >
            Save
          </Button>
        </div>
      )}
      <div className="border-t border-line">
        <h4 className="label-caps px-4 pt-3">What it did</h4>
        {w.events.length === 0 ? (
          <p className="px-4 py-3 text-[12.5px] text-fg-muted">
            Nothing yet: no service needed recovering.
          </p>
        ) : (
          <ul className="divide-y divide-line/70 px-4 pb-2 text-[12.5px]">
            {w.events.slice(0, 30).map((e, i) => (
              <li key={i} className="flex flex-wrap items-baseline gap-x-2 py-1.5">
                <span className="text-fg-muted" title={fmtTime(e.at)}>
                  {fmtRelative(e.at)}
                </span>
                <Badge
                  tone={
                    e.kind === "recovered"
                      ? "ok"
                      : e.kind === "config"
                        ? "neutral"
                        : "err"
                  }
                >
                  {e.kind === "recovered"
                    ? "recovered"
                    : e.kind === "failed"
                      ? "did not hold"
                      : e.kind === "gave_up"
                        ? "gave up"
                        : "setting"}
                </Badge>
                {e.unit && <span className="mono">{unitName(e.unit)}</span>}
                <span>{e.reason}</span>
                {e.action && (
                  <span className="text-fg-muted">
                    ({e.action}
                    {e.attempt ? `, attempt ${e.attempt}` : ""})
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  );
}

/**
 * HostChangesCard lists changes made to the host underneath EasyIMS (a VM
 * rename that made cloud-init run again, package upgrades, a rewritten
 * /etc/hosts) until an operator accepts the host as it is.
 */
export function HostChangesCard({ g }: { g: Guard }) {
  const can = useCan();
  const qc = useQueryClient();
  const accept = useMutation({
    mutationFn: () => unwrap(api.POST("/ims/host-guard/accept")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["ims-health"] }),
  });
  return (
    <Card id="host-changes" className="mb-4 scroll-mt-4">
      <CardHeader
        title="Changes made to the host"
        description="EasyIMS builds and owns its software, host name and /etc/hosts block. This lists changes made underneath it since install, or since you last accepted the host as it is."
        actions={
          g.findings.length > 0 &&
          can("config.write") && (
            <Button loading={accept.isPending} onClick={() => accept.mutate()}>
              Accept the host as it is now
            </Button>
          )
        }
      />
      <ErrorBox error={accept.error} />
      {g.findings.length === 0 ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          No change found since {fmtTime(g.baseline)}. Host name{" "}
          <span className="mono">{g.hostname}</span>.
        </p>
      ) : (
        <ul className="divide-y divide-line/70">
          {g.findings.map((f, i) => (
            <li key={i} className="px-4 py-2.5 text-[12.5px]">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone={f.restored ? "info" : "warn"}>
                  {f.restored ? "put right" : "changed"}
                </Badge>
                <span className="font-medium">{f.summary}</span>
                <span className="text-fg-muted" title={fmtTime(f.at)}>
                  {fmtRelative(f.at)}
                </span>
              </div>
              {f.detail && <p className="mt-1 text-fg-muted">{f.detail}</p>}
            </li>
          ))}
        </ul>
      )}
      <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
        cloud-init:{" "}
        {!g.cloud_init.present
          ? "not installed on this host."
          : g.cloud_init.neutralized
            ? `its package upgrade and /etc/hosts management are off (${g.cloud_init.detail}).`
            : `its package upgrade and /etc/hosts management could not be switched off${g.cloud_init.detail ? `: ${g.cloud_init.detail}` : ""}.`}{" "}
        {g.hosts_block_known
          ? "EasyIMS's /etc/hosts block is put back if anything removes it."
          : "No /etc/hosts block is deployed, so none is guarded."}
      </p>
    </Card>
  );
}
