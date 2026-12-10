import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Pause, Play, ScrollText, Trash2 } from "lucide-react";
import { api, unwrap, type JournalEntry } from "@/lib/api";
import { socket } from "@/lib/ws";
import { cn } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Card,
  Empty,
  ErrorBox,
  Input,
  PageHeader,
  Select,
  Spinner,
} from "@/components/ui";
import { useServices } from "./services";

const MAX = 5000;

function prioClass(p: number) {
  if (p <= 3) return "text-err";
  if (p === 4) return "text-warn";
  if (p >= 7) return "text-fg-subtle";
  return "text-fg";
}

export function LogsPage() {
  const search = useSearch({ strict: false }) as { unit?: string };
  const navigate = useNavigate();
  const services = useServices();
  const units = useMemo(
    () =>
      (services.data ?? [])
        .filter((s) => s.load_state !== "not-found")
        .map((s) => s.name),
    [services.data],
  );
  const unit = search.unit ?? units[0] ?? "";
  const [filter, setFilter] = useState("");
  const [follow, setFollow] = useState(true);
  const [live, setLive] = useState<JournalEntry[]>([]);
  const scroller = useRef<HTMLDivElement>(null);
  const atBottom = useRef(true);

  const history = useQuery({
    queryKey: ["logs", unit],
    queryFn: () =>
      unwrap(
        api.GET("/services/{unit}/logs", {
          params: { path: { unit }, query: { lines: 500 } },
        }),
      ),
    enabled: !!unit,
    staleTime: Infinity,
  });

  useEffect(() => {
    setLive([]);
    if (!unit || !follow) return;
    return socket.subscribe(`logs:${unit}`, (e) => {
      if (e.type !== "log") return;
      setLive((l) => {
        const next = [...l, e.data as JournalEntry];
        return next.length > MAX ? next.slice(next.length - MAX) : next;
      });
    });
  }, [unit, follow]);

  const lines = useMemo(() => {
    const all = [...(history.data ?? []), ...live];
    const seen = new Set<string>();
    const dedup = all.filter((e) => {
      if (!e.cursor) return true;
      if (seen.has(e.cursor)) return false;
      seen.add(e.cursor);
      return true;
    });
    const f = filter.toLowerCase();
    return f ? dedup.filter((e) => e.message.toLowerCase().includes(f)) : dedup;
  }, [history.data, live, filter]);

  useEffect(() => {
    const el = scroller.current;
    if (el && atBottom.current) el.scrollTop = el.scrollHeight;
  }, [lines]);

  return (
    <Page wide className="flex h-full flex-col">
      <PageHeader
        icon={<ScrollText className="size-4.5" />}
        title="Logs"
        description="Service journals, with subscriber secrets and digest material redacted."
      />
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <Select
          value={unit}
          onChange={(e) =>
            navigate({ to: "/logs", search: { unit: e.target.value } })
          }
          className="w-72"
        >
          {units.map((u) => (
            <option key={u} value={u}>
              {u}
            </option>
          ))}
        </Select>
        <Input
          placeholder="Filter lines…"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          className="w-72"
        />
        <Button
          variant={follow ? "secondary" : "outline"}
          size="md"
          onClick={() => setFollow(!follow)}
        >
          {follow ? (
            <Pause className="size-3.5" />
          ) : (
            <Play className="size-3.5" />
          )}
          {follow ? "Pause" : "Follow"}
        </Button>
        <Button variant="ghost" onClick={() => setLive([])}>
          <Trash2 className="size-3.5" /> Clear live
        </Button>
        <div className="ml-auto flex items-center gap-2 text-[12px] text-fg-subtle">
          {follow && <Badge tone="ok">following</Badge>}
          {lines.length} lines
        </div>
      </div>
      <ErrorBox error={history.error} className="mb-3" />
      <Card className="min-h-0 flex-1 overflow-hidden">
        {history.isLoading ? (
          <div className="grid h-full place-items-center">
            <Spinner />
          </div>
        ) : lines.length === 0 ? (
          <Empty
            icon={<ScrollText className="size-6" />}
            title="No log lines"
          />
        ) : (
          <div
            ref={scroller}
            onScroll={(e) => {
              const el = e.currentTarget;
              atBottom.current =
                el.scrollHeight - el.scrollTop - el.clientHeight < 40;
            }}
            className="mono h-full overflow-auto bg-bg px-3 py-2 text-[12px] leading-[19px]"
          >
            {lines.map((e, i) => (
              <div
                key={e.cursor ?? i}
                className="flex gap-3 whitespace-pre-wrap break-all hover:bg-surface-2/50"
              >
                <span className="shrink-0 text-fg-subtle">
                  {new Date(e.ts).toLocaleTimeString(undefined, {
                    hour12: false,
                  })}
                </span>
                <span className={cn("min-w-0", prioClass(e.priority))}>
                  {e.message}
                </span>
              </div>
            ))}
          </div>
        )}
      </Card>
    </Page>
  );
}
