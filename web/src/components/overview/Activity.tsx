// The Overview's second row: Calls, Messaging, Media and Errors, each a
// card split into cells. None of these figures is split by access (the
// Access card has the ones that can be).
import { Link } from "@tanstack/react-router";
import {
  AudioLines,
  CircleDollarSign,
  MessageSquare,
  PhoneCall,
  TriangleAlert,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { ErrorBox, Tip } from "@/components/ui";
import {
  type Card,
  type Overview,
  Sparkline,
  useImsOverview,
  windowText,
} from "./ImsTraffic";
import { useCallAccess } from "./AccessCard";
import { Cell, N, Split, SplitCard, drill } from "./parts";
import { useLiveQuery } from "@/lib/live";

const fig = (c: Card | undefined, label: string) =>
  c?.figures.find((f) => f.label === label)?.value;
const num = (v: number | undefined) =>
  v === undefined ? "—" : v.toLocaleString();

/** Trend is the cell with a card's sparkline. */
function Trend({ card, o, note }: { card: Card; o: Overview; note: string }) {
  const to = Math.floor(new Date(o.checked_at).getTime() / 1000);
  const from = to - o.window_seconds;
  const ok = card.available && card.trend.length >= 2;
  return (
    <div className="col-span-2 flex min-h-20 min-w-0 flex-col bg-surface px-4 py-2.5">
      {ok ? (
        <Tip content={note}>
          <div className="min-h-8 flex-1 cursor-default">
            <Sparkline card={card} from={from} to={to} className="h-full" />
          </div>
        </Tip>
      ) : (
        <p
          className={cn(
            "truncate text-[11.5px]",
            card.available ? "text-fg-subtle" : "text-warn",
          )}
        >
          {card.available ? (card.trend_note ?? "No trend yet") : card.reason}
        </p>
      )}
      <p className="mt-auto pt-1 text-[11px] text-fg-subtle">
        last {windowText(o.window_seconds)}
      </p>
    </div>
  );
}

function useSmsStatus(enabled: boolean) {
  return useLiveQuery({
    topic: "status:sms",
    queryKey: ["sms-status"],
    queryFn: () => unwrap(api.GET("/sms/status")),
    enabled,
    refetchInterval: 5000,
  });
}

function useMmsStatus(enabled: boolean) {
  return useLiveQuery({
    topic: "status:mms",
    queryKey: ["mms-status"],
    queryFn: () => unwrap(api.GET("/mms/status")),
    enabled,
    refetchInterval: 5000,
  });
}

const rows = "grid-cols-2 grid-rows-[auto_auto_1fr]";

function CallsCard({ o }: { o: Overview }) {
  const can = useCan();
  const usage = useCallAccess(can("cdr.read")).data;
  const c = o.calls;
  return (
    <SplitCard
      icon={<PhoneCall />}
      title="Calls"
      link={
        can("logs.read") ? (
          <Link className={drill} to="/trace" search={{ kind: "call" }}>
            Trace
          </Link>
        ) : undefined
      }
    >
      <Split className={cn("h-full", rows)}>
        <Cell
          label="Active"
          value={c.available ? c.value.toLocaleString() : "—"}
          muted={!c.available}
          tone={c.available && c.value > 0 ? "info" : "neutral"}
          sub={c.available ? (c.note ?? "calls now") : c.reason}
          tip="Calls the P-CSCF holds a dialog for, answered or being set up, counted once per Call-ID: an on-net call between two UEs is one call. When the P-CSCF's dialog list is too large to read in one RPC reply, the count comes from its dialog statistics instead, which count dialogs: the figure then says so."
        />
        <Cell
          label="Setting up"
          value={c.available ? num(fig(c, "setting up")) : "—"}
          muted={!c.available}
          sub="no final reply yet"
          tip="Calls among the active ones that have no final reply yet (ringing or being set up)."
        />
        <Cell
          label="Placed 24 h"
          value={usage ? usage.all.calls.toLocaleString() : "—"}
          muted={!usage}
          sub={
            usage ? (
              <>
                <N tone="ok">{usage.all.answered}</N> answered
              </>
            ) : (
              "needs call records access"
            )
          }
          tip="Calls that started in the last 24 hours, from the call records (the built-in test phone's left out), all accesses."
        />
        <Cell
          label="Failed 24 h"
          value={usage ? usage.all.failed.toLocaleString() : "—"}
          muted={!usage}
          tone={usage && usage.all.failed > 0 ? "err" : "neutral"}
          sub="unreachable/failed"
          tip="Calls of the last 24 hours that ended unreachable or failed (call records). Busy, no answer, cancelled and declined calls aren't counted."
        />
        <Trend
          card={c}
          o={o}
          note="Active calls over the last hour, sampled by EasyIMS every minute."
        />
      </Split>
    </SplitCard>
  );
}

function MessagingCard({ o }: { o: Overview }) {
  const can = useCan();
  const sms = useSmsStatus(can("sms.read")).data?.status;
  const mmsQ = useMmsStatus(can("mms.read")).data;
  const mms = mmsQ?.running ? mmsQ.mmsc?.message_counts : undefined;
  const m = o.messages;
  return (
    <SplitCard
      icon={<MessageSquare />}
      title="Messaging"
      link={
        can("sms.read") ? (
          <Link className={drill} to="/sms">
            SMS
          </Link>
        ) : undefined
      }
    >
      <Split className="h-full grid-cols-2 grid-rows-[auto_auto_1fr]">
        <Cell
          label="SMS delivered"
          value={num(sms?.delivered)}
          muted={!sms}
          tone={sms && sms.delivered > 0 ? "ok" : "neutral"}
          sub={sms ? "built-in SMSC" : "not available"}
          tip="Messages the built-in SMSC has delivered, as the SMSC counts them. Not split by access: the SMSC doesn't know which access a phone is on."
        />
        <Cell
          label="SMS queued"
          value={num(sms?.waiting)}
          muted={!sms}
          tone={sms && sms.waiting > 0 ? "warn" : "neutral"}
          sub="in the queue"
          tip="Messages in the SMSC's queue: queued, dispatched, or waiting for a retry or for the recipient to register."
        />
        <Cell
          label="SMS failed"
          value={num(sms ? sms.failed + sms.expired : undefined)}
          muted={!sms}
          tone={sms && sms.failed + sms.expired > 0 ? "err" : "neutral"}
          sub={
            sms ? (
              <>
                <N>{sms.failed}</N> failed · <N>{sms.expired}</N> expired
              </>
            ) : undefined
          }
          tip="Messages the SMSC couldn't deliver: failed (refused or undeliverable) plus expired (still undelivered when their validity ended)."
        />
        <Cell
          label="MMS delivered"
          value={mms ? num(mms.delivered ?? 0) : "—"}
          muted={!mms}
          sub={
            mms ? (
              <>
                <N tone={mms.queued ? "warn" : undefined}>{mms.queued ?? 0}</N>{" "}
                queued
              </>
            ) : (
              "MMS is off"
            )
          }
          tip="Picture and group messages the MMSC has delivered, and the ones still queued, as the MMSC counts them. Shown only while MMS is on."
        />
        <Cell
          label="SIP MSGs 1 h"
          value={m.available ? m.value.toLocaleString() : "—"}
          muted={!m.available}
          sub={m.available ? "SMS over IMS" : m.reason}
          tip="SIP MESSAGE requests (SMS over IMS, and delivery reports) the P-CSCF received in the last hour, from Prometheus. A message crosses the P-CSCF once per leg, so one text counts more than once. Not split by access."
        />
        <Cell
          label="Refused 1 h"
          value={m.available ? num(fig(m, "refused")) : "—"}
          muted={!m.available}
          tone={
            m.available && (fig(m, "refused") ?? 0) > 0 ? "warn" : "neutral"
          }
          sub="4xx–6xx replies"
          tip="Final 4xx, 5xx and 6xx replies to those MESSAGE requests in the last hour, from Prometheus. The count includes authentication challenges (401, 407), so a few are normal."
        />
      </Split>
    </SplitCard>
  );
}

function MediaCard({ o }: { o: Overview }) {
  const can = useCan();
  const m = o.media;
  const ch = o.charging;
  return (
    <SplitCard
      icon={<AudioLines />}
      title="Media"
      link={
        can("config.read") ? (
          <Link
            className={drill}
            to="/config/$component"
            params={{ component: "rtpengine" }}
          >
            RTPengine
          </Link>
        ) : undefined
      }
    >
      <Split
        className={cn("h-full", ch ? rows : "grid-cols-2 grid-rows-[auto_1fr]")}
      >
        <Cell
          label="Sessions"
          value={m.available ? m.value.toLocaleString() : "—"}
          muted={!m.available}
          sub={m.available ? "in rtpengine" : m.reason}
          tip="rtpengine's current sessions: a call's media stays here a little after the call ends, until rtpengine deletes it."
        />
        <Cell
          label="Packets/s"
          value={m.available ? num(fig(m, "packets/s")) : "—"}
          muted={!m.available}
          sub="relayed now"
          tip="rtpengine's current packet rate, all sessions."
        />
        {ch ? (
          <>
            <Cell
              label="Charged now"
              value={ch.available ? ch.value.toLocaleString() : "—"}
              muted={!ch.available}
              icon={<CircleDollarSign />}
              sub="online-charged calls"
              tip="Calls the S-CSCF holds a Diameter Ro session for with the charging system (OCS, or CHF through easyims-chfgw)."
            />
            <Cell
              label="Refused"
              value={ch.available ? num(fig(ch, "refused")) : "—"}
              muted={!ch.available}
              tone={
                ch.available && (fig(ch, "refused") ?? 0) > 0
                  ? "warn"
                  : "neutral"
              }
              sub={
                ch.available ? (
                  <>
                    <N>{fig(ch, "uncharged") ?? 0}</N> uncharged
                  </>
                ) : undefined
              }
              tip="Uncharged: calls let through without charging because the charging system couldn't be reached. Refused: calls the charging system refused (out of credit, unknown subscriber, rating failed). Both count since the S-CSCF started."
              to={
                can("config.read") ? (
                  <Link className={drill} to="/charging">
                    Charging
                  </Link>
                ) : undefined
              }
            />
          </>
        ) : null}
        <Trend card={m} o={o} note="rtpengine sessions over the last hour." />
      </Split>
    </SplitCard>
  );
}

function ErrorsCard({ o }: { o: Overview }) {
  const can = useCan();
  const e = o.sip_errors;
  const f = (l: string) => e.figures.find((x) => x.label === l)?.value;
  const err = (v: number | undefined) => (v && v > 0 ? "err" : "neutral");
  return (
    <SplitCard
      icon={<TriangleAlert />}
      title="Errors"
      badge={
        <span className="rounded bg-surface-3 px-1.5 py-px text-[10.5px] font-medium whitespace-nowrap text-fg-muted">
          last {windowText(o.window_seconds)}
        </span>
      }
      link={
        can("logs.read") ? (
          <Link className={drill} to="/trace" search={{ status: "failed" }}>
            Failed
          </Link>
        ) : undefined
      }
    >
      <Split className={cn("h-full", rows)}>
        <Cell
          label="SIP"
          value={e.available ? num(f("SIP")) : "—"}
          muted={!e.available}
          tone={err(f("SIP"))}
          sub="4xx–6xx replies"
          tip="Final 4xx–6xx replies through the P-CSCF to calls, registrations and messages, without the 401/407 challenges and 487s (a failed on-net call counts once per leg)."
        />
        <Cell
          label="Diameter"
          value={e.available ? num(f("Diameter")) : "—"}
          muted={!e.available}
          tone={err(f("Diameter"))}
          sub="Rx · Cx"
          tip="Rx AARs refused or unanswered, Cx timeouts and the Cx errors pyHSS reports."
        />
        <Cell
          label="N5"
          value={
            e.available ? (f("N5") === undefined ? "off" : num(f("N5"))) : "—"
          }
          muted={!e.available || f("N5") === undefined}
          tone={err(f("N5"))}
          sub="PCF authorizations"
          tip="Policy authorizations the PCF refused or that couldn't reach it. Shows off while N5 is off."
        />
        <Cell
          label="Total"
          value={e.available ? e.value.toLocaleString() : "—"}
          muted={!e.available}
          tone={e.available && e.value > 0 ? "err" : "neutral"}
          sub={e.available ? "all three" : e.reason}
          tip="SIP, Diameter and N5 failures of the last hour together."
        />
        <Trend
          card={e}
          o={o}
          note="Errors per five minutes over the last hour."
        />
      </Split>
    </SplitCard>
  );
}

/** Activity is the Overview's second row. */
export function Activity() {
  const can = useCan();
  const q = useImsOverview(can("services.read"));
  if (!can("services.read")) return null;
  if (q.error) return <ErrorBox error={q.error} className="mb-4" />;
  const o = q.data;
  if (!o)
    return (
      <div className="mb-4 h-[250px] animate-pulse rounded-lg bg-surface-2/60" />
    );
  return (
    <div className="mb-4 grid gap-3 md:grid-cols-2 xl:grid-cols-4">
      <CallsCard o={o} />
      <MessagingCard o={o} />
      <MediaCard o={o} />
      <ErrorsCard o={o} />
    </div>
  );
}
