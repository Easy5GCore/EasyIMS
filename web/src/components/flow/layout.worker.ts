// Runs the flow layout off the main thread (see layout.ts).
import { layoutGraph, type LayoutInput } from "./layout";

const post = (m: unknown) => (self as unknown as { postMessage(m: unknown): void }).postMessage(m);

self.onmessage = (e: MessageEvent<{ id: number; input: LayoutInput }>) => {
  const { id, input } = e.data;
  try {
    post({ id, result: layoutGraph(input) });
  } catch (err) {
    post({ id, error: String(err) });
  }
};
