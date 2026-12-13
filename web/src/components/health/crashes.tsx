import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { ackNoteMax, crashCause, toAcknowledge } from "@/lib/crashes";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { Button, Dialog, ErrorBox, Field, Textarea } from "@/components/ui";

type CrashState = Schemas["CrashState"];

/**
 * CrashAck shows a function's crash acknowledgements and, for crashes
 * nobody acknowledged yet, the Acknowledge button (config.write): a
 * confirm step lists the crashes it covers and takes an optional note.
 */
export function CrashAck({
  name,
  crashes,
}: {
  name: string;
  crashes: CrashState;
}) {
  const can = useCan();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [note, setNote] = useState("");
  const pending = toAcknowledge(crashes.items);
  // items holds the latest 20: the count comes from the totals.
  const unacked = crashes.total - crashes.acknowledged;
  const run = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/ims/health/crash-ack", {
          body: {
            units: crashes.units,
            through: crashes.latest ?? undefined,
            note: note.trim() || undefined,
          },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["ims-health"] });
      setOpen(false);
      setNote("");
    },
  });
  const last = [...crashes.acks].sort((a, b) => b.at.localeCompare(a.at))[0];
  return (
    <div className="space-y-1.5 text-[12px]">
      {last && (
        <p className="text-fg-muted">
          Crashes through {fmtTime(last.through)} acknowledged by {last.by}{" "}
          {fmtRelative(last.at)}
          {last.note ? <>: “{last.note}”</> : "."}
        </p>
      )}
      {crashes.units.length > 0 && can("config.write") && (
        <Button size="sm" onClick={() => setOpen(true)}>
          Acknowledge{" "}
          {unacked === 1 ? "crash" : `${unacked} crashes`}
        </Button>
      )}
      <Dialog
        open={open}
        onOpenChange={(v) => {
          if (!v) run.reset();
          setOpen(v);
        }}
        title={`Acknowledge the ${name} crashes?`}
        description="The crashes below no longer make the card a warning. They still count in Crashes (7 days), marked acknowledged, and a crash after them warns again. Who acknowledged them, when and the note go in the audit log."
        footer={
          <>
            <Button onClick={() => setOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              loading={run.isPending}
              onClick={() => run.mutate()}
            >
              Acknowledge
            </Button>
          </>
        }
      >
        <ErrorBox error={run.error} className="mb-3" />
        <ul className="mb-3 space-y-1.5 text-[12.5px]">
          {pending.map((c) => (
            <li key={`${c.unit}-${c.at}`}>
              <span className="mono">{c.unit}</span> at {fmtTime(c.at)}
              {c.signal ? `, ${c.signal}` : ""}:{" "}
              <span className="text-fg-muted">{crashCause(c)}</span>
            </li>
          ))}
        </ul>
        <Field
          label="Note (optional)"
          hint={`Why the crashes need no more attention; at most ${ackNoteMax} characters.`}
        >
          <Textarea
            rows={3}
            maxLength={ackNoteMax}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="e.g. test crash: kill -SEGV during the crash-warning check"
          />
        </Field>
      </Dialog>
    </div>
  );
}
