import { useEffect, useState } from "react";
import { CheckCircle2, Circle, MinusCircle, XCircle } from "lucide-react";
import { api, type Schemas } from "@/lib/api";
import { fmtTime } from "@/lib/utils";
import { AuthFrame } from "@/routes/login";
import { Button, Callout, Spinner } from "@/components/ui";
import { readRestoreTicket, RESTORE_KEY } from "./common";
import { withBase } from "@/lib/env";

type Status = Schemas["RestoreStatus"];

function PhaseIcon({ state }: { state: string }) {
  switch (state) {
    case "done":
      return <CheckCircle2 className="size-4 text-ok" />;
    case "failed":
      return <XCircle className="size-4 text-err" />;
    case "running":
      return <Spinner className="size-4" />;
    case "skipped":
      return <MinusCircle className="size-4 text-fg-subtle" />;
  }
  return <Circle className="size-4 text-fg-subtle" />;
}

/** RestorePhases lists a restore's phases with what each did, its warnings and outcome. */
export function RestorePhases({ status }: { status: Status }) {
  return (
    <div className="space-y-3">
      <ol className="space-y-2">
        {status.phases.map((p) => (
          <li key={p.name} className="flex gap-2.5 text-[13px]">
            <span className="mt-0.5">
              <PhaseIcon state={p.state} />
            </span>
            <div className="min-w-0">
              <p className={p.state === "pending" ? "text-fg-muted" : ""}>
                {p.title}
              </p>
              {p.detail && (
                <p className="text-xs break-words text-fg-muted">{p.detail}</p>
              )}
            </div>
          </li>
        ))}
      </ol>
      {status.error && (
        <Callout tone="err" title="The restore stopped">
          {status.error}
        </Callout>
      )}
      {status.safety_copy && (
        <p className="text-xs text-fg-muted">
          Safety copy of the host as it was before:{" "}
          <span className="mono">{status.safety_copy}</span> (System, Backup &
          restore; encrypted with the restored backup's passphrase).
        </p>
      )}
      {status.network_pending && (
        <Callout tone="info" title="Network settings wait for you">
          The backup's network settings differ from this host's and were not
          applied. Review them on the Network page.
        </Callout>
      )}
      {status.warnings.length > 0 && (
        <Callout tone="warn" title="Warnings">
          <ul className="list-disc space-y-0.5 pl-4">
            {status.warnings.map((w) => (
              <li key={w}>{w}</li>
            ))}
          </ul>
        </Callout>
      )}
      {status.finished && (
        <p className="text-xs text-fg-subtle">
          Started {fmtTime(status.started)}, finished{" "}
          {fmtTime(status.finished)}.
        </p>
      )}
    </div>
  );
}

const ended = (s?: Status) =>
  !!s && (s.state === "done" || s.state === "failed" || s.state === "deploy_failed");

/**
 * RestorePage follows a full restore. It needs no sign-in: the restore
 * replaces the user database and ends every session, and easyims-api
 * restarts on the way. The restore's token (kept in this tab) reads its
 * status.
 */
export function RestorePage() {
  const ticket = readRestoreTicket();
  const [status, setStatus] = useState<Status>();
  const [offline, setOffline] = useState(false);
  useEffect(() => {
    if (!ticket) return;
    let stop = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const { data, response } = await api.GET("/backups/restore/status", {
          params: { header: { "X-Restore-Token": ticket.token } },
        });
        if (stop) return;
        setOffline(!response.ok && response.status >= 500);
        if (data) setStatus(data);
        if (ended(data)) return;
      } catch {
        if (!stop) setOffline(true);
      }
      timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => {
      stop = true;
      clearTimeout(timer);
    };
    // The ticket is read once per page load.
  }, []);

  const signIn = () => {
    sessionStorage.removeItem(RESTORE_KEY);
    window.location.assign(withBase("/login"));
  };

  if (!ticket) {
    return (
      <AuthFrame title="No restore in progress">
        <p className="text-sm text-fg-muted">
          This page follows a restore started in this browser tab.
        </p>
        <Button className="mt-4 w-full" variant="primary" onClick={signIn}>
          Sign in
        </Button>
      </AuthFrame>
    );
  }
  const title =
    status?.state === "done"
      ? "Restore complete"
      : status?.state === "failed"
        ? "The restore failed"
        : status?.state === "deploy_failed"
          ? "Restored; the deployment failed"
          : "Restoring EasyIMS…";
  return (
    <AuthFrame
      title={title}
      subtitle={
        ended(status)
          ? `On ${ticket.host}.`
          : `On ${ticket.host}. Keep this page open; EasyIMS restarts during the restore.`
      }
    >
      {offline && !ended(status) && (
        <p className="mb-3 flex items-center gap-2 text-[13px] text-fg-muted">
          <Spinner /> EasyIMS is restarting…
        </p>
      )}
      {status ? <RestorePhases status={status} /> : <Spinner />}
      {status?.state === "deploy_failed" && (
        <p className="mt-3 text-[13px] text-fg-muted">
          The databases and files are restored. Sign in and open the IMS page
          (or the job{status.deploy_job_id ? ` ${status.deploy_job_id}` : ""})
          to see why the deployment failed and deploy again.
        </p>
      )}
      {ended(status) && (
        <Button className="mt-4 w-full" variant="primary" onClick={signIn}>
          Sign in
        </Button>
      )}
    </AuthFrame>
  );
}
