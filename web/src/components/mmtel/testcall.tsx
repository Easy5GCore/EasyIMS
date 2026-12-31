// "Test a Call": the dry run of a subscriber's stored services (EasyCore-MMTel
// v0.1.2). It asks the same decision function the TAS runs for a real call,
// with the live site's rules, and changes nothing.
import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { PhoneCall } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { Badge, Button, Card, CardHeader, ErrorBox, Field, Input, Select, Switch } from "@/components/ui";
import { callCases, callStates, outcomeLabel, outcomeTone, ruleChip } from "@/lib/fleetservices";

export function TestCallCard({ imsi, msisdn, exists }: { imsi: string; msisdn: string; exists: boolean }) {
  const [kase, setKase] = useState("term");
  const [caller, setCaller] = useState("");
  const [called, setCalled] = useState(msisdn);
  const [state, setState] = useState("idle");
  const [anonymous, setAnonymous] = useState(false);
  const [video, setVideo] = useState(false);
  const run = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/subscribers/{imsi}/services/simulate", {
          params: { path: { imsi } },
          body: {
            case: kase as "term" | "orig",
            caller: kase === "orig" ? caller || msisdn : caller,
            called: kase === "term" ? called || msisdn : called,
            state: state as "idle",
            anonymous,
            video,
          },
        }),
      ),
  });
  const r = run.data;
  const tone = r ? outcomeTone(r.outcome) : "neutral";
  return (
    <Card>
      <CardHeader
        title={
          <span className="inline-flex items-center gap-2">
            <PhoneCall className="size-4" /> Test a Call
          </span>
        }
        description="Shows what the network would do with a call to or from this subscriber, from the services saved above (unsaved changes are not used). It runs the same decision as a real call, with the deployed settings, and changes nothing: a dialled feature code is reported, not carried out."
      />
      <div className="grid gap-3 px-4 py-3 md:grid-cols-2">
        <Field label="Call" hint="To The Subscriber: the subscriber is the called party (forwarding, barring and Do Not Disturb apply). From The Subscriber: the subscriber is the caller (outgoing barring and caller ID apply).">
          <Select value={kase} onChange={(e) => setKase(e.target.value)} aria-label="Call">
            {callCases.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Called Party State" hint={callStates.find((s) => s.value === state)?.hint}>
          <Select value={state} onChange={(e) => setState(e.target.value)} aria-label="Called party state">
            {callStates.map((s) => (
              <option key={s.value} value={s.value}>
                {s.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Caller" hint={kase === "orig" ? "The calling party: digits, +digits, tel: or sip: URI. Empty is this subscriber." : "The calling party: digits, +digits, tel: or sip: URI. Empty is a call with no caller identity."}>
          <Input value={caller} onChange={(e) => setCaller(e.target.value)} placeholder={kase === "orig" ? msisdn : "+15125550100"} className="mono" />
        </Field>
        <Field label="Called" hint={kase === "term" ? "The called party. Empty is this subscriber." : "The number dialled."}>
          <Input value={called} onChange={(e) => setCalled(e.target.value)} placeholder={kase === "term" ? msisdn : "+15125550100"} className="mono" />
        </Field>
        <Field label="Anonymous" hint="The caller's identity is withheld (the call is anonymous), which anonymous call rejection and caller ID restriction react to.">
          <Switch checked={anonymous} onCheckedChange={setAnonymous} label="Anonymous" />
        </Field>
        <Field label="Video" hint="A video call instead of voice.">
          <Switch checked={video} onCheckedChange={setVideo} label="Video" />
        </Field>
      </div>
      <div className="flex items-center justify-between gap-2 border-t border-line px-4 py-2.5">
        <span className="text-[12px] text-fg-muted">
          {exists ? "Uses the saved services." : "This subscriber has no saved services yet: the defaults are not applied to the test."}
        </span>
        <Button variant="primary" size="sm" loading={run.isPending} onClick={() => run.mutate()}>
          <PhoneCall className="size-3.5" /> Test The Call
        </Button>
      </div>
      <ErrorBox error={run.error} className="m-3" />
      {r && (
        <div className="space-y-2 border-t border-line px-4 py-3 text-[13px]" data-testid="test-call-result">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-fg-muted">Outcome:</span>
            <Badge tone={tone}>{outcomeLabel(r.outcome)}</Badge>
            {r.outcome.service && <span className="text-fg-muted">Service: {r.outcome.service}</span>}
          </div>
          {r.outcome.target && (
            <div>
              <span className="text-fg-muted">Target:</span> <span className="mono">{r.outcome.target}</span>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-fg-muted">Matched Rules:</span>
            {r.matched.length === 0 ? (
              <span className="text-fg-subtle">None: no rule applies.</span>
            ) : (
              r.matched.map((m) => {
                const c = ruleChip(m);
                return (
                  <Badge key={m} tone="info" title={m}>
                    {c.service}
                    {c.rule && <span className="mono"> {c.rule}</span>}
                  </Badge>
                );
              })
            )}
          </div>
          <div className="text-[12px] text-fg-muted">
            Subscriber Known: {r.decision.known ? "Yes" : "No"}
            {r.decision.reason ? `, Reason: ${r.decision.reason}` : ""}
          </div>
        </div>
      )}
    </Card>
  );
}
