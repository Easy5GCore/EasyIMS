// Hand-written examples for the operations people use most, keyed by
// operationId. They take precedence over the examples generated from the
// schemas. Addresses are documentation ranges (RFC 5737), the PLMN is the
// test network 001/01, and no value here is a real secret.
import { exampleForParameter, exampleFromSchema } from "./generate.ts";
import { parameters, requestBody, responseList } from "./spec.ts";
import type { OpInfo, Spec } from "./types.ts";

export interface CuratedExample {
  /** A sentence or two shown above the examples. */
  note?: string;
  pathParams?: Record<string, string | number>;
  query?: Record<string, string>;
  /** The full request body. */
  request?: unknown;
  /** Merged over the generated request body (for large bodies). */
  requestPatch?: unknown;
  response?: { status: number; body?: unknown };
  /** Merged over the generated response body. */
  responsePatch?: unknown;
  /** Other responses worth showing (an MFA step, an error...). */
  more?: { title: string; status: number; body: unknown }[];
}

const HEX_K = "000102030405060708090a0b0c0d0e0f";
const HEX_OPC = "0f0e0d0c0b0a09080706050403020100";
const PLMN = "mnc001.mcc001.3gppnetwork.org";
const ME = {
  id: 1,
  username: "operator",
  display_name: "Network Operator",
  roles: ["admin"],
  permissions: ["config.read", "config.write", "jobs.read", "services.read", "subscribers.read", "subscribers.write"],
  via: "session",
  mfa_setup_required: false,
  csrf_token: "Zm9yLWRvY3Mtb25seQ",
};
const SUBSCRIBER = {
  imsi: "001010000000001",
  msisdn: "12025550101",
  extra_msisdns: [],
  iccid: "8900101000000000013",
  amf: "8000",
  enabled: true,
  ifc_path: "default_ifc.xml",
  registered: true,
  pcscf: `sip:pcscf.ims.${PLMN}:5060`,
  pcscf_at: "2026-01-15T09:30:00Z",
  scscf: `sip:scscf.ims.${PLMN}:6060`,
  scscf_at: "2026-01-15T09:30:01Z",
};
const SITE = {
  mcc: "001",
  mnc: "01",
  domain: `ims.${PLMN}`,
  epc_realm: `epc.${PLMN}`,
  pcscf: { ip: "192.0.2.10", port: 5060, ipsec: true },
  icscf: { ip: "192.0.2.10", port: 4060 },
  scscf: { ip: "192.0.2.10", port: 6060, auth_algorithm: "HSS-Selected" },
  hss: { ip: "192.0.2.10", diameter_port: 3875 },
  media: { ip: "192.0.2.10", port_min: 20000, port_max: 30000 },
  rx: { enabled: true, peer_fqdn: `pcrf.epc.${PLMN}`, peer_ip: "192.0.2.20", port: 3868 },
  n5: { enabled: false, scp_ip: "192.0.2.20", scp_port: 7777 },
  dns: { mode: "bind", serve_ips: ["192.0.2.10"], ttl: 300 },
};
const JOB = {
  id: 42,
  kind: "ims.deploy",
  title: "Deploy the IMS site",
  status: "succeeded",
  progress: 100,
  created_at: "2026-01-15T09:30:00Z",
  started_at: "2026-01-15T09:30:01Z",
  finished_at: "2026-01-15T09:31:12Z",
  created_by: 1,
  created_by_name: "operator",
  summary: "IMS site deployed: 9 files written, 4 services restarted",
  steps: [
    { seq: 1, name: "Check prerequisites", status: "succeeded", started_at: "2026-01-15T09:30:01Z", finished_at: "2026-01-15T09:30:03Z" },
    { seq: 2, name: "Write configuration", status: "succeeded", started_at: "2026-01-15T09:30:03Z", finished_at: "2026-01-15T09:30:20Z" },
    { seq: 3, name: "Restart services", status: "succeeded", started_at: "2026-01-15T09:30:20Z", finished_at: "2026-01-15T09:31:12Z" },
  ],
};

export const CURATED: Record<string, CuratedExample> = {
  login: {
    note:
      "Signs in a browser session: the response sets the easyims_session cookie (HttpOnly, SameSite=Strict) and returns the CSRF token for writes. Scripts should use an API token instead.",
    request: { username: "operator", password: "example-password" },
    response: { status: 200, body: { status: "signed_in", me: ME } },
    more: [
      {
        title: "Two-factor sign-in required",
        status: 200,
        body: {
          status: "mfa_required",
          mfa: {
            ticket: "mfa-ticket-example",
            methods: ["totp", "passkey"],
            passkey_hosts: ["ims.example.net"],
            expires_at: "2026-01-15T09:35:00Z",
          },
        },
      },
      { title: "Wrong password", status: 401, body: { title: "Unauthorized", status: 401, detail: "invalid username or password" } },
    ],
  },
  getMe: {
    note: "Who you are, your permissions, and (for a session) the CSRF token to send as X-CSRF-Token on writes.",
    response: { status: 200, body: ME },
  },
  createToken: {
    note:
      "Only from a signed-in browser session. The token is returned once; store it safely. Omit permissions to give the token all of yours; you can't grant permissions you don't hold.",
    request: { name: "monitoring", permissions: ["services.read", "subscribers.read"], expires_at: "2027-01-01T00:00:00Z" },
    response: { status: 201, body: { id: 7, prefix: "0a1b2c3d", token: "eims_0a1b2c3d_EXAMPLE-not-a-real-token-000000000000" } },
  },
  listSubscribers: {
    note: "Pages with limit and offset; q matches part of an IMSI, MSISDN or ICCID. total counts every match.",
    query: { q: "00101", limit: "50", offset: "0" },
    response: { status: 200, body: { items: [SUBSCRIBER], total: 1 } },
  },
  getCoreLink: {
    note:
      "The link to an EasyOpen5GS core. Never carries the link token. can_copy_keys is false when the pairing link was made without \"Let EasyIMS copy SIM keys\": the preview works, an import does not, and the scope can only be added by pairing again with a new link.",
    response: {
      status: 200,
      body: {
        linked: true,
        core_url: "https://core.example.net:8443",
        core_version: "1.0.0",
        link_id: "lnk_01JFX3M7Q2",
        scopes: ["link.peer", "subscribers.read", "subscribers.keys", "subscribers.ims_access"],
        can_read_subscribers: true,
        can_copy_keys: true,
        can_give_ims_access: true,
        paired_at: "2026-01-15T09:30:00Z",
        paired_by: "operator",
        last_contact: "2026-01-15T09:41:00Z",
        import_running: false,
      },
    },
  },
  pairCoreLink: {
    note:
      "Paste the eo5glink:// text made on EasyOpen5GS (IMS, Pair with EasyIMS). It works once. EasyIMS checks the core's CA against the pin in the link before sending the code. No IMS settings are sent.",
    request: { pairing_link: "eo5glink://core.example.net:8443?v=1&code=K7QF-9MZD-2WXC-HT4N-PV8R-6JLA&pin=sha256:3q2-7wQ9uYdM0kW1Z1o1n7b6q6m1e9cX0kq2b3b4d5c&exp=2026-01-15T09:45:00Z" },
  },
  previewCoreImport: {
    note:
      "Reads the core's subscriber list only: no SIM keys are fetched. new = would be created; existing = skipped by an import, replaced by a force overwrite; not_eligible = not an IMS subscriber (no_msisdn, no_keys, bad_imsi, bad_msisdn); conflict = a phone number belongs to another subscriber.",
    response: {
      status: 200,
      body: {
        link_id: "lnk_01JFX3M7Q2",
        ims_dnn: "ims",
        keys_scope: true,
        counts: { core: 14, new: 3, existing: 8, not_eligible: 3, no_msisdn: 3, conflict: 0, needs_ims_access: 1, changed_on_core: 2, only_in_easyims: 0 },
        entries: [
          { imsi: "001010000000001", msisdns: ["12025550101"], status: "existing", needs_ims_access: false, changed_on_core: false, key_type: "opc" },
          { imsi: "001010000000002", msisdns: [], status: "not_eligible", reason: "no_msisdn", needs_ims_access: false, changed_on_core: false, key_type: "opc" },
        ],
        at: "2026-01-15T09:30:00Z",
      },
    },
  },
  startCoreImport: {
    note:
      "Starts the import as a job (progress and the summary are on the job: created, overwritten, skipped, failed). Without imsis it creates every new subscriber and skips the ones already there. overwrite=true is the force overwrite: it needs the imsis it replaces. SIM keys go from the core to the HSS, 100 at a time, and appear in no log, result or audit entry. 409 when the link may not copy keys, or an import is running.",
    request: { overwrite: false, ims_access: true },
    response: { status: 202, body: { job_id: 42 } },
    more: [
      {
        title: "The link may not copy SIM keys",
        status: 409,
        body: { title: "Conflict", status: 409, detail: "the link may not copy SIM keys: on EasyOpen5GS make a new pairing link with \"Let EasyIMS copy SIM keys\" ticked, unlink here and pair again" },
      },
    ],
  },
  unlinkCoreLink: {
    note: "Tells the core (detach), then forgets the link token and the import history. Subscribers already imported stay.",
    response: { status: 200, body: {} },
  },
  createSubscriber: {
    note:
      "K and OPc (or OP) are written to the HSS only and are never returned. Give OPc when you know it, otherwise OP.",
    request: {
      imsi: "001010000000001",
      msisdn: "12025550101",
      ki: HEX_K,
      opc: HEX_OPC,
      amf: "8000",
      sqn: 1,
      enabled: true,
    },
    response: { status: 201, body: { ...SUBSCRIBER, registered: false, pcscf: undefined, pcscf_at: undefined, scscf: undefined, scscf_at: undefined } },
    more: [
      {
        title: "Invalid IMSI",
        status: 422,
        body: {
          title: "Unprocessable Entity",
          status: 422,
          detail: "validation failed",
          errors: [{ message: "expected string to match pattern ^[0-9]{15}$", location: "body.imsi", value: "00101" }],
        },
      },
    ],
  },
  getSubscriber: { pathParams: { imsi: "001010000000001" } },
  deleteSubscriber: { pathParams: { imsi: "001010000000001" }, response: { status: 204 } },
  getPSTNStatus: {
    note: "Live state of the Asterisk PSTN gateway and each carrier.",
    response: {
      status: 200,
      body: {
        enabled: true,
        running: true,
        version: "22.1.0",
        uptime_seconds: 86400,
        calls: 1,
        channels: 2,
        carriers: [
          {
            id: "trunk1",
            name: "Example SIP trunk",
            enabled: true,
            state: "ok",
            auth: "registration",
            registration: "Registered",
            reachable: "Reachable",
            rtt_ms: 24,
            channels: 2,
            detail: "Registered to 203.0.113.50:5060",
          },
        ],
      },
    },
  },
  testPSTNNumber: {
    note: "Dry run: how a dialled number would be routed. Nothing is called.",
    request: { number: "2025550123" },
    response: {
      status: 200,
      body: {
        input: "2025550123",
        normalised: "+12025550123",
        result: "route",
        route: "us-national",
        carriers: ["trunk1 → +12025550123"],
        detail: "Route us-national matches; carriers are tried in order",
      },
    },
    more: [
      {
        title: "Emergency number",
        status: 200,
        body: {
          input: "999",
          normalised: "999",
          result: "emergency",
          carriers: [],
          detail: "Emergency number: the S-CSCF answers 380 Alternative Service; it is never routed",
        },
      },
    ],
  },
  getIMSSite: { note: "The saved site, the effective values after defaults, and what the host offers (addresses, prerequisites)." },
  previewIMSSite: {
    note: "Validates a site and renders every configuration file with a diff against what's on disk. Changes nothing.",
    requestPatch: SITE,
  },
  saveIMSSite: { note: "Saves the site without deploying it.", requestPatch: SITE },
  deployIMS: {
    note:
      "Saves the site and starts a deploy job. Follow it with GET /jobs/{id} or the job:{id} WebSocket topic.",
    requestPatch: SITE,
    response: { status: 202, body: { job_id: 42 } },
  },
  deployPSTN: {
    note: "Starts a job that writes the Asterisk configuration and reloads the gateway.",
    response: { status: 202, body: { job_id: 43 } },
  },
  listJobs: { query: { limit: "20" }, response: { status: 200, body: [JOB] } },
  getJob: {
    note: "status is pending, running, succeeded, failed, rolled_back or partial; poll until it is no longer pending or running.",
    pathParams: { id: 42 },
    response: { status: 200, body: JOB },
  },
  getJobEvents: {
    note: "The job's event log, in pages: pass the last event ID you have as after; more says whether to fetch again.",
    pathParams: { id: 42 },
    query: { after: "0", limit: "1000" },
    response: {
      status: 200,
      body: {
        events: [
          { id: 1, seq: 1, ts: "2026-01-15T09:30:01Z", kind: "step", level: "info", message: "Check prerequisites" },
          {
            id: 2,
            seq: 2,
            ts: "2026-01-15T09:30:05Z",
            kind: "file",
            level: "info",
            message: "Wrote /etc/kamailio_pcscf/kamailio_pcscf.cfg",
            path: "/etc/kamailio_pcscf/kamailio_pcscf.cfg",
            action: "modified",
          },
          { id: 3, seq: 3, ts: "2026-01-15T09:30:21Z", kind: "service", level: "info", message: "Restarted kamailio-pcscf.service", unit: "kamailio-pcscf.service", action: "restart" },
        ],
        last: 3,
        more: false,
      },
    },
  },
  startTrace: {
    note:
      "Starts a SIP trace session. siptrace mirrors every SIP message the CSCFs handle; capture also records packets (and Diameter) on the chosen interfaces. duration_min 0 runs until stopped.",
    request: { sources: ["siptrace"], roles: ["pcscf", "icscf", "scscf"], scope: "user", value: "001010000000001", duration_min: 10 },
  },
  getConfigFile: {
    note: "A managed file: the live text, any draft, the settings parsed from it, and its revisions.",
    pathParams: { component: "pcscf" },
    query: { path: "/etc/kamailio_pcscf/kamailio_pcscf.cfg" },
  },
};

/** deepMerge overlays patch on base (objects merge, everything else replaces). */
export function deepMerge(base: unknown, patch: unknown): unknown {
  if (patch === undefined) return base;
  if (!isObject(base) || !isObject(patch)) return patch;
  const out: Record<string, unknown> = { ...base };
  for (const [k, v] of Object.entries(patch)) out[k] = deepMerge(base[k], v);
  return out;
}

function isObject(v: unknown): v is Record<string, unknown> {
  return !!v && typeof v === "object" && !Array.isArray(v);
}

/** dropUndefined removes keys whose value is undefined (for display). */
export function dropUndefined(v: unknown): unknown {
  return JSON.parse(JSON.stringify(v ?? null));
}

export interface OperationExamples {
  note?: string;
  pathParams: Record<string, string>;
  query: [string, string][];
  /** undefined when the operation takes no body. */
  request?: unknown;
  /** Curated, or generated from the first 2xx response's schema. */
  response?: { status: string; body?: unknown };
  more: { title: string; status: number; body: unknown }[];
  curated: boolean;
}

/**
 * operationExamples combines the curated example (if any) with examples
 * generated from the operation's schemas.
 */
export function operationExamples(spec: Spec, o: OpInfo): OperationExamples {
  const c = CURATED[o.id];
  const pathParams: Record<string, string> = {};
  const query: [string, string][] = [];
  for (const p of parameters(o.op)) {
    if (p.in === "path") {
      pathParams[p.name] = String(c?.pathParams?.[p.name] ?? exampleForParameter(spec, p));
    } else if (p.in === "query") {
      const v = c?.query?.[p.name];
      if (v !== undefined) query.push([p.name, v]);
      else if (p.required) query.push([p.name, String(exampleForParameter(spec, p))]);
    }
  }
  let request: unknown;
  const rb = requestBody(o.op);
  if (rb) {
    if (c?.request !== undefined) request = c.request;
    else {
      const ex = rb.media.example ?? Object.values(rb.media.examples ?? {})[0]?.value;
      const gen = ex !== undefined ? ex : exampleFromSchema(spec, rb.schema, { mode: "request" });
      request = deepMerge(gen, c?.requestPatch);
    }
  }
  let response: OperationExamples["response"];
  if (c?.response) {
    response = { status: String(c.response.status), body: c.response.body === undefined ? undefined : dropUndefined(c.response.body) };
  } else {
    const ok = responseList(o.op).find((r) => /^2/.test(r.status));
    if (ok) {
      const ex = ok.media?.example ?? Object.values(ok.media?.examples ?? {})[0]?.value;
      const body = ok.schema ? (ex !== undefined ? ex : exampleFromSchema(spec, ok.schema, { mode: "response" })) : undefined;
      response = { status: ok.status, body: deepMerge(body, c?.responsePatch) };
    }
  }
  return { note: c?.note, pathParams, query, request, response, more: c?.more ?? [], curated: !!c };
}
