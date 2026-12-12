import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { EyeOff } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Badge, Card, ErrorBox, Spinner } from "@/components/ui";
import { messageLook } from "@/lib/explain/colors";
import { explain, explainStatus } from "@/lib/explain/engine";
import {
  explainAvp,
  explainDiameterField,
  headerValueTokens,
  tokenizeN5,
  tokenizeSip,
} from "@/lib/explain/tokenize";
import type { Roles } from "@/lib/explain/roles";
import type { Explanation } from "@/lib/explain/types";
import { fmtTime } from "@/routes/trace";
import { Explainable, ExplanationView, TokenRow } from "./Explain";
import { messageEx } from "./explainers";
import { SMSBody } from "./SMSBody";

type FlowMessage = Schemas["TraceFlowMessage"];
type Detail = Schemas["TraceMessageDetail"];

export function MessagePanel({
  id,
  flowMsg,
  roles,
}: {
  id: number;
  flowMsg?: FlowMessage;
  roles: Roles;
}) {
  const msg = useQuery({
    queryKey: ["trace", "message", id],
    queryFn: () =>
      unwrap(api.GET("/trace/messages/{id}", { params: { path: { id } } })),
    staleTime: Infinity,
  });
  const m = msg.data;
  const ctx = React.useMemo(() => ({ who: roles.describe }), [roles]);
  const lines = React.useMemo(
    () =>
      !m || m.proto === "diameter"
        ? []
        : m.proto === "n5"
          ? tokenizeN5(m.raw, ctx)
          : tokenizeSip(m.raw, ctx),
    [m, ctx],
  );
  if (!m)
    return (
      <Card>
        <ErrorBox error={msg.error} />
        {!msg.error && (
          <div className="grid place-items-center py-10">
            <Spinner />
          </div>
        )}
      </Card>
    );

  const base = flowMsg ?? {
    proto: m.proto,
    method: "",
    is_request: !/^\d/.test(m.summary),
    status: Number(/^\d+/.exec(m.summary)?.[0] ?? 0),
    label: m.summary,
  };
  const look = messageLook(base);
  const res =
    m.fields.find((f) => f.name === "Experimental-Result") ??
    m.fields.find((f) => f.name === "Result-Code");
  const overview = messageEx(
    roles,
    {
      ...base,
      method: flowMsg?.method ?? m.summary.split(" ")[0],
      src: m.src,
      dst: m.dst,
      transport: m.transport,
      node: m.node,
      source: m.source,
    },
    m.proto === "sip" && !base.is_request
      ? m.summary.replace(/^\d+\s*/, "")
      : "",
    res
      ? {
          code: Number(/^\d+/.exec(res.value)?.[0] ?? 0),
          experimental: res.name === "Experimental-Result",
        }
      : undefined,
  );

  return (
    <Card className="overflow-hidden">
      <div className="border-b border-line px-4 py-2.5">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <span
                className={cn(
                  "mono rounded px-1.5 py-0.5 text-[10px] font-bold",
                  look.bg,
                  look.text,
                )}
                title={look.label}
              >
                {look.tag}
              </span>
              <h3 className={cn("text-sm font-semibold break-all", look.text)}>
                {m.summary}
              </h3>
            </div>
            <p className="mono mt-1 text-[12px] text-fg-muted">
              {roles.who(m.src, m.proto)?.text ?? m.src} →{" "}
              {roles.who(m.dst, m.proto)?.text ?? m.dst}
            </p>
            <p className="mono text-[11px] text-fg-subtle">
              {m.src} → {m.dst} · {m.transport.toUpperCase()} · {fmtTime(m.ts)}{" "}
              · {m.source}
              {m.node && ` (${m.node})`}
            </p>
          </div>
          {m.masked && (
            <Badge
              tone="accent"
              title="Keys and authentication vectors are never stored"
            >
              <EyeOff className="size-3" /> secrets masked
            </Badge>
          )}
        </div>
      </div>
      <section
        aria-label="What this message is"
        className="border-b border-line bg-surface-2/60 px-4 py-3"
      >
        <ExplanationView ex={overview} compact />
        <p className="mt-2 text-[11px] text-fg-subtle">
          Click any header, parameter, address or SDP line below for its own
          explanation.
        </p>
      </section>
      <Fields m={m} method={flowMsg?.method ?? ""} ctx={ctx} />
      {m.sms && <SMSBody d={m.sms} />}
      {m.proto === "diameter" ? (
        <div className="mono border-t border-line px-3 py-2 text-[12px] leading-5">
          {m.avps.map((a, i) => (
            <div
              key={i}
              style={{ paddingLeft: a.depth * 16 }}
              className="break-all"
            >
              <Explainable
                ex={() => explainAvp(a.name, a.value, ctx)}
                className="text-accent"
              >
                {a.name}
              </Explainable>{" "}
              {a.masked ? (
                <Badge tone="accent">hidden</Badge>
              ) : (
                <Explainable ex={() => explainAvp(a.name, a.value, ctx)}>
                  {a.value}
                </Explainable>
              )}
            </div>
          ))}
        </div>
      ) : (
        <div className="mono border-t border-line bg-bg px-3 py-2 text-[12px] leading-5 break-all whitespace-pre-wrap">
          {lines.map((l, i) => (
            <TokenRow key={i} line={l} className="min-h-5" />
          ))}
        </div>
      )}
    </Card>
  );
}

function fieldEx(
  m: Detail,
  name: string,
  value: string,
  method: string,
  ctx: { who: (a: string) => string | undefined },
): Explanation {
  if (m.proto === "diameter")
    return explainDiameterField(name, value, method, ctx);
  if (m.proto === "n5") return n5FieldEx(name, value, ctx);
  if (name === "Method") return explain("sip-method", value, ctx);
  if (name === "Status") {
    const code = Number(/^\d+/.exec(value)?.[0] ?? 0);
    return explainStatus(code, value.replace(/^\d+\s*/, ""), ctx);
  }
  if (name === "SDP connection" || name === "SDP media")
    return explain(
      "sdp-line",
      name === "SDP media" ? `m=${value}` : `c=IN IP4 ${value}`,
      ctx,
    );
  return explain("sip-header", name.replace(/ \d+$/, ""), ctx);
}

/** An N5 detail field, from the N5 KB where it has an entry. */
function n5FieldEx(
  name: string,
  value: string,
  ctx: { who: (a: string) => string | undefined },
): Explanation {
  switch (name) {
    case "Request":
      return explain("n5", value, ctx);
    case "Status":
      return explain("n5", `status ${value}`, ctx);
    case "Cause":
      return explain("n5", `cause ${value}`, ctx);
    case "Title":
      return explain("n5", `title ${value}`, ctx);
    case "Location":
      return explain("n5", "header location", ctx);
    case "Content-Type":
      return explain("n5", "header content-type", ctx);
    case "UE address":
      return explain("n5", "key ueIpv4", ctx);
    case "GPSI":
      return explain("n5", "key gpsi", ctx);
    case "Session":
      return explain(
        "n5",
        value.includes("/events-subscription") ? "key evSubsUri" : "key resUri",
        ctx,
      );
    case "Termination cause":
      return explain("n5", "key termCause", ctx);
    case "Events":
      return explain("n5", "key events", ctx);
    case "RAT type":
    case "Access type":
      return explain("n5", "key ratType", ctx);
    case "PCF address":
      return explain("n5", "header x-easyims-from", ctx);
  }
  return explain("n5", `key ${name}`, ctx);
}

/** Decoded fields that are SIP headers (tokenized like the raw text). */
function isHeaderField(name: string) {
  return !["Method", "Status", "SDP connection", "SDP media"].includes(name);
}

function Fields({
  m,
  method,
  ctx,
}: {
  m: Detail;
  method: string;
  ctx: { who: (a: string) => string | undefined };
}) {
  if (!m.fields.length) return null;
  return (
    <table className="w-full text-[12px]">
      <tbody>
        {m.fields.map((f, i) => (
          <tr
            key={i}
            className="border-b border-line align-top last:border-b-0"
          >
            <td className="px-3 py-1 whitespace-nowrap">
              <Explainable
                ex={() => fieldEx(m, f.name, f.value, method, ctx)}
                className="text-fg-subtle"
              >
                {f.name}
              </Explainable>
            </td>
            <td className="mono px-3 py-1 break-all">
              {m.proto === "sip" && isHeaderField(f.name) ? (
                <TokenRow
                  line={{
                    tokens: headerValueTokens(
                      f.name.replace(/ \d+$/, ""),
                      f.value,
                      ctx,
                    ),
                  }}
                />
              ) : (
                <Explainable
                  ex={() => fieldEx(m, f.name, f.value, method, ctx)}
                >
                  {f.value}
                </Explainable>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
