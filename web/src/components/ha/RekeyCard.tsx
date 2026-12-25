import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { KeyRound, ListChecks } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { REKEY_WARNING, rekeyRunning, rekeyScopeLabel, type RekeyScope } from "@/lib/hapage";
import { Callout, Button, Card, CardHeader, Confirm, ErrorBox, Segmented, Spinner } from "@/components/ui";
import { HelpLabel } from "@/components/ha/HAStatus";
import { ProgressSteps, type Progress } from "@/components/ha/shared";

/**
 * RekeyCard is the Settings tab's "Rotate pair link keys": new WireGuard keys
 * for the pair link ha0 on both nodes (or one), exchanged over the
 * management network and switched together. A dry run lists the steps; the
 * real run goes in the background and its steps show here as they happen.
 */
export function RekeyCard({ self, peer }: { self: string; peer: string }) {
  const qc = useQueryClient();
  const write = useCan()("ha.write");
  const [scope, setScope] = useState<RekeyScope>("both");
  const [open, setOpen] = useState(false);
  const [plan, setPlan] = useState<Progress | null>(null);
  const [started, setStarted] = useState(false);
  const run = (dry: boolean) => unwrap(api.POST("/ha/rekey", { body: { node: scope, dry_run: dry } }));
  const show = useMutation({ mutationFn: () => run(true), onSuccess: setPlan });
  const rotate = useMutation({
    mutationFn: () => run(false),
    onSuccess: () => {
      setOpen(false);
      setPlan(null);
      setStarted(true);
      void qc.invalidateQueries({ queryKey: ["ha-operation"] });
      void qc.invalidateQueries({ queryKey: ["ha-events"] });
    },
  });
  const op = useQuery({
    queryKey: ["ha-operation"],
    queryFn: () => unwrap(api.GET("/ha/operation")),
    refetchInterval: (q) => (rekeyRunning(q.state.data) || (started && q.state.data?.kind !== "rekey") ? 2_000 : false),
    retry: true,
  });
  const shown = started || rekeyRunning(op.data) || op.data?.kind === "rekey" ? op.data : undefined;
  const label = rekeyScopeLabel(scope, self, peer);
  return (
    <Card>
      <CardHeader
        title={<HelpLabel label="Pair link keys" help="rekey.scope" />}
        description="Rotate the WireGuard keys of the pair link ha0, for example after a private key showed up in a log. The new public keys are exchanged over the management network; both nodes switch together."
        actions={
          write && (
            <>
              <Button onClick={() => show.mutate()} loading={show.isPending}>
                <ListChecks className="size-3.5" /> Show the steps
              </Button>
              <Button variant="primary" onClick={() => setOpen(true)} disabled={rekeyRunning(shown)}>
                <KeyRound className="size-3.5" /> Rotate keys…
              </Button>
            </>
          )
        }
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        {write && (
          <div className="flex flex-wrap items-center gap-3">
            <HelpLabel label="Replace the key of" help="rekey.scope" />
            <Segmented<RekeyScope>
              value={scope}
              onChange={(v) => {
                setScope(v);
                setPlan(null);
              }}
              options={[
                { value: "both", label: "Both nodes" },
                { value: "this", label: `Node ${(self || "?").toUpperCase()} only` },
                { value: "peer", label: `Node ${(peer || "?").toUpperCase()} only` },
              ]}
            />
          </div>
        )}
        <p className="text-fg-muted">
          <HelpLabel label="Downtime" help="rekey.downtime" />: ha0 for about 2 to 5 seconds, no failover. <HelpLabel label="Safety" help="rekey.rollback" />: the old keys stay until the new link is
          confirmed on both nodes. <HelpLabel label="Proof" help="rekey.proof" />. <HelpLabel label="Not changed" help="rekey.not_covered" />.
        </p>
        <ErrorBox error={show.error ?? rotate.error} />
        {plan && <ProgressSteps progress={plan} title="Dry run" />}
        {shown && !plan && (op.isLoading ? <Spinner /> : <ProgressSteps progress={shown} title={shown.state === "running" ? "Rotating the keys" : "Last rotation"} />)}
        {shown?.kind === "rekey" && shown.state === "done" && !shown.dry_run && <Callout tone="info">The pair link runs on the new keys.</Callout>}
      </div>
      <Confirm
        open={open}
        onOpenChange={setOpen}
        title="Rotate the pair link keys?"
        confirmLabel="Rotate"
        loading={rotate.isPending}
        onConfirm={() => rotate.mutate()}
      >
        <p>
          {label}: {REKEY_WARNING}
        </p>
        <ErrorBox error={rotate.error} className="mt-3" />
      </Confirm>
    </Card>
  );
}
