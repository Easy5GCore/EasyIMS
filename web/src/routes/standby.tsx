import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { Card, CardHeader, Callout, Spinner } from "@/components/ui";
import { Logo, ThemeToggle } from "@/components/layout/AppShell";
import { HAStatusView } from "@/components/ha/HAStatus";
import { ProgressSteps, useHAFiles } from "@/components/ha/shared";
import { StandbyLeave } from "@/components/ha/StandbyLeave";
import { standbyAddress } from "@/lib/ha";
import { useLiveQuery } from "@/lib/live";

/**
 * StandbyGate asks the node's role first (public endpoint). A node of a pair
 * that is not active shows the standby page instead of the app; a single node,
 * the active node and an older API (no endpoint) show the app. It keeps asking
 * so a node that becomes active moves on to the sign-in by itself.
 */
export function StandbyGate({ children }: { children: ReactNode }) {
  const q = useQuery({
    queryKey: ["ha-gate"],
    queryFn: async () => {
      const r = await api.GET("/ha/role");
      return r.response.ok ? (r.data ?? null) : null;
    },
    refetchInterval: 5_000,
    retry: false,
  });
  if (q.isLoading)
    return (
      <div className="grid h-full min-h-64 place-items-center">
        <Spinner />
      </div>
    );
  const r = q.data;
  if (r?.paired && r.role !== "active") return <StandbyPage node={r.node} role={r.role} peer={r.peer_management} />;
  return <>{children}</>;
}

function StandbyPage({ node, role, peer }: { node: string; role: string; peer: string }) {
  const status = useLiveQuery({
    topic: "status:ha-status",
    queryKey: ["ha-standby-status"],
    queryFn: () => unwrap(api.GET("/ha/status")),
    refetchInterval: 3_000,
  });
  // A node that joined from the web UI shows its join's steps (public).
  const join = useQuery({
    queryKey: ["ha-standby-join"],
    queryFn: async () => {
      const r = await api.GET("/ha/pairing/progress");
      return r.response.ok ? (r.data ?? null) : null;
    },
    refetchInterval: 5_000,
    retry: false,
  });
  const files = useHAFiles();
  const link = standbyAddress(peer, window.location.port);
  return (
    <div className="flex min-h-full flex-col items-center px-4 py-10">
      <div className="absolute top-3 right-3">
        <ThemeToggle />
      </div>
      <div className="mb-6 flex justify-center">
        <Logo large />
      </div>
      <main className="w-full max-w-6xl space-y-5">
        <div className="rounded-xl border border-line bg-surface p-6 shadow-sm">
          <h1 className="text-lg font-semibold">
            {role === "unknown" ? `Node ${node.toUpperCase()} is not active` : `Node ${node.toUpperCase()} is the ${role} node`}
          </h1>
          <p className="mt-1 text-sm text-fg-muted">
            This node holds a copy of the IMS configuration and data and keeps its services stopped; sign in on the active node to manage the IMS.
          </p>
          {link && (
            <p className="mt-4 text-sm">
              Active node:{" "}
              <a className="mono text-accent hover:underline" href={link}>
                {link}
              </a>
            </p>
          )}
        </div>
        {join.data && join.data.state !== "idle" && (join.data.state !== "done" || recent(join.data.updated)) && (
          <Card>
            <CardHeader title="Joining the pair" description="The steps of the join that made this node the standby, run from the web UI." />
            <div className="px-4 py-3">
              <ProgressSteps progress={join.data} />
            </div>
          </Card>
        )}
        {status.data?.paired && <HAStatusView body={status.data} files={files.data ? { [node]: files.data.files } : undefined} drawCore />}
        {status.error && <Callout tone="warn">The status could not be read; this node's HA controller may be starting.</Callout>}
        <StandbyLeave node={node} peer={node === "a" ? "b" : node === "b" ? "a" : ""} />
      </main>
    </div>
  );
}

/** recent: within the last hour (a finished join stays shown that long). */
function recent(ts?: string): boolean {
  return !!ts && Date.now() - new Date(ts).getTime() < 3_600_000;
}
