import { useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  ChevronRight,
  KeyRound,
  Plus,
  X,
} from "lucide-react";
import {
  Badge,
  Button,
  Callout,
  Dialog,
  Dot,
  Field,
  Input,
  Segmented,
  Select,
} from "@/components/ui";
import {
  carrierIdRe,
  digits,
  format,
  hostPortRe,
  IconButton,
  isAddrOrCIDR,
  isIP,
  isLoopback,
  isUnspecified,
  ListEditor,
  nameRe,
  num,
  registrarRe,
  sampleNational,
  sipUserRe,
  slug,
  SubHeading,
  SwitchRow,
  techPrefixRe,
  type AddressOption,
  type Carrier,
  type Numbering,
} from "@/components/pstn/common";

// A carrier (SIP trunk) form, in field groups the carrier dialog shows as
// tabs and the setup wizard shows as one step.

const CODECS = ["ulaw", "alaw", "g722", "g729", "opus"];
const codecLabel: Record<string, string> = {
  ulaw: "G.711 µ-law",
  alaw: "G.711 A-law",
  g722: "G.722 wideband",
  g729: "G.729",
  opus: "Opus",
};

export type CarrierField =
  | "id"
  | "name"
  | "bind_ip"
  | "bind_port"
  | "external_ip"
  | "hosts"
  | "registrar"
  | "username"
  | "auth_username"
  | "realm"
  | "contact_user"
  | "password"
  | "expiry"
  | "codecs"
  | "srtp"
  | "tech_prefix"
  | "max_channels"
  | "qualify"
  | "extensions"
  | "rates";

type CarrierTab = "trunk" | "servers" | "calls" | "role";
const carrierTabs: { key: CarrierTab; title: string }[] = [
  { key: "trunk", title: "1. Trunk" },
  { key: "servers", title: "2. Servers and sign-in" },
  { key: "calls", title: "3. Calls and media" },
  { key: "role", title: "4. Role and rates" },
];
const fieldTab: Record<CarrierField, CarrierTab> = {
  id: "trunk",
  name: "trunk",
  bind_ip: "trunk",
  bind_port: "trunk",
  external_ip: "trunk",
  hosts: "servers",
  registrar: "servers",
  username: "servers",
  auth_username: "servers",
  realm: "servers",
  contact_user: "servers",
  password: "servers",
  expiry: "servers",
  qualify: "servers",
  codecs: "calls",
  srtp: "calls",
  tech_prefix: "calls",
  max_channels: "calls",
  extensions: "role",
  rates: "role",
};

/** carrierErrors mirrors the carrier checks in PSTN.validate. */
export function carrierErrors(c: Carrier, otherIds: string[]) {
  const e: Partial<Record<CarrierField, string>> = {};
  if (!carrierIdRe.test(c.id))
    e.id = "Start with a letter; use only a–z, 0–9 and '-' (31 at most)";
  else if (otherIds.includes(c.id)) e.id = "Another carrier has this ID";
  if (!nameRe.test(c.name)) e.name = "1–64 characters, without ; [ or ]";
  if (
    !c.bind_ip ||
    !isIP(c.bind_ip) ||
    isLoopback(c.bind_ip) ||
    isUnspecified(c.bind_ip)
  )
    e.bind_ip = "Pick one of the host's addresses";
  if (c.bind_port < 1 || c.bind_port > 65535) e.bind_port = "1–65535";
  const ext = c.external_ip ?? "";
  if (ext && (!isIP(ext) || isLoopback(ext) || isUnspecified(ext)))
    e.external_ip = "Not a valid public address";
  if (c.hosts.length === 0) e.hosts = "Add at least one carrier host";
  if (c.registrar && !registrarRe.test(c.registrar))
    e.registrar = "Must look like sip:host[:port]";
  for (const [k, v] of [
    ["username", c.username],
    ["auth_username", c.auth_username],
    ["realm", c.realm],
    ["contact_user", c.contact_user],
  ] as const) {
    if (v && !sipUserRe.test(v))
      e[k] = "Contains characters that aren't allowed";
  }
  if (c.auth === "registration") {
    if (!c.username) e.username = "Registration needs a username";
    if (!c.has_password && !c.password)
      e.password = "Registration needs a password";
    if (c.expiry < 60 || c.expiry > 86400) e.expiry = "60–86400 seconds";
  }
  if (c.password && /[\r\n]/.test(c.password))
    e.password = "The password can't contain line breaks";
  if (c.codecs.length === 0) e.codecs = "Pick at least one codec";
  if (c.srtp && c.transport !== "tls") e.srtp = "SRTP needs the TLS transport";
  if (c.tech_prefix && !techPrefixRe.test(c.tech_prefix))
    e.tech_prefix = "Up to 8 digits, * or #";
  if (c.max_channels < 0 || c.max_channels > 10000) e.max_channels = "0–10000";
  if (c.qualify < 0 || c.qualify > 3600) e.qualify = "0–3600 seconds";
  if (c.role === "pbx") {
    if ((c.extensions ?? []).length === 0)
      e.extensions = "A PBX needs at least one extension range, such as 2xxx";
    else if ((c.extensions ?? []).some((x) => !extRe.test(x)))
      e.extensions = "Ranges are 1–8 digits, with x for any digit";
  }
  const seen = new Set<string>();
  for (const r of c.rates ?? []) {
    if (
      digits(r.prefix ?? "") !== (r.prefix ?? "") ||
      (r.prefix ?? "").length > 15
    )
      e.rates = "Rate prefixes are digits (15 at most)";
    else if (seen.has(r.prefix ?? "")) e.rates = "Two rates for one prefix";
    else if (
      !(r.per_minute >= 0 && r.per_minute <= 1000) ||
      !(r.connection >= 0 && r.connection <= 1000)
    )
      e.rates = "Prices are between 0 and 1000";
    seen.add(r.prefix ?? "");
  }
  return e;
}

/** usableAddresses are the host addresses a trunk may bind to. */
export function usableAddresses(addresses: AddressOption[]) {
  return addresses.filter(
    (a) =>
      !isLoopback(a.address) && !a.address.toLowerCase().startsWith("fe80"),
  );
}

const extRe = /^[0-9xX]{1,8}$/;

export function newCarrier(addresses: AddressOption[]): Carrier {
  return {
    id: "",
    name: "",
    enabled: true,
    auth: "registration",
    transport: "udp",
    bind_ip: usableAddresses(addresses)[0]?.address ?? "",
    bind_port: 5080,
    external_ip: "",
    local_nets: [],
    hosts: [],
    registrar: "",
    username: "",
    auth_username: "",
    realm: "",
    has_password: false,
    contact_user: "",
    expiry: 600,
    match: [],
    codecs: ["ulaw", "alaw"],
    dtmf: "rfc4733",
    srtp: false,
    egress: "e164",
    tech_prefix: "",
    trusted_identity: false,
    max_channels: 0,
    qualify: 60,
    role: "carrier",
    extensions: [],
    rates: [],
  };
}

/** useCarrierEditor holds a carrier being edited, its errors and the write-only password state. */
export function useCarrierEditor(
  initial: Carrier,
  otherIds: string[],
  isNew: boolean,
) {
  const [c, setC] = useState<Carrier>(initial);
  const [initialJSON] = useState(() => JSON.stringify(initial));
  const [idTouched, setIdTouched] = useState(!isNew);
  const [replacePw, setReplacePw] = useState(!initial.has_password);
  const [showErrors, setShowErrors] = useState(false);
  const upd = (fn: (c: Carrier) => void) =>
    setC((cur) => {
      const next = structuredClone(cur);
      fn(next);
      return next;
    });
  const errors = carrierErrors(c, otherIds);
  return {
    c,
    upd,
    errors,
    showErrors,
    err: (f: CarrierField) => (showErrors ? errors[f] : undefined),
    touched: JSON.stringify(c) !== initialJSON,
    idTouched,
    setIdTouched,
    replacePw,
    setReplacePw,
    /** finish returns the carrier to store, or null (and shows the errors) when it isn't valid. */
    finish(): Carrier | null {
      setShowErrors(true);
      if (Object.keys(errors).length) return null;
      const out = structuredClone(c);
      out.name = out.name.trim();
      if (!out.password || out.auth !== "registration") delete out.password;
      return out;
    },
  };
}
export type CarrierEditor = ReturnType<typeof useCarrierEditor>;

/* ---------- Field groups ---------- */

export function CarrierAuthField({
  ed,
  readOnly,
  explain,
}: {
  ed: CarrierEditor;
  readOnly?: boolean;
  explain?: boolean;
}) {
  const reg = ed.c.auth === "registration";
  return (
    <Field
      label="How the carrier recognises the gateway"
      hint={
        explain
          ? undefined
          : reg
            ? "The gateway registers with the carrier using a username and password."
            : "The carrier recognises the gateway by its address; nothing is registered."
      }
    >
      <Segmented
        value={ed.c.auth}
        onChange={(v) => !readOnly && ed.upd((x) => void (x.auth = v))}
        options={[
          {
            value: "registration",
            // The long form clips "IP authentication" in phone-width dialogs.
            label: (
              <>
                Registration
                <span className="hidden sm:inline">
                  {" "}
                  (username and password)
                </span>
              </>
            ),
          },
          { value: "ip", label: "IP authentication" },
        ]}
      />
      {explain && (
        <div className="mt-2 grid gap-2 text-xs text-fg-muted sm:grid-cols-2">
          <p className={reg ? "text-fg" : undefined}>
            <span className="font-medium">Registration</span>: the carrier gave
            you a username, a password and a server (registrar) to sign in to.
            Most retail SIP trunk accounts work this way.
          </p>
          <p className={!reg ? "text-fg" : undefined}>
            <span className="font-medium">IP authentication</span>: the carrier
            accepts calls from your public address and gave you the addresses of
            its servers. Nothing is signed in.
          </p>
        </div>
      )}
    </Field>
  );
}

export function CarrierIdentityFields({
  ed,
  idLocked,
}: {
  ed: CarrierEditor;
  idLocked: boolean;
}) {
  const { c, upd, err } = ed;
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <Field label="Display name" error={err("name")}>
        <Input
          value={c.name}
          placeholder="Acme Telecom"
          aria-invalid={!!err("name") || undefined}
          onChange={(e) => {
            const v = e.target.value;
            upd((x) => {
              x.name = v;
              if (!ed.idTouched && !idLocked) x.id = slug(v);
            });
          }}
        />
      </Field>
      <Field
        label="ID"
        error={err("id")}
        hint={
          idLocked
            ? "Fixed once the carrier is created."
            : "Short name: lower-case letters, digits and '-'. It names the trunk in the configuration and can't change later."
        }
      >
        <Input
          className="mono"
          value={c.id}
          disabled={idLocked}
          placeholder="acme"
          aria-invalid={!!err("id") || undefined}
          onChange={(e) => {
            ed.setIdTouched(true);
            const v = e.target.value.toLowerCase().trim();
            upd((x) => void (x.id = v));
          }}
        />
      </Field>
      <div className="sm:col-span-2">
        <SwitchRow
          checked={c.enabled}
          onChange={(v) => upd((x) => void (x.enabled = v))}
          title="Enabled"
          hint="A disabled carrier stays configured but takes no calls; routes skip it."
        />
      </div>
    </div>
  );
}

export function CarrierBindingFields({
  ed,
  addresses,
}: {
  ed: CarrierEditor;
  addresses: AddressOption[];
}) {
  const { c, upd, err } = ed;
  const usable = usableAddresses(addresses);
  const known = usable.some((a) => a.address === c.bind_ip);
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <Field label="Transport" hint="TLS is needed for SRTP (encrypted media).">
        <Select
          value={c.transport}
          onChange={(e) => {
            const t = e.target.value as Carrier["transport"];
            upd((x) => {
              if (t === "tls" && x.bind_port === 5080) x.bind_port = 5081;
              if (t !== "tls" && x.bind_port === 5081) x.bind_port = 5080;
              if (t !== "tls") x.srtp = false;
              x.transport = t;
            });
          }}
        >
          <option value="udp">UDP</option>
          <option value="tcp">TCP</option>
          <option value="tls">TLS</option>
        </Select>
      </Field>
      <div />
      <Field
        label="Local address"
        error={err("bind_ip")}
        hint="The host address this trunk uses towards the carrier. The P-CSCF's address works on another port."
      >
        <Select
          value={c.bind_ip}
          aria-invalid={!!err("bind_ip") || undefined}
          onChange={(e) => upd((x) => void (x.bind_ip = e.target.value))}
        >
          {!c.bind_ip && <option value="">Pick an address…</option>}
          {!known && c.bind_ip && (
            <option value={c.bind_ip}>{c.bind_ip} (not on this host)</option>
          )}
          {usable.map((a) => (
            <option key={a.address} value={a.address}>
              {a.address} ({a.interface}
              {a.up ? "" : ", down"})
            </option>
          ))}
        </Select>
      </Field>
      <Field
        label="Local port"
        error={err("bind_port")}
        hint={`Default ${c.transport === "tls" ? "5081 for TLS" : "5080"}; not the P-CSCF's SIP port.`}
      >
        <Input
          type="number"
          value={c.bind_port}
          aria-invalid={!!err("bind_port") || undefined}
          onChange={(e) => upd((x) => void (x.bind_port = num(e.target.value)))}
        />
      </Field>
      <SubHeading>Behind NAT (optional)</SubHeading>
      <Field
        label="Public address"
        error={err("external_ip")}
        hint="The public address when the trunk address is behind NAT; blank when there is none."
      >
        <Input
          className="mono"
          value={c.external_ip ?? ""}
          placeholder="none"
          aria-invalid={!!err("external_ip") || undefined}
          onChange={(e) =>
            upd((x) => void (x.external_ip = e.target.value.trim()))
          }
        />
      </Field>
      <Field
        label="Local networks"
        hint="Networks reached without NAT (CIDR), used with the public address. Carriers sharing an address and port need the same NAT settings."
      >
        <ListEditor
          values={c.local_nets ?? []}
          onChange={(v) => upd((x) => void (x.local_nets = v))}
          placeholder="10.0.0.0/8"
          check={(v) =>
            isAddrOrCIDR(v) ? undefined : `${v} is not an address or CIDR`
          }
        />
      </Field>
    </div>
  );
}

export function CarrierServerFields({ ed }: { ed: CarrierEditor }) {
  const { c, upd, err } = ed;
  const reg = c.auth === "registration";
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <div className="sm:col-span-2">
        <Field
          label="Carrier hosts"
          error={err("hosts")}
          hint={`The carrier's SIP servers, host or host:port.${reg ? " The first is the registrar unless one is set below." : " Calls are accepted only from these and the extra source addresses."}`}
        >
          <ListEditor
            values={c.hosts}
            onChange={(v) => upd((x) => void (x.hosts = v))}
            placeholder="sip.carrier.example or 203.0.113.10:5060"
            check={(v) =>
              hostPortRe.test(v) ? undefined : `${v} is not host or host:port`
            }
          />
        </Field>
      </div>
      <Field
        label="Extra source addresses"
        hint="Addresses (CIDR) calls from this carrier may also come from, besides its hosts."
      >
        <ListEditor
          values={c.match ?? []}
          onChange={(v) => upd((x) => void (x.match = v))}
          placeholder="203.0.113.0/24"
          check={(v) =>
            isAddrOrCIDR(v) ? undefined : `${v} is not an address or CIDR`
          }
        />
      </Field>
      <Field
        label="Keepalive interval (s)"
        error={err("qualify")}
        hint="Seconds between OPTIONS keepalives, which show reachability; 0 turns them off (for carriers that don't answer OPTIONS)."
      >
        <Input
          type="number"
          value={c.qualify}
          aria-invalid={!!err("qualify") || undefined}
          onChange={(e) => upd((x) => void (x.qualify = num(e.target.value)))}
        />
      </Field>

      {reg ? (
        <>
          <SubHeading>Registration</SubHeading>
          <Field label="Username" error={err("username")}>
            <Input
              className="mono"
              value={c.username ?? ""}
              autoComplete="off"
              aria-invalid={!!err("username") || undefined}
              onChange={(e) =>
                upd((x) => void (x.username = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Password"
            error={err("password")}
            hint="Write-only: stored encrypted and never shown again."
          >
            {c.has_password && !ed.replacePw ? (
              <div className="flex h-8.5 items-center gap-2">
                <Badge tone="ok">
                  <KeyRound className="size-3" /> stored
                </Badge>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => ed.setReplacePw(true)}
                >
                  Replace
                </Button>
              </div>
            ) : (
              <div className="flex gap-2">
                <Input
                  type="password"
                  autoComplete="new-password"
                  value={c.password ?? ""}
                  placeholder={c.has_password ? "New password" : ""}
                  aria-invalid={!!err("password") || undefined}
                  onChange={(e) => {
                    const v = e.target.value;
                    upd((x) => void (x.password = v));
                  }}
                />
                {c.has_password && (
                  <Button
                    type="button"
                    variant="ghost"
                    onClick={() => {
                      ed.setReplacePw(false);
                      upd((x) => void delete x.password);
                    }}
                  >
                    Keep stored
                  </Button>
                )}
              </div>
            )}
          </Field>
          <Field
            label="Registrar"
            error={err("registrar")}
            hint="Registrar URI when it differs from the first host."
          >
            <Input
              className="mono"
              value={c.registrar ?? ""}
              placeholder={
                c.hosts[0] ? `sip:${c.hosts[0]}` : "sip:reg.example.com"
              }
              aria-invalid={!!err("registrar") || undefined}
              onChange={(e) =>
                upd((x) => void (x.registrar = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Auth username"
            error={err("auth_username")}
            hint="When the carrier wants a different user for authentication."
          >
            <Input
              className="mono"
              value={c.auth_username ?? ""}
              autoComplete="off"
              placeholder={c.username || "same as username"}
              aria-invalid={!!err("auth_username") || undefined}
              onChange={(e) =>
                upd((x) => void (x.auth_username = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Realm"
            error={err("realm")}
            hint="Blank answers any realm the carrier challenges with."
          >
            <Input
              className="mono"
              value={c.realm ?? ""}
              placeholder="any"
              aria-invalid={!!err("realm") || undefined}
              onChange={(e) =>
                upd((x) => void (x.realm = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Contact user"
            error={err("contact_user")}
            hint="User part of the registered Contact; some carriers want the account number."
          >
            <Input
              className="mono"
              value={c.contact_user ?? ""}
              aria-invalid={!!err("contact_user") || undefined}
              onChange={(e) =>
                upd((x) => void (x.contact_user = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Registration expiry (s)"
            error={err("expiry")}
            hint="60–86400 seconds."
          >
            <Input
              type="number"
              value={c.expiry}
              aria-invalid={!!err("expiry") || undefined}
              onChange={(e) =>
                upd((x) => void (x.expiry = num(e.target.value)))
              }
            />
          </Field>
        </>
      ) : (
        <div className="sm:col-span-2">
          <Callout tone="info" title="IP authentication">
            Give the carrier this trunk's address,{" "}
            <span className="mono">
              {c.external_ip || c.bind_ip || "?"}:{c.bind_port}
            </span>{" "}
            ({c.transport.toUpperCase()}). No username or password is sent.
          </Callout>
        </div>
      )}
    </div>
  );
}

function CodecPicker({
  value,
  onChange,
}: {
  value: string[];
  onChange: (v: string[]) => void;
}) {
  const move = (i: number, d: number) => {
    const v = [...value];
    [v[i], v[i + d]] = [v[i + d], v[i]];
    onChange(v);
  };
  const rest = CODECS.filter((c) => !value.includes(c));
  return (
    <div className="space-y-2">
      <ol className="divide-y divide-line rounded-md border border-line">
        {value.map((c, i) => (
          <li
            key={c}
            className="flex items-center gap-2 px-2.5 py-1 text-[13px]"
          >
            <span className="grid size-5 place-items-center rounded-full bg-surface-3 text-[11px] tabular-nums">
              {i + 1}
            </span>
            <span className="mono">{c}</span>
            <span className="text-xs text-fg-muted">{codecLabel[c]}</span>
            <span className="flex-1" />
            <IconButton
              label={`Prefer ${c} more`}
              disabled={i === 0}
              onClick={() => move(i, -1)}
            >
              <ArrowUp className="size-3.5" />
            </IconButton>
            <IconButton
              label={`Prefer ${c} less`}
              disabled={i === value.length - 1}
              onClick={() => move(i, 1)}
            >
              <ArrowDown className="size-3.5" />
            </IconButton>
            <IconButton
              label={`Remove ${c}`}
              onClick={() => onChange(value.filter((x) => x !== c))}
            >
              <X className="size-3.5" />
            </IconButton>
          </li>
        ))}
        {value.length === 0 && (
          <li className="px-2.5 py-2 text-xs text-err">
            Pick at least one codec.
          </li>
        )}
      </ol>
      {rest.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {rest.map((c) => (
            <Button
              key={c}
              type="button"
              size="sm"
              variant="outline"
              onClick={() => onChange([...value, c])}
            >
              <Plus className="size-3" /> {c}
            </Button>
          ))}
        </div>
      )}
    </div>
  );
}

export function CarrierCallFields({
  ed,
  numbering,
}: {
  ed: CarrierEditor;
  numbering: Numbering;
}) {
  const { c, upd, err } = ed;
  const sample = numbering.country_code + sampleNational(numbering);
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <Field
        label="Codecs, in preference order"
        error={err("codecs")}
        hint="G.711 (ulaw, alaw) works with every carrier; g722 keeps AMR-WB calls wideband. The gateway has no G.729 transcoder."
      >
        <CodecPicker
          value={c.codecs}
          onChange={(v) => upd((x) => void (x.codecs = v))}
        />
      </Field>
      <div className="space-y-4">
        <Field label="DTMF">
          <Select
            value={c.dtmf}
            onChange={(e) =>
              upd((x) => void (x.dtmf = e.target.value as Carrier["dtmf"]))
            }
          >
            <option value="rfc4733">RFC 4733 (telephone-event)</option>
            <option value="inband">In-band audio</option>
            <option value="info">SIP INFO</option>
          </Select>
        </Field>
        <Field
          label="Number format"
          hint="How numbers are sent to this carrier."
        >
          <Select
            value={c.egress}
            onChange={(e) =>
              upd((x) => void (x.egress = e.target.value as Carrier["egress"]))
            }
          >
            <option value="e164">
              E.164, {format(numbering, sample, "e164")}
            </option>
            <option value="international">
              International, {format(numbering, sample, "international")}
            </option>
            <option value="national">
              National, {format(numbering, sample, "national")}
            </option>
          </Select>
        </Field>
        <Field
          label="Tech prefix"
          error={err("tech_prefix")}
          hint="Digits put in front of every number sent to this carrier."
        >
          <Input
            className="mono"
            value={c.tech_prefix ?? ""}
            placeholder="none"
            aria-invalid={!!err("tech_prefix") || undefined}
            onChange={(e) =>
              upd((x) => void (x.tech_prefix = e.target.value.trim()))
            }
          />
        </Field>
        <Field
          label="Channel limit"
          error={err("max_channels")}
          hint="Simultaneous calls; 0 means no limit."
        >
          <Input
            type="number"
            value={c.max_channels}
            aria-invalid={!!err("max_channels") || undefined}
            onChange={(e) =>
              upd((x) => void (x.max_channels = num(e.target.value)))
            }
          />
        </Field>
      </div>
      <div className="space-y-2 sm:col-span-2">
        <SwitchRow
          checked={c.srtp}
          disabled={c.transport !== "tls"}
          onChange={(v) => upd((x) => void (x.srtp = v))}
          title="SRTP (encrypted media)"
          hint={
            err("srtp") ??
            (c.transport === "tls"
              ? "SDES keys travel in the SDP over TLS."
              : "Needs the TLS transport.")
          }
        />
        <SwitchRow
          checked={c.trusted_identity}
          onChange={(v) => upd((x) => void (x.trusted_identity = v))}
          title="Trusted identity"
          hint="Send the caller's identity, marked private, on calls that withhold it. Only for carriers that honour privacy."
        />
      </div>
    </div>
  );
}

/** CarrierRoleFields: the trunk's role (carrier or PBX) and, for a carrier, its rate table. */
export function CarrierRoleFields({ ed }: { ed: CarrierEditor }) {
  const { c, upd, err } = ed;
  const rates = c.rates ?? [];
  return (
    <div className="space-y-4">
      <Field
        label="Role"
        hint="A carrier takes calls to the public phone network. A PBX is a customer's phone system: phones dial its extension range, and it reaches phones by MSISDN, DID or short extension."
      >
        <Select
          value={c.role ?? "carrier"}
          onChange={(e) =>
            upd((x) => void (x.role = e.target.value as Carrier["role"]))
          }
        >
          <option value="carrier">Carrier (PSTN trunk)</option>
          <option value="pbx">PBX (extension range)</option>
        </Select>
      </Field>
      {c.role === "pbx" && (
        <Field
          label="Extension ranges"
          error={err("extensions")}
          hint="Numbers phones may dial to reach the PBX. x is any digit: 2xxx is 2000–2999, 30xx is 3000–3099. They must not overlap a short code, an emergency number, a DID or another PBX."
        >
          <ListEditor
            values={c.extensions ?? []}
            placeholder="2xxx"
            clean={(v) => v.trim().toLowerCase()}
            check={(v) =>
              extRe.test(v) ? undefined : "1–8 digits, with x for any digit"
            }
            onChange={(v) => upd((x) => void (x.extensions = v))}
          />
        </Field>
      )}
      <div>
        <div className="mb-1.5 flex items-center gap-2">
          <p className="label-caps">Rates (for least-cost routing)</p>
          <span className="flex-1" />
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() =>
              upd(
                (x) =>
                  void (x.rates ??= []).push({
                    prefix: "",
                    per_minute: 0,
                    connection: 0,
                    note: "",
                  }),
              )
            }
          >
            <Plus className="size-3.5" /> Add rate
          </Button>
        </div>
        <p className="mb-2 text-xs text-fg-subtle">
          Price per minute and per call for numbers starting with a prefix; the
          longest prefix wins and a blank prefix is the default rate. A rule
          ordered by cost tries the cheapest carrier first. Rates only order
          carriers and estimate the cost; they are not a billing record.
        </p>
        {rates.length === 0 ? (
          <p className="text-[13px] text-fg-muted">No rates.</p>
        ) : (
          <ul className="space-y-2">
            {rates.map((r, i) => (
              <li key={i} className="flex flex-wrap items-end gap-2">
                <Field label={i === 0 ? "Prefix" : ""}>
                  <Input
                    className="mono w-32"
                    value={r.prefix ?? ""}
                    placeholder="default"
                    aria-label="Rate prefix"
                    onChange={(e) =>
                      upd(
                        (x) =>
                          void ((x.rates ??= [])[i].prefix = digits(
                            e.target.value,
                          )),
                      )
                    }
                  />
                </Field>
                <Field label={i === 0 ? "Per minute" : ""}>
                  <Input
                    type="number"
                    step="0.0001"
                    min={0}
                    className="w-28"
                    value={r.per_minute}
                    aria-label="Price per minute"
                    onChange={(e) =>
                      upd(
                        (x) =>
                          void ((x.rates ??= [])[i].per_minute =
                            parseFloat(e.target.value) || 0),
                      )
                    }
                  />
                </Field>
                <Field label={i === 0 ? "Per call" : ""}>
                  <Input
                    type="number"
                    step="0.0001"
                    min={0}
                    className="w-28"
                    value={r.connection}
                    aria-label="Price per call"
                    onChange={(e) =>
                      upd(
                        (x) =>
                          void ((x.rates ??= [])[i].connection =
                            parseFloat(e.target.value) || 0),
                      )
                    }
                  />
                </Field>
                <Field label={i === 0 ? "Note" : ""}>
                  <Input
                    className="w-44"
                    value={r.note ?? ""}
                    aria-label="Rate note"
                    onChange={(e) =>
                      upd(
                        (x) => void ((x.rates ??= [])[i].note = e.target.value),
                      )
                    }
                  />
                </Field>
                <IconButton
                  label="Remove rate"
                  danger
                  onClick={() => upd((x) => void (x.rates ??= []).splice(i, 1))}
                >
                  <X className="size-4" />
                </IconButton>
              </li>
            ))}
          </ul>
        )}
        {err("rates") && (
          <p className="mt-1 text-xs text-err">{err("rates")}</p>
        )}
      </div>
    </div>
  );
}

/* ---------- Dialog ---------- */

export function CarrierDialog({
  initial,
  isNew,
  otherIds,
  addresses,
  numbering,
  readOnly,
  onClose,
  onApply,
}: {
  initial: Carrier;
  isNew: boolean;
  otherIds: string[];
  addresses: AddressOption[];
  numbering: Numbering;
  readOnly: boolean;
  onClose: () => void;
  onApply: (c: Carrier) => void;
}) {
  const ed = useCarrierEditor(initial, otherIds, isNew);
  const [tab, setTab] = useState<CarrierTab>("trunk");
  const idx = carrierTabs.findIndex((s) => s.key === tab);
  const tabHasError = (t: CarrierTab) =>
    ed.showErrors &&
    (Object.keys(ed.errors) as CarrierField[]).some((f) => fieldTab[f] === t);

  const apply = () => {
    const out = ed.finish();
    if (!out) {
      const bad = Object.keys(ed.errors) as CarrierField[];
      setTab(fieldTab[bad[0]]);
      return;
    }
    onApply(out);
  };

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={
        isNew ? "Add a carrier" : readOnly ? ed.c.name : `Edit ${initial.name}`
      }
      description={
        readOnly
          ? "You can view this carrier; changing it needs config.write."
          : "Changes apply to this page; save and deploy to make them live."
      }
      footer={
        readOnly ? (
          <Button onClick={onClose}>Close</Button>
        ) : (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <span className="flex-1" />
            <Button
              variant="outline"
              disabled={idx === 0}
              onClick={() => setTab(carrierTabs[idx - 1].key)}
            >
              <ChevronLeft className="size-4" /> Back
            </Button>
            {idx < carrierTabs.length - 1 && (
              <Button
                variant="outline"
                onClick={() => setTab(carrierTabs[idx + 1].key)}
              >
                Next <ChevronRight className="size-4" />
              </Button>
            )}
            <Button variant="primary" onClick={apply}>
              {isNew ? "Add carrier" : "Apply"}
            </Button>
          </>
        )
      }
    >
      <div className="mb-4">
        <Segmented
          value={tab}
          onChange={setTab}
          options={carrierTabs.map((s) => ({
            value: s.key,
            label: (
              <>
                {s.title}
                {tabHasError(s.key) && <Dot tone="err" />}
              </>
            ),
          }))}
        />
      </div>
      {ed.showErrors && Object.keys(ed.errors).length > 0 && (
        <Callout tone="err" className="mb-4">
          Fix the marked fields first.
        </Callout>
      )}
      <fieldset disabled={readOnly} className="min-w-0">
        {tab === "trunk" && (
          <div className="space-y-4">
            <CarrierIdentityFields ed={ed} idLocked={!isNew} />
            <CarrierAuthField ed={ed} readOnly={readOnly} />
            <CarrierBindingFields ed={ed} addresses={addresses} />
          </div>
        )}
        {tab === "servers" && <CarrierServerFields ed={ed} />}
        {tab === "calls" && <CarrierCallFields ed={ed} numbering={numbering} />}
        {tab === "role" && <CarrierRoleFields ed={ed} />}
      </fieldset>
    </Dialog>
  );
}
