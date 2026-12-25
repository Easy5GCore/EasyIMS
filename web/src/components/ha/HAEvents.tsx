import { useMemo, useState } from "react";
import { fmtTime } from "@/lib/utils";
import { ACTION_TEXT, alertHelp, eventTone, filterEvents, type EventFilter } from "@/lib/hapage";
import { Badge, Callout, Card, CardHeader, Empty, ErrorBox, Input, Segmented, Select, Spinner, Table, Td, Th } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { useHAEvents, type HAEvent } from "@/components/ha/shared";

const KIND_WORD: Record<string, string> = { role: "Role", alert: "Alert", alert_cleared: "Cleared", action: "Action" };

/** EventText is what happened: the title, the detail, an alert's meaning, an action's details. */
function EventText({ e }: { e: HAEvent }) {
  return (
    <>
      <div className="break-words">
        {e.kind === "action" ? ACTION_TEXT[e.title] ?? e.title : e.title}
        {e.kind === "action" && e.result && e.result !== "success" && (
          <>
            {" "}
            <Badge tone="err">{e.result}</Badge>
          </>
        )}
      </div>
      {e.detail && <div className="text-[12px] break-words text-fg-muted">{e.detail}</div>}
      {e.kind === "alert" && e.key && alertHelp(e.key) && <div className="text-[12px] text-fg-subtle">{alertHelp(e.key)}</div>}
      {e.kind === "action" && !!e.data && Object.keys(e.data as object).length > 0 && (
        <div className="mono text-[11px] break-all text-fg-subtle">{JSON.stringify(e.data)}</div>
      )}
    </>
  );
}

/**
 * HAEvents is the History tab: this node's role changes with their reasons
 * and the controller's alerts raised and cleared (from its journal), and the
 * HA actions of the audit log, newest first, with filters.
 */
export function HAEvents() {
  const [kind, setKind] = useState<EventFilter>("all");
  const [text, setText] = useState("");
  const [days, setDays] = useState(14);
  const q = useHAEvents("all", days);
  const rows = useMemo(() => filterEvents(q.data?.events ?? [], kind, text), [q.data, kind, text]);
  return (
    <SystemTabStack>
      <Card>
        <CardHeader
          title="Events"
          description="Role changes and alerts as this node's controller logged them, and every HA action from the audit log (who, when, the result)."
          actions={
            <Select value={String(days)} onChange={(e) => setDays(Number(e.target.value))} aria-label="How far back">
              <option value="1">Last day</option>
              <option value="7">Last 7 days</option>
              <option value="14">Last 14 days</option>
              <option value="30">Last 30 days</option>
              <option value="90">Last 90 days</option>
            </Select>
          }
        />
        <div className="flex flex-col gap-2 border-b border-line px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
          <Segmented
            value={kind}
            onChange={setKind}
            options={[
              { value: "all", label: "All" },
              { value: "role", label: "Role changes" },
              { value: "alert", label: "Alerts" },
              { value: "action", label: "Actions" },
            ]}
          />
          <Input className="sm:max-w-64" placeholder="Filter: text, alert key, user" value={text} onChange={(e) => setText(e.target.value)} />
        </div>
        {q.data && !q.data.journal && (
          <div className="px-4 pt-3">
            <Callout tone="warn">{q.data.detail || "The controller's journal could not be read: only the audit log's actions are listed."}</Callout>
          </div>
        )}
        {q.isLoading ? (
          <div className="p-4">
            <Spinner />
          </div>
        ) : q.error ? (
          <div className="p-4">
            <ErrorBox error={q.error} />
          </div>
        ) : rows.length === 0 ? (
          <Empty title="No event">Nothing in this period with these filters.</Empty>
        ) : (
          <>
            {/* Narrow screens: one block per event, nothing cut off. */}
            <ul className="divide-y divide-line sm:hidden">
              {rows.map((e, i) => (
                <li key={`${e.at}-${i}`} className="space-y-1 px-4 py-2.5 text-[13px]">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge tone={eventTone(e)}>{KIND_WORD[e.kind] ?? e.kind}</Badge>
                    <span className="text-[12px] text-fg-muted">{fmtTime(e.at)}</span>
                    <span className="text-[12px] text-fg-muted">· {e.actor || (e.kind === "action" ? "—" : "controller")}</span>
                  </div>
                  <EventText e={e} />
                </li>
              ))}
            </ul>
            <div className="hidden sm:block">
          <div className="overflow-x-auto">
            <Table>
              <thead>
                <tr>
                  <Th>When</Th>
                  <Th>Kind</Th>
                  <Th>What</Th>
                  <Th>By</Th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e, i) => (
                  <tr key={`${e.at}-${i}`}>
                    <Td className="whitespace-nowrap">{fmtTime(e.at)}</Td>
                    <Td>
                      <Badge tone={eventTone(e)}>{KIND_WORD[e.kind] ?? e.kind}</Badge>
                    </Td>
                    <Td className="min-w-64">
                      <EventText e={e} />
                    </Td>
                    <Td className="whitespace-nowrap">{e.actor || (e.kind === "action" ? "—" : "controller")}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
            </div>
          </>
        )}
      </Card>
    </SystemTabStack>
  );
}
