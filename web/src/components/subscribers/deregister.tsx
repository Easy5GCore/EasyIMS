import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import { deregisterSummary } from "@/lib/deregister";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dialog,
  Dot,
  ErrorBox,
  Spinner,
} from "@/components/ui";

export type DeregisterResult = Schemas["DeregisterResult"];
type Mode = Schemas["DeregisterInput"]["mode"];
type Detail = Schemas["SubscriberDetail"];

/** How long the page watches closely after a de-registration. */
export const watchMs = 90_000;

const modes: {
  key: Mode;
  label: string;
  text: string;
  recommended?: boolean;
}[] = [
  {
    key: "reregister",
    label: "De-register; the phone registers again",
    recommended: true,
    text: "The HSS tells the S-CSCF to end the registration (Cx Registration-Termination-Request, reason SERVER_CHANGE). The S-CSCF's reg-event NOTIFY tells the phone its registration was deactivated: the phone drops its IPsec security associations with the P-CSCF and starts a new registration straight away, which loads the current service profile (iFC). It is unreachable for those few seconds, and a call in progress may drop.",
  },
  {
    key: "block",
    label: "De-register and block",
    text: "EasyIMS first disables the subscriber in the HSS, then the HSS ends the registration (reason PERMANENT_TERMINATION). The NOTIFY tells the phone its registration was rejected: it ends its IMS calls and does not register again on its own, and any REGISTER it still sends is refused until you enable the subscriber. Calls and SMS to it fail meanwhile.",
  },
];

/**
 * DeregisterDialog asks how to end a subscriber's IMS registration and
 * explains what the phone does. Blocking also disables the subscriber, so
 * it needs subscribers.write.
 */
export function DeregisterDialog({
  imsi,
  open,
  onOpenChange,
  canBlock,
  onDone,
}: {
  imsi: string;
  open: boolean;
  onOpenChange: (v: boolean) => void;
  canBlock: boolean;
  onDone: (r: DeregisterResult) => void;
}) {
  const qc = useQueryClient();
  const [mode, setMode] = useState<Mode>("reregister");
  const run = useMutation({
    mutationFn: (m: Mode) =>
      unwrap(
        api.POST("/subscribers/{imsi}/deregister", {
          params: { path: { imsi } },
          body: { mode: m },
        }),
      ),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: ["subscriber", imsi] });
      void qc.invalidateQueries({
        queryKey: ["subscriber-registration", imsi],
      });
      void qc.invalidateQueries({ queryKey: ["subscribers"] });
      onDone(r);
      onOpenChange(false);
    },
  });
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!v) run.reset();
        onOpenChange(v);
      }}
      title={`De-register ${imsi}?`}
      description="Ends the phone's IMS registration from the network side. Only the IMS registration ends: nothing is sent to the packet core, and the phone keeps its data connection. When the HSS has no S-CSCF recorded but the S-CSCF still holds the phone (after a database failure or restore), EasyIMS ends the registration at the S-CSCF directly and clears both."
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button
            variant={mode === "block" ? "danger" : "primary"}
            loading={run.isPending}
            onClick={() => run.mutate(mode)}
          >
            {mode === "block" ? "De-register and block" : "De-register"}
          </Button>
        </>
      }
    >
      <ErrorBox error={run.error} className="mb-3" />
      <div
        className="space-y-1.5"
        role="radiogroup"
        aria-label="What the phone does next"
      >
        {modes.map((m) => {
          const disabled = m.key === "block" && !canBlock;
          return (
            <label
              key={m.key}
              className={cn(
                "flex gap-3 rounded-md border px-3 py-2 text-sm",
                disabled
                  ? "cursor-not-allowed border-line opacity-60"
                  : "cursor-pointer",
                !disabled &&
                  (mode === m.key
                    ? "border-accent/40 bg-accent-soft"
                    : "border-line hover:bg-surface-2"),
              )}
            >
              <input
                type="radio"
                name="deregister-mode"
                className="mt-1"
                checked={mode === m.key}
                disabled={disabled}
                onChange={() => setMode(m.key)}
              />
              <span>
                <span className="font-medium">{m.label}</span>
                {m.recommended && (
                  <Badge tone="accent" className="ml-2">
                    recommended
                  </Badge>
                )}
                <span className="block text-[12.5px] text-fg-muted">
                  {m.text}
                  {disabled && (
                    <>
                      {" "}
                      Blocking disables the subscriber, which needs the{" "}
                      <span className="mono">subscribers.write</span>{" "}
                      permission.
                    </>
                  )}
                </span>
              </span>
            </label>
          );
        })}
      </div>
    </Dialog>
  );
}

/** useRegistration reads the S-CSCF's live view of the subscriber. */
export function useRegistration(imsi: string, fast: boolean) {
  return useQuery({
    queryKey: ["subscriber-registration", imsi],
    queryFn: () =>
      unwrap(
        api.GET("/subscribers/{imsi}/registration", {
          params: { path: { imsi } },
        }),
      ),
    refetchInterval: fast ? 2_000 : 15_000,
  });
}

function expiresText(n: number) {
  if (n <= 0) return "being removed";
  if (n < 120) return `expires in ${n} s`;
  if (n < 7200) return `expires in ${Math.round(n / 60)} min`;
  return `expires in ${Math.round(n / 3600)} h`;
}

/**
 * RegistrationCard shows the S-CSCF's live view of the registration and,
 * after a de-registration from this page, what became of it.
 */
export function RegistrationCard({
  s,
  fast,
  last,
}: {
  s: Detail;
  fast: boolean;
  last?: DeregisterResult;
}) {
  const q = useRegistration(s.imsi, fast);
  const reg = q.data;
  return (
    <Card>
      <CardHeader
        title="Registration at the S-CSCF"
        description="Live: the phones bound to the subscriber's public identity at the S-CSCF, the IMS registrar. Updated every 15 s, every 2 s for a minute and a half after a de-registration."
      />
      {last && <LastDeregistration s={s} last={last} reg={reg} />}
      {q.error ? (
        <ErrorBox error={q.error} className="m-4" />
      ) : !reg ? (
        <div className="px-4 py-3">
          <Spinner />
        </div>
      ) : !reg.available ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          Not known right now{reg.reason ? `: ${reg.reason}` : ""}.
        </p>
      ) : reg.state === "not_registered" ? (
        <p className="flex items-center gap-1.5 px-4 py-3 text-[12.5px] text-fg-muted">
          <Dot /> The S-CSCF holds none of the subscriber's public identities:
          no phone is registered.
        </p>
      ) : (
        <div className="space-y-2 px-4 py-3 text-[12.5px]">
          <div className="flex flex-wrap items-center gap-2">
            <span className="mono">{reg.impu}</span>
            {reg.state === "registered" ? (
              <Badge tone="ok">
                <Dot tone="ok" /> registered
              </Badge>
            ) : (
              <Badge>unregistered</Badge>
            )}
            <span className="text-fg-subtle">checked {fmtTime(reg.at)}</span>
          </div>
          {reg.contacts.length === 0 ? (
            <p className="text-fg-muted">
              No phone is bound to it (kept for calls to it while unregistered).
            </p>
          ) : (
            <ul className="space-y-1">
              {reg.contacts.map((c) => (
                <li key={c.contact} className="flex flex-wrap gap-x-2">
                  <span className="mono break-all">{c.contact}</span>
                  <span
                    className={cn(
                      "text-fg-muted",
                      c.expires_in <= 0 && "text-warn",
                    )}
                  >
                    {expiresText(c.expires_in)}
                  </span>
                  {c.client && (
                    <span className="text-fg-subtle">{c.client}</span>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </Card>
  );
}

/** LastDeregistration follows a de-registration made from this page. */
function LastDeregistration({
  s,
  last,
  reg,
}: {
  s: Detail;
  last: DeregisterResult;
  reg?: Schemas["Registration"];
}) {
  const at = new Date(last.at).getTime();
  const since = s.ims?.scscf_timestamp
    ? new Date(s.ims.scscf_timestamp).getTime()
    : 0;
  // The HSS records the serving S-CSCF again at the new registration.
  const back = s.registered && since > at;
  const bound = reg?.available && (reg.contacts.length ?? 0) > 0;
  let tone: "ok" | "warn" | "info" = "info";
  let text: React.ReactNode;
  // What the HSS and the S-CSCF each had, and what was ended (they can
  // disagree after a database failure).
  const sum = deregisterSummary(last);
  if (!sum.acted) {
    tone = sum.tone;
    text = sum.text;
  } else if (last.mode === "reregister") {
    if (back) {
      tone = "ok";
      text = (
        <>
          The phone registered again at {fmtTime(s.ims!.scscf_timestamp!)} (
          {Math.max(0, Math.round((since - at) / 1000))} s later).
        </>
      );
    } else {
      text =
        "Waiting for the phone to register again. A phone that is switched off or out of coverage comes back when it next registers.";
    }
  } else if (bound) {
    text =
      "The S-CSCF removes the phone's binding within about 10 s (its registration timer).";
  } else {
    tone = "ok";
    text = "The phone is de-registered.";
  }
  return (
    <div className="border-b border-line px-4 py-3">
      <Callout
        tone={tone}
        title={`De-registered ${fmtRelative(last.at)} (${last.mode === "block" ? "blocked" : "asked to register again"})`}
      >
        <span className="block">
          {last.sent_to ? (
            <>
              The HSS sent the Registration-Termination-Request to{" "}
              <span className="mono">{last.sent_to}</span> (reason{" "}
              <span className="mono">
                {last.reason === "server_change"
                  ? "SERVER_CHANGE"
                  : "PERMANENT_TERMINATION"}
              </span>
              ) at {fmtTime(last.at)}; the phone's reg-event NOTIFY says{" "}
              <span className="mono">
                {last.mode === "block" ? "rejected" : "deactivated"}
              </span>
              .{" "}
            </>
          ) : null}
          {sum.acted && sum.text ? <>{sum.text} </> : null}
          {text}
          {last.disabled && (
            <>
              {" "}
              The subscriber is disabled: the HSS refuses its registrations
              until you enable it.
            </>
          )}
        </span>
      </Callout>
    </div>
  );
}
