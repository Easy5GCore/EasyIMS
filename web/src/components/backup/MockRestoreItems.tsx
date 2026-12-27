import { lazy, Suspense, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import {
  countsLine,
  diffNotices,
  statusLabel,
  statusTone,
  visibleItems,
  type MockItem,
} from "@/lib/mockrestore";
import {
  Badge,
  Callout,
  Dialog,
  Empty,
  ErrorBox,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

// Monaco is loaded only when a diff is opened.
const DiffViewer = lazy(() =>
  import("@/components/monaco/editors").then((m) => ({
    default: m.DiffViewer,
  })),
);

// Mock restore: what restoring this backup would change, item by item, shown
// before anything is restored. Reads only; nothing is written or loaded.
export function MockRestoreItems({ stage }: { stage: string }) {
  const [showAll, setShowAll] = useState(false);
  const [open, setOpen] = useState<MockItem>();
  const list = useQuery({
    queryKey: ["backup-mock-items", stage],
    queryFn: () =>
      unwrap(
        api.GET("/backups/full/inspect/{stage}/items", {
          params: { path: { stage } },
        }),
      ),
    staleTime: Infinity,
    retry: false,
  });
  const items = list.data?.items ?? [];
  const shown = visibleItems(items, showAll);
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="text-[13px] font-medium">Mock Restore</div>
          <div className="text-xs text-fg-muted">
            {list.isPending
              ? "Comparing the backup with this host…"
              : `Items: ${countsLine(items)}. Nothing is restored.`}
          </div>
        </div>
        <Switch
          checked={showAll}
          onCheckedChange={setShowAll}
          label="Show All"
        />
      </div>
      {list.isPending && <Spinner />}
      <ErrorBox error={list.error} />
      {list.data && (
        <div className="max-h-[34vh] overflow-auto rounded-md border border-line">
          {shown.length === 0 ? (
            <Empty title="Nothing in this backup differs from this host" />
          ) : (
            <Table>
              <thead>
                <tr>
                  <Th>Item</Th>
                  <Th>Kind</Th>
                  <Th>Status</Th>
                  <Th>Summary</Th>
                </tr>
              </thead>
              <tbody>
                {shown.map((it) => (
                  <tr
                    key={it.id}
                    className="cursor-pointer hover:bg-surface-2"
                    onClick={() => setOpen(it)}
                  >
                    <Td className="mono text-[12.5px]">{it.name}</Td>
                    <Td className="text-[12.5px]">{it.kind}</Td>
                    <Td>
                      <Badge tone={statusTone(it.status)}>
                        {statusLabel(it.status)}
                      </Badge>
                    </Td>
                    <Td className="text-[12.5px] text-fg-muted">
                      {it.summary}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )}
        </div>
      )}
      {open && (
        <ItemDiff stage={stage} item={open} onClose={() => setOpen(undefined)} />
      )}
    </div>
  );
}

function ItemDiff({
  stage,
  item,
  onClose,
}: {
  stage: string;
  item: MockItem;
  onClose: () => void;
}) {
  const diff = useQuery({
    queryKey: ["backup-mock-item", stage, item.id],
    queryFn: () =>
      unwrap(
        api.GET("/backups/full/inspect/{stage}/items/{id}", {
          params: { path: { stage, id: item.id } },
        }),
      ),
    staleTime: Infinity,
    retry: false,
  });
  const d = diff.data;
  return (
    <Dialog
      open
      full
      onOpenChange={(v) => !v && onClose()}
      title={
        <span className="flex items-center gap-2">
          <span className="mono">{item.name}</span>
          <Badge tone={statusTone(item.status)}>{statusLabel(item.status)}</Badge>
        </span>
      }
      description="Read only. Left: this host now. Right: as the backup would make it."
    >
      <div className="flex h-full min-h-[60vh] flex-col gap-2">
        {diff.isPending && <Spinner />}
        <ErrorBox error={diff.error} />
        {d &&
          diffNotices(d).map((n) => (
            <Callout key={n} tone="info" title="Note">
              {n}
            </Callout>
          ))}
        {d && (
          <>
            <div className="flex justify-between text-xs font-medium text-fg-muted">
              <span>Now</span>
              <span>Backup</span>
            </div>
            <div className="min-h-0 flex-1 overflow-hidden rounded-md border border-line">
              <Suspense fallback={<Spinner />}>
                <DiffViewer
                  original={d.current}
                  modified={d.backup}
                  language={d.language}
                  path={item.id}
                />
              </Suspense>
            </div>
          </>
        )}
      </div>
    </Dialog>
  );
}
