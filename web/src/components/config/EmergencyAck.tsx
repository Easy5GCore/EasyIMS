import { useId } from "react";
import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, Siren } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { ackSummary, type EmergencyAck } from "@/lib/emergency";
import { cn } from "@/lib/utils";
import { ErrorBox } from "@/components/ui";

export const emergencyAckKey = ["ims-emergency-ack"] as const;

/** useEmergencyAck loads the setup-time acknowledgement that there is no emergency calling (ADR-0020). */
export function useEmergencyAck() {
  return useQuery({
    queryKey: emergencyAckKey,
    queryFn: () => unwrap(api.GET("/ims/emergency-ack")),
  });
}

/**
 * EmergencyAckCard is the IMS setup wizard's required acknowledgement: a
 * checkbox until it is stored, then the stored record, read-only.
 */
export function EmergencyAckCard({
  ack,
  error,
  ticked,
  onTick,
  disabled,
}: {
  ack?: EmergencyAck;
  error?: unknown;
  ticked: boolean;
  onTick: (v: boolean) => void;
  /** No config.write: the box can't be ticked. */
  disabled?: boolean;
}) {
  const id = useId();
  const done = !!ack?.acknowledged;
  return (
    <section
      aria-labelledby={`${id}-title`}
      className="rounded-md border border-warn/40 bg-warn-soft px-4 py-3 text-sm"
    >
      <div className="flex items-start gap-2.5">
        <Siren className="mt-0.5 size-4 shrink-0 text-warn" aria-hidden />
        <div className="min-w-0 flex-1 space-y-2 text-fg">
          <p id={`${id}-title`} className="font-medium">
            No emergency calling
          </p>
          <ErrorBox error={error} />
          {ack && (
            <p id={`${id}-statement`} className="text-fg/90">
              {ack.statement}
            </p>
          )}
          {ack && done && (
            <p className="flex items-center gap-2 text-[13px] text-fg">
              <CheckCircle2 className="size-4 shrink-0 text-ok" aria-hidden />
              <span>{ackSummary(ack)}</span>
            </p>
          )}
          {ack && !done && (
            <>
              {ack.by && (
                <p className="text-[12.5px] text-fg-muted">{ackSummary(ack)}</p>
              )}
              <label
                className={cn(
                  "flex items-start gap-2 font-medium",
                  disabled ? "opacity-60" : "cursor-pointer",
                )}
              >
                <input
                  type="checkbox"
                  className="mt-0.5 size-4 shrink-0"
                  required
                  aria-describedby={`${id}-statement`}
                  checked={ticked}
                  disabled={disabled}
                  onChange={(e) => onTick(e.target.checked)}
                />
                <span>
                  I understand that this system provides no emergency calling.
                  Required before deploying.
                </span>
              </label>
              <p className="text-[12px] text-fg-muted">
                Deploying records your user name and the time with this
                acknowledgement, and in the audit log.
              </p>
            </>
          )}
        </div>
      </div>
    </section>
  );
}

/**
 * EmergencyAckStatus is the stored acknowledgement, read-only, for pages
 * that say emergency calls are not supported.
 */
export function EmergencyAckStatus({ className }: { className?: string }) {
  const { data } = useEmergencyAck();
  if (!data) return null;
  return (
    <p
      className={cn(
        "flex items-center gap-1.5 text-[12.5px]",
        data.acknowledged ? "text-fg-muted" : "text-fg",
        className,
      )}
    >
      {data.acknowledged && (
        <CheckCircle2 className="size-3.5 shrink-0 text-ok" aria-hidden />
      )}
      <span>{ackSummary(data)}</span>
    </p>
  );
}
