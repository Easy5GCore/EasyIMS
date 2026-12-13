// runLayout lays a flow graph out with ELK (lib/flowlayout/elk.ts). ELK runs
// in the web worker elkjs ships, so the page never blocks; where workers
// aren't available, or the worker fails, it runs inline instead. Either way
// ELK loads only when the flow view first lays something out.
import type { LayoutInput, LayoutResult } from "@/lib/flowlayout/geometry";
import { layoutWithElk, type ElkLike } from "@/lib/flowlayout/elk";
import type { ElkNode } from "elkjs/lib/elk-api";

/** WorkerElk: elk-api's ELK on its worker, failing its layouts if the worker dies (elk-api would wait forever). */
class WorkerElk implements ElkLike {
  broken?: Error;
  private waiting = new Set<(e: Error) => void>();
  private elk: ElkLike;

  constructor(ELK: new (o: { workerFactory: () => Worker }) => ElkLike, url: string) {
    this.elk = new ELK({
      workerFactory: () => {
        const w = new Worker(url, { name: "flow-layout" });
        w.addEventListener("error", (ev) => {
          ev.preventDefault();
          this.broken = new Error(ev.message || "layout worker failed");
          for (const fail of this.waiting) fail(this.broken);
          this.waiting.clear();
        });
        return w;
      },
    });
  }

  layout(graph: ElkNode): Promise<ElkNode> {
    if (this.broken) return Promise.reject(this.broken);
    return new Promise<ElkNode>((ok, fail) => {
      this.waiting.add(fail);
      this.elk.layout(graph).then(
        (r) => {
          this.waiting.delete(fail);
          ok(r);
        },
        (e) => {
          this.waiting.delete(fail);
          fail(e);
        },
      );
    });
  }
}

let onWorker: Promise<WorkerElk> | undefined;
let inline: Promise<ElkLike> | undefined;

const workerElk = (): Promise<WorkerElk> =>
  (onWorker ??= Promise.all([import("elkjs/lib/elk-api.js"), import("elkjs/lib/elk-worker.min.js?url")]).then(
    ([api, worker]) => new WorkerElk(api.default as unknown as ConstructorParameters<typeof WorkerElk>[0], worker.default),
  ));

const inlineElk = () => (inline ??= import("elkjs/lib/elk.bundled.js").then((m) => new m.default() as unknown as ElkLike));

/**
 * prepareLayout starts the worker and warms ELK up with a two-node graph,
 * while the page is still measuring its nodes for the first real layout.
 */
export function prepareLayout() {
  if (typeof Worker === "undefined") return;
  void workerElk()
    .then((elk) => layoutWithElk(elk, { dir: "LR", boxes: [{ id: "a", width: 40, height: 20 }, { id: "b", width: 40, height: 20 }], links: [{ id: "e", source: "a", target: "b", label: "x" }] }))
    .catch(() => undefined);
}

export async function runLayout(input: LayoutInput): Promise<LayoutResult> {
  if (typeof Worker !== "undefined") {
    const elk = await workerElk().catch(() => undefined);
    if (elk && !elk.broken) {
      try {
        return await layoutWithElk(elk, input);
      } catch (e) {
        if (!elk.broken) throw e; // ELK's own error: inline would fail the same way
      }
    }
  }
  return layoutWithElk(await inlineElk(), input);
}
