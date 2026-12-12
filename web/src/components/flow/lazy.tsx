// Entry points for the routing-flow view that stay out of its lazy chunk:
// the lazy component itself and the cheap checks the component page uses.
import { lazy } from "react";

export const FlowView = lazy(() => import("./FlowView"));

const CSCF = new Set(["pcscf", "icscf", "scscf", "tas"]);

/** isCscf: components whose Kamailio scripts the flow view can draw. */
export function isCscf(component: string) {
  return CSCF.has(component);
}

const routeRe = /^\s*(request_route|route|failure_route|onreply_route|reply_route|branch_route|event_route|onsend_route)\s*(\[|\{)/m;

/** hasRoutes: the text defines at least one route block. */
export function hasRoutes(text: string | undefined) {
  return !!text && routeRe.test(text);
}

type FileLike = { rel: string; language?: string; settings?: unknown[]; live?: string; draft?: string };

/** flowCapable: a Kamailio script file of a CSCF. */
export function flowCapable(component: string, f: FileLike | undefined) {
  return !!f && isCscf(component) && /\.cfg$/.test(f.rel);
}

/** preferFlow: routing-only files (route blocks, no settings) open in Flow by default. */
export function preferFlow(component: string, f: FileLike | undefined) {
  return flowCapable(component, f) && !f!.settings?.length && hasRoutes(f!.draft ?? f!.live);
}
