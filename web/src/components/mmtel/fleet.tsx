// Fleet Services (EasyCore-MMTel v0.1.2): which subscribers forward every
// call, which forward to a number, and which have rules the TAS cannot
// evaluate, read from the compiled services view a page at a time; and the
// banner that says when that view is out of date.
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChevronLeft, ChevronRight, DatabaseZap, Users } from "lucide-react";
import { api, ApiError, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Badge, Button, Callout, Card, CardHeader, Empty, ErrorBox, Field, Input, Segmented, Spinner, Table, Td, Th } from "@/components/ui";
import { compiledNeedsRebuild, compiledSummary, fleetViews, forwardsOf, type FleetView } from "@/lib/fleetservices";

const PAGE = 25;

/** useCompiled reads the compiled view's counts, every 5 seconds. */
function useCompiled(enabled: boolean) {
  return useQuery({
    queryKey: ["mmtel-compiled"],
    queryFn: () => unwrap(api.GET("/mmtel/services/compiled")),
    enabled,
    refetchInterval: 5000,
    retry: false,
  });
}

/** CompiledBanner warns, above every section, while compiled rows are stale or missing. */
export function CompiledBanner({ enabled }: { enabled: boolean }) {
  const can = useCan();
  const qc = useQueryClient();
  const q = useCompiled(enabled);
  const rebuild = useMutation({
    mutationFn: (force: boolean) => unwrap(api.POST("/mmtel/services/compiled/rebuild", { body: { force } })),
    onSuccess: (r) => {
      qc.setQueryData(["mmtel-compiled"], r.counts);
      void qc.invalidateQueries({ queryKey: ["mmtel-fleet"] });
      toast.success(`Rebuilt: ${r.compiled} rows written, ${r.current} already current${r.failed ? `, ${r.failed} documents do not parse` : ""}.`);
    },
  });
  if (!q.data || !compiledNeedsRebuild(q.data)) return null;
  return (
    <Callout tone="warn" title="The compiled services view is out of date" className="mb-4">
      <p className="text-xs">
        {compiledSummary(q.data)}. Calls give the same answers either way: the TAS reads a subscriber's document directly when its compiled row is
        stale or missing, but the fleet lists below leave those subscribers out until the view is rebuilt. The daemon repairs it on its own every two
        minutes; rebuild now after a restore or when in doubt.
      </p>
      <ErrorBox error={rebuild.error} className="mt-2" />
      {can("config.write") && (
        <div className="mt-2 flex items-center gap-2">
          <Button size="sm" variant="primary" loading={rebuild.isPending} onClick={() => rebuild.mutate(false)}>
            <DatabaseZap className="size-3.5" /> Rebuild
          </Button>
          <Button size="sm" variant="ghost" disabled={rebuild.isPending} onClick={() => rebuild.mutate(true)}>
            Rebuild Every Row
          </Button>
        </div>
      )}
    </Callout>
  );
}

/** FleetSection is the MMTel page's Fleet Services section. */
export function FleetSection() {
  const [view, setView] = useState<FleetView>("cfu");
  const [target, setTarget] = useState("");
  const [asked, setAsked] = useState("");
  // The cursors of the pages seen: cursors[n] is the "after" of page n.
  const [cursors, setCursors] = useState<string[]>([""]);
  const page = cursors.length - 1;
  const after = cursors[page];
  const needsTarget = view === "forwarding";
  const q = useQuery({
    queryKey: ["mmtel-fleet", view, asked, after],
    queryFn: () =>
      unwrap(
        api.GET("/mmtel/services/fleet", {
          params: { query: { view, target: needsTarget ? asked : undefined, after: after || undefined, limit: PAGE } },
        }),
      ),
    enabled: !needsTarget || asked !== "",
    refetchInterval: 5000,
    retry: false,
  });
  const reset = () => setCursors([""]);
  const info = fleetViews.find((v) => v.value === view)!;
  const unavailable = q.error instanceof ApiError && (q.error.status === 501 || q.error.status === 409 || q.error.status === 503);
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title={
            <span className="inline-flex items-center gap-2">
              <Users className="size-4" /> Fleet Services
            </span>
          }
          description="Which subscribers have forwarding on, forward to a given number, or hold rules the network cannot evaluate. Read from the compiled services view, refreshed every few seconds; each row opens the subscriber's services."
        />
        <div className="space-y-3 px-4 py-3">
          <Segmented
            value={view}
            onChange={(v) => {
              setView(v);
              reset();
            }}
            options={fleetViews.map((v) => ({ value: v.value, label: v.label, title: v.hint }))}
          />
          <p className="text-[12px] text-fg-muted">{info.hint}</p>
          {needsTarget && (
            <form
              className="flex items-end gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                setAsked(target.trim());
                reset();
              }}
            >
              <div className="w-72">
                <Field label="Forwards To" hint="A number or URI in any usual form: +15125550100, tel:+15125550100 or sip:...">
                  <Input value={target} onChange={(e) => setTarget(e.target.value)} placeholder="+15125550100" className="mono" aria-label="Forwards to" />
                </Field>
              </div>
              <Button type="submit" variant="primary" size="sm" disabled={target.trim() === ""}>
                Search
              </Button>
            </form>
          )}
        </div>
        <ErrorBox error={unavailable ? undefined : q.error} className="m-3" />
        {unavailable && (
          <Callout tone="info" title="The fleet view is not available" className="m-3">
            {(q.error as ApiError).detail}
          </Callout>
        )}
        {q.isLoading && q.fetchStatus !== "idle" && <Spinner />}
        {q.data && q.data.rows.length === 0 && (
          <Empty title={page === 0 ? "No Subscribers" : "No More Subscribers"}>
            {view === "cfu" && "No subscriber has unconditional forwarding on."}
            {view === "forwarding" && `No subscriber forwards to ${asked}.`}
            {view === "unsupported" && "No subscriber holds a rule with a condition the TAS cannot evaluate."}
          </Empty>
        )}
        {q.data && q.data.rows.length > 0 && (
          <>
            <Table>
              <thead>
                <tr>
                  <Th>Subscriber</Th>
                  <Th>Number</Th>
                  <Th>{view === "unsupported" ? "Rules The TAS Cannot Evaluate" : "Active Forwards"}</Th>
                  <Th>Do Not Disturb</Th>
                </tr>
              </thead>
              <tbody>
                {q.data.rows.map((r) => (
                  <tr key={r.imsi}>
                    <Td>
                      <Link to="/subscribers/$imsi" params={{ imsi: r.imsi }} search={{ tab: "services" } as never} className="mono text-accent hover:underline">
                        {r.imsi}
                      </Link>
                    </Td>
                    <Td className="mono">{r.msisdn || "-"}</Td>
                    <Td>
                      {view === "unsupported" ? (
                        <div className="flex flex-wrap gap-1">
                          {r.unsupported.map((u) => (
                            <Badge key={`${u.service}/${u.rule}`} tone="warn" title={u.conditions.join(", ")}>
                              {u.service} rule {u.rule}: {u.conditions.join(", ")}
                            </Badge>
                          ))}
                        </div>
                      ) : (
                        <div className="flex flex-wrap gap-1">
                          {forwardsOf(r).map((f) => (
                            <Badge key={f} tone="info" className="mono">
                              {f}
                            </Badge>
                          ))}
                        </div>
                      )}
                    </Td>
                    <Td>{r.dnd ? <Badge tone="warn">On</Badge> : <span className="text-fg-subtle">Off</span>}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
            <div className="flex items-center justify-between gap-2 border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
              <span>
                Page: {page + 1}, Rows: {q.data.rows.length}
              </span>
              <div className="flex gap-2">
                <Button size="sm" variant="ghost" disabled={page === 0} onClick={() => setCursors((c) => c.slice(0, -1))}>
                  <ChevronLeft className="size-3.5" /> Previous
                </Button>
                <Button size="sm" variant="ghost" disabled={!q.data.next} onClick={() => setCursors((c) => [...c, q.data!.next!])}>
                  Next <ChevronRight className="size-3.5" />
                </Button>
              </div>
            </div>
          </>
        )}
      </Card>
    </div>
  );
}
