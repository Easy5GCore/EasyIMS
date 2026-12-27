// System > Diagnostics: this node's diagnostic tools (the shared panel) on its own API.
import { useMemo } from "react";
import { ApiError, appHeaders } from "@/lib/api";
import { withBase } from "@/lib/env";
import { useCan } from "@/lib/auth";
import { DiagnosticsPanel, type DiagClient } from "@/components/system/DiagnosticsPanel";

/** nodeClient sends the panel's calls to this node's own API (the session cookie and CSRF token). */
export function nodeClient(): DiagClient {
  return {
    scope: "node",
    href: (path) => withBase("/api/v1" + path),
    call: async (method, path, body) => {
      const headers = new Headers({ Accept: "application/json" });
      if (body !== undefined) headers.set("Content-Type", "application/json");
      appHeaders(method, headers);
      const r = await fetch(withBase("/api/v1" + path), {
        method,
        headers,
        credentials: "same-origin",
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      const text = await r.text();
      const data = text ? (JSON.parse(text) as unknown) : undefined;
      if (!r.ok) {
        const e = (data ?? {}) as { detail?: string; title?: string; errors?: { message?: string; location?: string }[] };
        let msg = e.detail || e.title || r.statusText || `HTTP ${r.status}`;
        if (e.errors?.length) msg += ": " + e.errors.map((x) => [x.location, x.message].filter(Boolean).join(" ")).join("; ");
        throw new ApiError(r.status, msg);
      }
      return data;
    },
  };
}

export function DiagnosticsTab() {
  const can = useCan();
  const client = useMemo(nodeClient, []);
  return <DiagnosticsPanel client={client} canRun={can("diag.run")} />;
}
