// Hand-off of a network model from another page (the IMS setup wizard's
// addressing card) to the Network page's own draft, review and apply flow.
// The model is never applied from the other page: the Network page picks it
// up, shows it as its draft and opens "Review and apply" (validation,
// apply, confirm-or-rollback), exactly as if it had been edited there.

const KEY = "easyims.network.staged";

interface Store {
  getItem(k: string): string | null;
  setItem(k: string, v: string): void;
  removeItem(k: string): void;
}

const def = (): Store | undefined =>
  typeof sessionStorage === "undefined" ? undefined : sessionStorage;

/** stageNetworkModel remembers a model for the Network page to review. */
export function stageNetworkModel<T>(model: T, store: Store | undefined = def()): void {
  store?.setItem(KEY, JSON.stringify(model));
}

/** takeStagedNetwork returns the staged model once and forgets it. */
export function takeStagedNetwork<T>(store: Store | undefined = def()): T | null {
  const raw = store?.getItem(KEY);
  if (!raw) return null;
  store?.removeItem(KEY);
  try {
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}
