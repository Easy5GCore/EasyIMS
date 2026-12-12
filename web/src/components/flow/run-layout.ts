// runLayout lays a flow graph out in a web worker, or inline where workers
// aren't available (or one fails); either way dagre loads only when needed.
import type { LayoutInput, LayoutResult } from "./geometry";

const inline = (input: LayoutInput) => import("./layout").then((m) => m.layoutGraph(input));

type Reply = { id: number; result?: LayoutResult; error?: string };

let worker: Worker | null | undefined;
let seq = 0;
const waiting = new Map<number, { ok: (r: LayoutResult) => void; fail: (e: Error) => void }>();

function getWorker(): Worker | null {
  if (worker !== undefined) return worker;
  try {
    worker = new Worker(new URL("./layout.worker.ts", import.meta.url), { type: "module" });
    worker.onmessage = (e: MessageEvent<Reply>) => {
      const w = waiting.get(e.data.id);
      if (!w) return;
      waiting.delete(e.data.id);
      if (e.data.result) w.ok(e.data.result);
      else w.fail(new Error(e.data.error ?? "layout failed"));
    };
    worker.onerror = () => {
      worker = null;
      for (const w of waiting.values()) w.fail(new Error("layout worker failed"));
      waiting.clear();
    };
  } catch {
    worker = null;
  }
  return worker;
}

export function runLayout(input: LayoutInput): Promise<LayoutResult> {
  const w = getWorker();
  if (!w) return inline(input);
  return new Promise<LayoutResult>((ok, fail) => {
    const id = ++seq;
    waiting.set(id, { ok, fail });
    w.postMessage({ id, input });
  }).catch(() => inline(input));
}
