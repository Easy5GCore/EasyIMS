import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Eye, EyeOff, KeyRound, ShieldAlert } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import { generateKey, isEBGP, presetLabel } from "@/lib/routing";
import { Badge, Button, Callout, Field, Input, Select, Spinner, Switch, Textarea } from "@/components/ui";

// The wizard's step components, reused by the tab's edit dialogs (plan
// §9.4): each edits one part of the routing settings in place.

export type Routing = Schemas["NetworkRouting"];
export type OSPFLink = Schemas["NetworkOSPFLink"];
export type Neighbor = Schemas["NetworkNeighbor"];
export type Advertised = Schemas["NetworkAdvertised"];
export type ImportPolicy = Schemas["NetworkImportPolicy"];
export type Model = Schemas["NetworkModel"];
type Suggestion = Schemas["NetworkRoutingSuggestion"];

export const newOSPFLink = (network: OSPFLink["network"] = "point-to-point"): OSPFLink => ({
  area: "0.0.0.0",
  network,
  auth: "hmac-sha-256",
  key_id: 1,
  key_set: false,
  cost: 0,
  hello: 0,
  dead: 0,
  bfd: false,
  mtu_ignore: false,
  priority: 0,
});

export const newNeighbor = (address = "", remote = 0): Neighbor => ({
  address,
  remote_asn: remote,
  auth: "none",
  password_set: false,
  bfd: false,
  bfd_strict: false,
  keepalive: 0,
  hold: 0,
  max_prefix: 1000,
  max_prefix_mode: "restart",
  max_prefix_retry: 15,
  multihop: 0,
  shutdown: false,
});

/** NumField is a whole-number input where empty means 0 (the default). */
export function NumField({
  label,
  hint,
  value,
  onChange,
  placeholder,
  min = 0,
  max,
}: {
  label: string;
  hint?: React.ReactNode;
  value: number;
  onChange: (v: number) => void;
  placeholder?: string;
  min?: number;
  max?: number;
}) {
  return (
    <Field label={label} hint={hint}>
      <Input
        inputMode="numeric"
        className="mono"
        value={value ? String(value) : ""}
        placeholder={placeholder}
        onChange={(e) => {
          const v = e.target.value.replace(/\D/g, "");
          let n = v === "" ? 0 : Number(v);
          if (max !== undefined && n > max) n = max;
          onChange(n < min ? min : n);
        }}
      />
    </Field>
  );
}

/** Advanced is a collapsed group of fields. */
export function Advanced({ title = "Advanced", children }: { title?: string; children: React.ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="rounded-md border border-line">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        className="flex w-full items-center gap-1.5 px-3 py-2 text-left text-[13px] font-medium text-fg-muted hover:text-fg"
      >
        {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
        {title}
      </button>
      {open && <div className="grid gap-4 border-t border-line p-3 sm:grid-cols-2">{children}</div>}
    </div>
  );
}

/** SecretInput is a write-only key or password: never shown once stored;
 * typing (or Generate) sets a new one. */
export function SecretInput({
  label,
  stored,
  value,
  onChange,
  hint,
  generate = true,
  required,
}: {
  label: string;
  stored: boolean;
  value: string | undefined;
  onChange: (v: string | undefined) => void;
  hint?: React.ReactNode;
  generate?: boolean;
  required?: boolean;
}) {
  const [show, setShow] = useState(false);
  const missing = required && !stored && !value;
  return (
    <Field
      label={label}
      error={missing ? "Enter one (or generate it), and set the same on the neighbor." : undefined}
      hint={
        hint ??
        (stored
          ? "Stored in the secret store. Leave empty to keep it; type or generate a new one to rotate it."
          : "Kept in the secret store, masked everywhere; set the same on the neighbor.")
      }
    >
      <div className="flex gap-2">
        <div className="relative flex-1">
          <Input
            type={show ? "text" : "password"}
            autoComplete="new-password"
            className="mono pr-8"
            value={value ?? ""}
            placeholder={stored ? "•••••••• (stored)" : ""}
            onChange={(e) => onChange(e.target.value === "" ? undefined : e.target.value)}
          />
          {value && (
            <button
              type="button"
              aria-label={show ? "Hide" : "Show"}
              onClick={() => setShow(!show)}
              className="absolute top-1/2 right-2 -translate-y-1/2 text-fg-subtle hover:text-fg"
            >
              {show ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
            </button>
          )}
        </div>
        {generate && (
          <Button
            type="button"
            variant="outline"
            onClick={() => {
              onChange(generateKey());
              setShow(true);
            }}
          >
            <KeyRound className="size-3.5" /> Generate
          </Button>
        )}
      </div>
      {value && stored && <Badge tone="warn" className="mt-1 self-start">replaces the stored one when applied</Badge>}
    </Field>
  );
}

/** useSuggestion asks the API for a transit interface's defaults. */
export function useSuggestion(iface: string) {
  return useQuery({
    queryKey: ["routing-suggest", iface],
    queryFn: () => unwrap(api.GET("/network/routing/suggest", { params: { query: { interface: iface } } })),
  });
}

/** TransitFields picks a transit interface and shows what it implies. */
export function TransitFields({
  iface,
  onChange,
  taken,
  model,
}: {
  iface: string;
  onChange: (iface: string, s?: Suggestion) => void;
  taken: string[];
  model: Model;
}) {
  const all = useSuggestion("");
  const sg = useSuggestion(iface);
  const s = iface ? sg.data : undefined;
  const candidates = (all.data?.candidates ?? []).filter((c) => c === iface || !taken.includes(c));
  const dhcp = model.interfaces.filter((f) => f.dhcp4).map((f) => f.name);
  return (
    <div className="space-y-4">
      <Field
        label="Transit interface"
        hint="An ethernet, bond or VLAN interface with a static IPv4 address, facing the router. A dedicated VLAN is best; add one on the Interfaces tab first if you need it."
      >
        {all.isLoading ? (
          <Spinner />
        ) : (
          <Select
            value={iface}
            onChange={(e) => {
              const v = e.target.value;
              onChange(v);
            }}
          >
            <option value="">Choose…</option>
            {candidates.map((c) => {
              const f = model.interfaces.find((x) => x.name === c);
              return (
                <option key={c} value={c}>
                  {c} {f?.addresses.length ? `(${f.addresses.join(", ")})` : ""}
                </option>
              );
            })}
          </Select>
        )}
      </Field>
      {dhcp.length > 0 && (
        <p className="text-[12.5px] text-fg-muted">
          Not listed: <span className="mono">{dhcp.join(", ")}</span> (DHCP isn't allowed on a transit: its address must not change).
        </p>
      )}
      {iface && sg.isLoading && <Spinner />}
      {s && (
        <div className="space-y-2">
          <div className="flex flex-wrap gap-2 text-[12.5px]">
            {s.address && (
              <Badge>
                address <span className="mono">{s.address}</span>
              </Badge>
            )}
            {s.neighbor && (
              <Badge tone="info">
                neighbor likely <span className="mono">{s.neighbor}</span>
              </Badge>
            )}
            <Badge>{s.network === "point-to-point" ? "point-to-point link" : "shared segment"}</Badge>
            {s.mtu ? (
              <Badge>
                MTU <span className="mono">{s.mtu}</span>
              </Badge>
            ) : null}
          </div>
          {s.mtu ? <p className="text-[12.5px] text-fg-muted">OSPF needs the same MTU on both ends.</p> : null}
          {s.carries_management && (
            <Callout tone="warn" title="This interface carries your management session">
              {s.carries_management.replace(/\.?$/, ".")} Allowed, but a mistake in the routing settings could cut this page off (the change
              is then reverted at its deadline). A dedicated transit VLAN is recommended. Learned routes can never
              replace the path to the management sources.
            </Callout>
          )}
          {s.address && !/\/(30|31)$/.test(s.address) && (
            <p className="text-[12.5px] text-fg-muted">A /30 or /31 between this host and the router is the usual transit.</p>
          )}
        </div>
      )}
    </div>
  );
}

/** OSPFLinkFields edits OSPF on one transit. */
export function OSPFLinkFields({
  l,
  set,
  iface,
}: {
  l: OSPFLink;
  set: (fn: (l: OSPFLink) => void) => void;
  iface: string;
}) {
  return (
    <div className="space-y-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Area" hint="0.0.0.0 is the backbone; use the area your router has on this link (the lab uses 0.0.0.51)">
          <Input className="mono" value={l.area} onChange={(e) => set((x) => void (x.area = e.target.value.trim()))} />
        </Field>
        <Field
          label="Link type"
          hint={l.network === "point-to-point" ? "One router on the link: no DR election, fastest" : "A shared segment with several routers"}
        >
          <Select
            value={l.network}
            onChange={(e) => set((x) => void (x.network = e.target.value as OSPFLink["network"]))}
          >
            <option value="point-to-point">Point-to-point</option>
            <option value="broadcast">Broadcast</option>
          </Select>
        </Field>
        <Field label="Authentication" hint="HMAC-SHA-256 is recommended; both ends must match">
          <Select
            value={l.auth}
            onChange={(e) =>
              set((x) => {
                x.auth = e.target.value as OSPFLink["auth"];
                if (x.auth === "none") {
                  x.key = undefined;
                  x.key_id = 0;
                } else if (!x.key_id) x.key_id = 1;
              })
            }
          >
            <option value="hmac-sha-256">HMAC-SHA-256 (recommended)</option>
            <option value="hmac-sha-384">HMAC-SHA-384</option>
            <option value="hmac-sha-512">HMAC-SHA-512</option>
            <option value="hmac-sha-1">HMAC-SHA-1</option>
            <option value="md5">MD5 (legacy)</option>
            <option value="none">None</option>
          </Select>
        </Field>
        {l.auth !== "none" && (
          <NumField label="Key ID" hint="The same number on both ends (1–255)" value={l.key_id} min={1} max={255} onChange={(v) => set((x) => void (x.key_id = v))} />
        )}
      </div>
      {l.auth !== "none" && (
        <SecretInput
          label={`Key for ${iface || "this link"}`}
          stored={l.key_set}
          value={l.key}
          required
          onChange={(v) => set((x) => void (x.key = v))}
        />
      )}
      {l.auth === "none" && (
        <Callout tone="warn">Without authentication any host on the link can form an adjacency and inject routes (the guard still protects the management path).</Callout>
      )}
      <Advanced>
        <NumField label="Cost" hint="Empty: derived from the link speed" value={l.cost} max={65535} onChange={(v) => set((x) => void (x.cost = v))} />
        {l.network === "broadcast" ? (
          <NumField
            label="Priority"
            placeholder="0"
            hint="0: never DR or BDR, right for a host. The router needs a priority above 0"
            value={l.priority}
            max={255}
            onChange={(v) => set((x) => void (x.priority = v))}
          />
        ) : (
          <div />
        )}
        <NumField label="Hello interval (s)" placeholder="10" value={l.hello} max={65535} onChange={(v) => set((x) => void (x.hello = v))} />
        <NumField label="Dead interval (s)" placeholder="40" hint="Usually 4 × hello; both ends must match" value={l.dead} max={65535} onChange={(v) => set((x) => void (x.dead = v))} />
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={l.bfd} onCheckedChange={(v) => set((x) => void (x.bfd = v))} label="BFD" /> BFD (sub-second failure detection)
        </label>
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={l.mtu_ignore} onCheckedChange={(v) => set((x) => void (x.mtu_ignore = v))} label="Ignore MTU" /> Ignore an MTU mismatch
        </label>
      </Advanced>
    </div>
  );
}

/** NeighborFields edits one BGP neighbor. */
export function NeighborFields({
  n,
  set,
  localAS,
  interfaces,
}: {
  n: Neighbor;
  set: (fn: (n: Neighbor) => void) => void;
  localAS: number;
  interfaces: string[];
}) {
  const ebgp = n.remote_asn > 0 && localAS > 0 && isEBGP(localAS, n.remote_asn);
  return (
    <div className="space-y-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Neighbor address" hint="The router's address on the transit">
          <Input className="mono" value={n.address} onChange={(e) => set((x) => void (x.address = e.target.value.trim()))} />
        </Field>
        <Field
          label="Remote AS"
          hint={
            n.remote_asn > 0 && localAS > 0 ? (
              <span className="inline-flex items-center gap-1.5">
                <Badge tone={ebgp ? "info" : "warn"}>{ebgp ? "eBGP" : "iBGP"}</Badge>
                {ebgp ? "a different AS" : "the same AS as this host"}
              </span>
            ) : (
              "The router's AS number"
            )
          }
        >
          <Input
            inputMode="numeric"
            className="mono"
            value={n.remote_asn ? String(n.remote_asn) : ""}
            onChange={(e) => set((x) => void (x.remote_asn = Number(e.target.value.replace(/\D/g, "")) || 0))}
          />
        </Field>
        <Field label="Description" hint="Shown in the neighbors table and the metrics">
          <Input value={n.description ?? ""} onChange={(e) => set((x) => void (x.description = e.target.value))} />
        </Field>
        <Field label="Authentication">
          <Select
            value={n.auth}
            onChange={(e) =>
              set((x) => {
                x.auth = e.target.value as Neighbor["auth"];
                if (x.auth === "none") x.password = undefined;
              })
            }
          >
            <option value="none">None</option>
            <option value="md5">TCP MD5 password</option>
          </Select>
        </Field>
      </div>
      {n.auth === "md5" && (
        <SecretInput
          label="Password"
          stored={n.password_set}
          value={n.password}
          required
          onChange={(v) => set((x) => void (x.password = v))}
          hint={n.password_set ? undefined : "Optional protection of the TCP session; set the same on the router."}
        />
      )}
      <Advanced>
        <NumField label="Keepalive (s)" placeholder="60" value={n.keepalive} max={65535} onChange={(v) => set((x) => void (x.keepalive = v))} />
        <NumField label="Hold time (s)" placeholder="180" hint="3 × keepalive; 30/90 is common" value={n.hold} max={65535} onChange={(v) => set((x) => void (x.hold = v))} />
        <NumField
          label="Max prefixes"
          hint="More routes than this from the neighbor"
          value={n.max_prefix}
          min={1}
          onChange={(v) => set((x) => void (x.max_prefix = v))}
        />
        <Field label="When exceeded">
          <Select
            value={n.max_prefix_mode}
            onChange={(e) =>
              set((x) => {
                x.max_prefix_mode = e.target.value as Neighbor["max_prefix_mode"];
                if (x.max_prefix_mode === "restart" && !x.max_prefix_retry) x.max_prefix_retry = 15;
              })
            }
          >
            <option value="restart">Close the session, retry later</option>
            <option value="warning-only">Only log a warning</option>
          </Select>
        </Field>
        {n.max_prefix_mode === "restart" && (
          <NumField label="Retry after (minutes)" value={n.max_prefix_retry} min={1} max={65535} onChange={(v) => set((x) => void (x.max_prefix_retry = v))} />
        )}
        <NumField
          label="eBGP multihop TTL"
          hint="Empty: the neighbor is on a directly connected subnet"
          value={n.multihop}
          max={255}
          onChange={(v) => set((x) => void (x.multihop = v))}
        />
        {n.multihop > 0 && (
          <Field label="Update source" hint="The interface or address the session starts from">
            <Select value={n.update_source ?? ""} onChange={(e) => set((x) => void (x.update_source = e.target.value || undefined))}>
              <option value="">Automatic</option>
              {interfaces.map((i) => (
                <option key={i}>{i}</option>
              ))}
            </Select>
          </Field>
        )}
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={n.bfd} onCheckedChange={(v) => set((x) => void ((x.bfd = v), v || (x.bfd_strict = false)))} label="BFD" /> BFD
        </label>
        {n.bfd && (
          <label className="flex items-center gap-2 text-sm">
            <Switch checked={n.bfd_strict} onCheckedChange={(v) => set((x) => void (x.bfd_strict = v))} label="BFD strict" /> Strict: no
            session until BFD is up
          </label>
        )}
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={n.shutdown} onCheckedChange={(v) => set((x) => void (x.shutdown = v))} label="Shut down" /> Shut the session
          down (keep the settings)
        </label>
      </Advanced>
    </div>
  );
}

const presetText: Record<ImportPolicy["preset"], string> = {
  all: "Every route the neighbors send, except what the guard below rejects; max-prefix bounds how many. The owner's default.",
  "default-and-ue-pools": "A default route and the UE pools configured in EasyIMS.",
  "default-only": "A default route only.",
  "ue-pools": "The UE pools configured in EasyIMS only.",
  none: "Nothing: this host only announces its addresses.",
  custom: "The prefixes you list (each may cover longer prefixes).",
};

/** ImportFields edits what the host learns (plan §9.3 step 4). */
export function ImportFields({
  p,
  set,
  guard,
  pools,
  hasStaticDefault,
  neighbor = false,
}: {
  p: ImportPolicy;
  set: (fn: (p: ImportPolicy) => void) => void;
  guard: string[];
  pools: string[];
  hasStaticDefault: boolean;
  /** A BGP neighbor's own policy: no default preference (that is the host's). */
  neighbor?: boolean;
}) {
  return (
    <div className="space-y-4">
      <div className="space-y-1.5" role="radiogroup" aria-label="What to learn">
        {(Object.keys(presetLabel) as ImportPolicy["preset"][]).map((k) => (
          <label
            key={k}
            className={cn(
              "flex cursor-pointer gap-3 rounded-md border px-3 py-2 text-sm",
              p.preset === k ? "border-accent/40 bg-accent-soft" : "border-line hover:bg-surface-2",
            )}
          >
            <input
              type="radio"
              name={neighbor ? "neighbor-preset" : "preset"}
              className="mt-1"
              checked={p.preset === k}
              onChange={() => set((x) => void (x.preset = k))}
            />
            <span>
              <span className="font-medium">{presetLabel[k]}</span>
              {k === "all" && !neighbor && <Badge tone="accent" className="ml-2">default</Badge>}
              <span className="block text-[12.5px] text-fg-muted">
                {presetText[k]}
                {(k === "default-and-ue-pools" || k === "ue-pools") && (
                  <> UE pools: {pools.length ? <span className="mono">{pools.join(", ")}</span> : "none configured yet (Routes tab)"}.</>
                )}
              </span>
            </span>
          </label>
        ))}
      </div>
      {p.preset === "custom" && (
        <Field label="Accept" hint="One prefix per line, e.g. 0.0.0.0/0 or 10.45.0.0/16 (longer prefixes inside it are accepted too)">
          <Textarea
            rows={4}
            className="mono"
            value={p.accept.join("\n")}
            onChange={(e) => set((x) => void (x.accept = e.target.value.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean)))}
          />
        </Field>
      )}
      <div className="rounded-md border border-line bg-surface-2/60 px-3 py-2.5">
        <p className="flex items-center gap-1.5 text-[13px] font-medium">
          <ShieldAlert className="size-4 text-ok" /> Never accepted (the guard, always on)
        </p>
        {guard.length ? (
          <ul className="mt-1 list-disc pl-5 text-[12.5px] text-fg-muted">
            {guard.map((g) => (
              <li key={g}>{g}</li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 text-[12.5px] text-fg-muted">
            Routes inside or covering the management sources and your own address, this host's subnets and the prefixes it
            announces, and loopback, link-local, multicast and 0.0.0.0/8. The review lists them exactly.
          </p>
        )}
      </div>
      <label className="flex items-start gap-2 text-sm">
        <Switch
          checked={!!p.reject_ue_pools}
          onCheckedChange={(v) => set((x) => void (x.reject_ue_pools = v))}
          label="Never learn the UE pools"
        />
        <span>
          Never learn the UE pools
          <span className="block text-[12.5px] text-fg-muted">
            Rejects any route equal to or inside a UE pool
            {pools.length ? (
              <>
                {" "}
                (<span className="mono">{pools.join(", ")}</span>)
              </>
            ) : (
              " (none configured yet: Routes tab)"
            )}
            , whatever is chosen above. Use it when the packet core also announces the pools: the static routes to them stay in
            use.
            {!neighbor &&
              " Turn it on as well when a BGP neighbor with its own import policy brings the pools in, so OSPF never learns them."}
          </span>
        </span>
      </label>
      {p.reject_ue_pools && (p.preset === "default-and-ue-pools" || p.preset === "ue-pools") && (
        <Callout tone="warn">The chosen preset accepts the UE pools: choose another one or turn this off.</Callout>
      )}
      <Field
        label="Also never accept"
        hint="Optional. One prefix per line, written like the custom list: 192.0.2.0/24 le 32 is the prefix and everything inside it"
      >
        <Textarea
          rows={2}
          className="mono"
          value={(p.reject ?? []).join("\n")}
          onChange={(e) => set((x) => void (x.reject = e.target.value.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean)))}
        />
      </Field>
      {!neighbor && (
        <label className="flex items-start gap-2 text-sm">
          <Switch
            checked={p.prefer_learned_default}
            onCheckedChange={(v) => set((x) => void (x.prefer_learned_default = v))}
            label="Prefer a learned default"
          />
          <span>
            Prefer a learned default over the static gateway
            <span className="block text-[12.5px] text-fg-muted">
              {hasStaticDefault
                ? "Off: the static default gateway stays in use and a learned default is the backup. On: the static one becomes the backup (distance 250)."
                : "There is no static default gateway: a learned default is used as it is."}
            </span>
          </span>
        </label>
      )}
      {p.prefer_learned_default && !neighbor && (
        <Callout tone="warn">
          If this page is reached through the default route and the learned path can't reach you, the change is reverted at
          its deadline.
        </Callout>
      )}
    </div>
  );
}

/** ViaChips picks the protocols a prefix is announced over. */
export function ViaChips({
  via,
  onChange,
  ospf,
  bgp,
}: {
  via: string[];
  onChange: (v: string[]) => void;
  ospf: boolean;
  bgp: boolean;
}) {
  const chip = (v: "ospf" | "bgp", on: boolean, avail: boolean) => (
    <button
      key={v}
      type="button"
      disabled={!avail}
      aria-pressed={on}
      onClick={() => onChange(on ? via.filter((x) => x !== v) : [...via, v].sort())}
      className={cn(
        "rounded-full border px-2 py-0.5 text-xs font-medium disabled:opacity-40",
        on ? (v === "bgp" ? "border-info/40 bg-info-soft text-info" : "border-accent/40 bg-accent-soft text-accent") : "border-line text-fg-muted",
      )}
      title={avail ? undefined : `${v.toUpperCase()} is off`}
    >
      {v.toUpperCase()}
    </button>
  );
  return (
    <span className="inline-flex gap-1">
      {chip("ospf", via.includes("ospf"), ospf)}
      {chip("bgp", via.includes("bgp"), bgp)}
    </span>
  );
}
