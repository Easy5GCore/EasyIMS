import { EyeOff } from "lucide-react";
import type { Schemas } from "@/lib/api";
import { lookupFirst, toExplanation } from "@/lib/explain/engine";
import type { Explanation } from "@/lib/explain/types";
import { Badge } from "@/components/ui";
import { Explainable } from "./Explain";

type SMSDecoded = Schemas["SMSDecoded"];
type SMSField = Schemas["SMSField"];

/** smsEx explains one element of an SMS body: its value first (a cause), then its key. */
export function smsEx(key: string, value = ""): Explanation {
  const raw = value ? `${key} ${value}` : key;
  return toExplanation("sms", raw, lookupFirst("sms", [raw, key]), {}, { value });
}

const layerTone: Record<SMSField["layer"], "info" | "accent" | "neutral"> = {
  RP: "info",
  TP: "accent",
  UDH: "neutral",
};

/**
 * SMSBody shows the RP and TP layers of an application/vnd.3gpp.sms body.
 * Traces never hold the text: the server masks it before storage.
 */
export function SMSBody({ d }: { d: SMSDecoded }) {
  const rpType = `${d.rp} ${d.direction}`;
  return (
    <section aria-label="SMS" className="border-t border-line">
      <div className="flex flex-wrap items-center gap-2 bg-surface-2/60 px-3 py-2 text-[12px]">
        <span className="font-semibold">SMS</span>
        <Explainable ex={() => smsEx(rpType)} className="mono font-medium">
          {d.rp}
        </Explainable>
        {d.tp && (
          <>
            <span className="text-fg-subtle">carrying</span>
            <Explainable ex={() => smsEx(d.tp!)} className="mono font-medium">
              {d.tp}
            </Explainable>
          </>
        )}
        <span className="text-fg-subtle">
          {d.direction === "ms-to-network" ? "from the phone" : "to the phone"}
        </span>
        <Badge tone="accent" title="SMS text is masked before a trace is stored">
          <EyeOff className="size-3" /> text not recorded
        </Badge>
      </div>
      {d.error && (
        <p className="px-3 py-1.5 text-[12px] text-err">
          Decoding stopped: {d.error}
        </p>
      )}
      <table className="w-full text-[12px]">
        <tbody>
          {d.fields.map((f, i) => (
            <tr key={i} className="border-b border-line align-top last:border-b-0">
              <td className="w-0 px-3 py-1 whitespace-nowrap">
                <Badge tone={layerTone[f.layer]}>{f.layer}</Badge>
              </td>
              <td className="px-2 py-1 whitespace-nowrap">
                <Explainable ex={() => smsEx(f.key)} className="text-fg-subtle">
                  {f.name}
                </Explainable>
                <span className="mono ml-1.5 text-[10.5px] text-fg-subtle">
                  {f.key}
                </span>
              </td>
              <td className="mono px-3 py-1 break-all">
                <Explainable ex={() => smsEx(f.key, f.value)}>{f.value}</Explainable>
                {f.raw && (
                  <span className="ml-2 text-[10.5px] text-fg-subtle">{f.raw}</span>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="mono border-t border-line bg-bg px-3 py-2 text-[11.5px] leading-5 break-all text-fg-muted">
        {d.hex}
      </div>
    </section>
  );
}
