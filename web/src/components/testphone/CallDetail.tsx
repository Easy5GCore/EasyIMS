// The pieces of a test phone run that the run history and the live call
// view share, so both always look the same: the steps, the SIP messages the
// test line sent and received, and a call's summary (codec, who answered,
// the audio both ways).
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { Badge, Callout, Table, Td, Th } from "@/components/ui";
import { cn } from "@/lib/utils";
import {
  codecText,
  firstPacketText,
  hangupText,
  lossText,
  ms,
  stepTone,
  type TestPhoneCall,
  type TestPhoneStep,
} from "@/lib/testphone";
import type { Schemas } from "@/lib/api";

type TraceMessage = Schemas["TraceMessage"];

/** StepTable lists a run's steps, with a link to the SIP trace where it holds the dialog. */
export function StepTable({ steps, links = {} }: { steps: TestPhoneStep[]; links?: Record<string, number> }) {
  return (
    <Table>
      <thead>
        <tr>
          <Th>Step</Th>
          <Th>Result</Th>
          <Th>Took</Th>
          <Th>Detail</Th>
        </tr>
      </thead>
      <tbody>
        {steps.map((s) => (
          <tr key={s.name}>
            <Td>{s.label}</Td>
            <Td>
              <Badge tone={stepTone(s.status)}>{s.status}</Badge>
            </Td>
            <Td className="tabular-nums">{s.status === "skipped" ? "" : ms(s.duration_ms)}</Td>
            <Td className={s.status === "failed" ? "text-err" : "text-fg-muted"}>
              {s.detail}
              {s.call_id && links[s.call_id] ? (
                <>
                  {" "}
                  <Link to="/trace/$id" params={{ id: String(links[s.call_id]) }} className="text-accent hover:underline">
                    SIP trace
                  </Link>
                </>
              ) : null}
            </Td>
          </tr>
        ))}
      </tbody>
    </Table>
  );
}

/** SipMessageList shows the messages a test line sent and received; a click opens one. */
export function SipMessageList({ trace, hidden }: { trace: TraceMessage[]; hidden?: boolean }) {
  const [open, setOpen] = useState<number>();
  if (hidden)
    return (
      <p className="text-[12.5px] text-fg-muted">
        The SIP messages of a call to a phone name the subscriber and the phone: they need the subscribers.read
        permission.
      </p>
    );
  if (trace.length === 0)
    return <p className="text-[12.5px] text-fg-muted">No message was exchanged: the run stopped before it sent one.</p>;
  return (
    <ul className="divide-y divide-line rounded-md border border-line bg-surface-1">
      {trace.map((m, i) => (
        <li key={i}>
          <button
            type="button"
            className="flex w-full items-center gap-3 px-3 py-1.5 text-left text-[12px] hover:bg-surface-2"
            onClick={() => setOpen(open === i ? undefined : i)}
          >
            <span className="w-14 shrink-0 tabular-nums text-fg-subtle">{m.at_ms} ms</span>
            <Badge tone={m.dir === "send" ? "info" : "neutral"}>
              {m.line} {m.dir === "send" ? "→ P-CSCF" : "← P-CSCF"}
            </Badge>
            <span className="truncate font-mono">{m.summary}</span>
          </button>
          {open === i && (
            <pre className="overflow-x-auto bg-surface-2 px-4 py-2 font-mono text-[11.5px] leading-relaxed">{m.text}</pre>
          )}
        </li>
      ))}
    </ul>
  );
}

/** SipMessagesNote explains where the messages come from. */
export function SipMessagesNote() {
  return (
    <Callout tone="info" title="What the messages show" className="mt-3">
      They are what the test lines themselves sent and received, so they exist for every run, whether or not the SIP
      trace was capturing. Digest responses and resynchronisation tokens are masked. Where the SIP trace also holds the
      dialog, a link opens it.
    </Callout>
  );
}

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="label-caps">{label}</dt>
      <dd className="mt-0.5 truncate text-[13px]">{children}</dd>
    </div>
  );
}

/** CallFacts: who was called, who answered, the codec, the timings, who hung up. */
export function CallFacts({ call }: { call: TestPhoneCall }) {
  const who = call.answered_by;
  const timings = [
    call.progress_ms != null && `183 after ${ms(call.progress_ms)}`,
    call.ringing_ms != null && `180 after ${ms(call.ringing_ms)}`,
    call.answer_ms != null && `answered after ${ms(call.answer_ms)}`,
  ].filter(Boolean);
  return (
    <dl className="grid gap-x-6 gap-y-3 sm:grid-cols-2 xl:grid-cols-3">
      <Fact label="Called">
        {call.target_hidden ? (
          <span className="text-fg-muted">hidden (needs subscribers.read)</span>
        ) : (
          <span className="mono" title={call.request_uri}>
            {call.target}
          </span>
        )}{" "}
        <span className="text-fg-muted">
          from line {call.line} ({call.from})
        </span>
      </Fact>
      <Fact label="Answered by">
        {who ? (
          <>
            <span className="mono" title={who.contact}>
              {who.identity}
            </span>
            {who.user_agent && <span className="text-fg-muted"> · {who.user_agent}</span>}
            {who.diverted && (
              <Badge tone="warn" className="ml-1.5">
                forwarded
              </Badge>
            )}
          </>
        ) : call.target_hidden && call.answer_ms != null ? (
          <span className="text-fg-muted">hidden</span>
        ) : (
          <span className="text-fg-muted">{call.sip_status && call.sip_status >= 300 ? "not answered" : "—"}</span>
        )}
      </Fact>
      <Fact label="Codec">{codecText(call.codec)}</Fact>
      <Fact label="Signalling">{timings.length ? timings.join(", ") : "—"}</Fact>
      <Fact label="Final answer">
        {call.sip_status ? (
          <span className={cn(call.sip_status >= 300 && "text-err")}>
            {call.sip_status} {call.sip_reason}
            {call.reason && <span className="text-fg-muted"> ({call.reason})</span>}
          </span>
        ) : (
          "—"
        )}
      </Fact>
      <Fact label="Talk time">
        {call.talk_ms ? ms(call.talk_ms) : "—"}
        {call.hangup_by && <span className="text-fg-muted"> · hung up by {hangupText(call)}</span>}
      </Fact>
    </dl>
  );
}

/** MediaTable shows the audio both ways: what the line measured and what the phone reported over RTCP. */
export function MediaTable({ call }: { call: TestPhoneCall }) {
  const to = call.to_callee;
  const from = call.from_callee;
  const far = call.far_end;
  const row = (label: string, a: React.ReactNode, b: React.ReactNode) => (
    <tr>
      <Td className="text-fg-muted">{label}</Td>
      <Td className="tabular-nums">{a}</Td>
      <Td className="tabular-nums">{b}</Td>
    </tr>
  );
  const reported = far && far.reports > 0;
  return (
    <div className="overflow-x-auto">
      <Table>
        <thead>
          <tr>
            <Th />
            <Th>Tone to the callee</Th>
            <Th>Audio from the callee</Th>
          </tr>
        </thead>
        <tbody>
          {row(
            "Packets",
            <>
              {to.packets} sent
              {reported && far.received != null && <span className="text-fg-muted"> · {far.received} received by the phone</span>}
            </>,
            <>
              {from.packets} received
              {far?.phone_sent != null && <span className="text-fg-muted"> · the phone says it sent {far.phone_sent}</span>}
            </>,
          )}
          {row(
            "Loss",
            reported ? lossText(to) : <span className="text-fg-muted">not reported</span>,
            from.packets ? lossText(from) : "—",
          )}
          {row(
            "Jitter",
            reported ? `${to.jitter_ms.toFixed(1)} ms` : <span className="text-fg-muted">not reported</span>,
            from.packets ? `${from.jitter_ms.toFixed(1)} ms` : "—",
          )}
          {row("First packet", "—", firstPacketText(from))}
          {row(
            "Round trip (RTCP)",
            reported && far.rtt_ms != null ? ms(far.rtt_ms) : <span className="text-fg-muted">—</span>,
            "",
          )}
          {(from.speech_frames ?? 0) + (from.sid_frames ?? 0) > 0 &&
            row(
              "AMR frames",
              "",
              <>
                {from.speech_frames ?? 0} speech, {from.sid_frames ?? 0} silence (SID)
                {from.cmr != null && <span className="text-fg-muted"> · asked for mode {from.cmr}</span>}
              </>,
            )}
          {(from.max_gap_ms ?? 0) > 0 && row("Longest gap", "", ms(from.max_gap_ms ?? 0))}
        </tbody>
      </Table>
      <p className="px-3 pt-2 text-[11.5px] text-fg-subtle">
        Tone to the callee: the test line counts what it sent; the loss, jitter and round trip are the phone's own RTCP
        reports, when it sends them. Audio from the callee: measured by the test line from the RTP sequence numbers and
        timestamps (RFC 3550). A phone sends few packets while its microphone hears silence (SID frames).
      </p>
    </div>
  );
}

/** CallEvents is the call's progress, line by line. */
export function CallEvents({ call }: { call: TestPhoneCall }) {
  const tone = { info: "text-fg-muted", send: "text-info", recv: "text-fg", ok: "text-ok", error: "text-err" } as const;
  return (
    <ol className="space-y-0.5 font-mono text-[12px]">
      {call.events.map((e, i) => (
        <li key={i} className="flex gap-3">
          <span className="w-16 shrink-0 text-right tabular-nums text-fg-subtle">{ms(e.at_ms)}</span>
          <span className="w-9 shrink-0 text-fg-subtle">{e.kind === "send" ? "→" : e.kind === "recv" ? "←" : ""}</span>
          <span className={tone[e.kind]}>{e.text}</span>
        </li>
      ))}
    </ol>
  );
}
