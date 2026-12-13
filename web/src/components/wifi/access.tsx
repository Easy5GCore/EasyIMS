import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Signal, Wifi } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { ageText, cellAccessLabel } from "@/lib/wifi";
import { Badge, Callout } from "@/components/ui";
import {
  accessLabel,
  accessTone,
  isAccessSource,
  noPolicyText,
  policyText,
  sourceLabel,
  sourceTitle,
} from "@/lib/access";

// What the P-CSCF knows of each registered phone's access (LTE, 5G NR or
// Wi-Fi, ADR-0028), shared by the subscriber, Overview and Health pages.

export type AccessState = Schemas["AccessState"];
export type UEAccess = Schemas["UEAccess"];
export type WrongAPN = Schemas["WrongAPN"];
type Access = UEAccess["access"];

// The words and tones are lib/access's, shared with the SIP trace.
export { accessLabel };

const accessTitle: Record<Access, string> = {
  lte: "Registered over LTE (4G radio), through the packet core",
  nr: "Registered over 5G NR (New Radio), through the packet core",
  wifi: "Registered over Wi-Fi, through the packet core's ePDG (evolved Packet Data Gateway): an encrypted tunnel from the phone over the internet",
};

/** AccessBadge says how a phone reached the IMS: LTE, 5G NR or Wi-Fi.
 * With linked, a Wi-Fi badge leads to the Wi-Fi Calling page. */
export function AccessBadge({
  access,
  linked,
}: {
  access: Access;
  linked?: boolean;
}) {
  const Icon = access === "wifi" ? Wifi : Signal;
  const badge = (
    <Badge
      tone={accessTone[access]}
      title={
        linked && access === "wifi"
          ? `${accessTitle[access]}. Open the Wi-Fi Calling page.`
          : accessTitle[access]
      }
      className={linked && access === "wifi" ? "hover:underline" : undefined}
    >
      <Icon className="size-3" aria-hidden />
      {accessLabel[access]}
    </Badge>
  );
  return linked && access === "wifi" ? (
    <Link to="/wifi" className="inline-flex">
      {badge}
    </Link>
  ) : (
    badge
  );
}

/** useUEAccess asks the P-CSCF which access the phones registered with
 * these identities use (IMSI or MSISDN; see identityKeys). */
export function useUEAccess(identities: string[], enabled = true) {
  return useQuery({
    queryKey: ["ue-access", identities],
    queryFn: () =>
      unwrap(
        api.GET("/ims/ue-access", {
          params: { query: { identity: identities } },
        }),
      ),
    enabled: enabled && identities.length > 0,
    refetchInterval: 10_000,
  });
}

/** LastCell is the cell a phone on Wi-Fi last saw (Cellular-Network-Info). */
export function LastCell({ u }: { u: UEAccess }) {
  if (!u.last_cell) return null;
  const access = cellAccessLabel(u.last_cell_access);
  return (
    <span>
      <span className="mono">{u.last_cell}</span>
      {access && <span className="text-fg-muted"> · {access}</span>}
      {u.last_cell_age_seconds ? (
        <span className="text-fg-muted">
          {" "}
          · seen {ageText(u.last_cell_age_seconds)} before registering
        </span>
      ) : null}
    </span>
  );
}

/** When shows a time as "3m ago" with the full time on hover. */
export function When({ ts }: { ts: string }) {
  return <span title={fmtTime(ts)}>{fmtRelative(ts)}</span>;
}

/** A time the server sent, or none (Go's zero time before 1971). */
const known = (ts?: string) => !!ts && new Date(ts).getFullYear() > 1971;

/** AccessSourceText says where the P-CSCF learnt the access (the phone's
 * SIP, the PCRF on Rx, the PCF on N5) and when it was last confirmed. */
export function AccessSourceText({ u }: { u: UEAccess }) {
  const src = isAccessSource(u.source) ? u.source : "none";
  return (
    <span title={sourceTitle[src]}>
      {sourceLabel[src]}
      {known(u.confirmed_at) && (
        <span className="text-fg-muted">
          {" "}
          · <When ts={u.confirmed_at} />
        </span>
      )}
    </span>
  );
}

/** PolicyReportText is the packet core's last report of the access, or
 * why there is none. */
export function PolicyReportText({ u }: { u: UEAccess }) {
  if (!u.policy) return <span className="text-fg-subtle">{noPolicyText}</span>;
  return (
    <span>
      <span className="mono text-[12.5px]">{policyText(u.policy)}</span>
      <span className="text-fg-muted">
        {" "}
        · {u.policy.source === "rx" ? "PCRF (Rx)" : "PCF (N5)"},{" "}
        <When ts={u.policy.at} />
      </span>
    </span>
  );
}

/** OutsidePools flags a phone whose address is in none of the UE pools. */
export function OutsidePools({ u }: { u: UEAccess }) {
  if (u.in_ue_pool !== false) return null;
  return (
    <Badge
      tone="warn"
      title="Its address is in none of the UE (phone) address pools declared under Network."
    >
      outside the UE pools
    </Badge>
  );
}

/**
 * RegistrationAccess lists a subscriber's registrations with their access.
 * Phones on Wi-Fi show the access point and the last cell they saw.
 */
export function RegistrationAccess({ ues }: { ues: UEAccess[] }) {
  return (
    <ul className="divide-y divide-line">
      {ues.map((u) => (
        <li key={u.ue_ip + u.impu} className="px-4 py-3">
          <div className="flex flex-wrap items-center gap-2">
            <AccessBadge access={u.access} linked />
            <span className="mono min-w-0 truncate text-[12.5px]" title={u.impu}>
              {u.impu}
            </span>
            <OutsidePools u={u} />
          </div>
          <dl className="mt-2 grid grid-cols-[minmax(110px,max-content)_1fr] gap-x-6 gap-y-1.5 text-[13px]">
            <dt className="text-fg-muted">Phone&apos;s IP address</dt>
            <dd className="mono min-w-0 break-all">{u.ue_ip}</dd>
            {u.access === "wifi" ? (
              <>
                <dt className="text-fg-muted">Wi-Fi access point</dt>
                <dd className="min-w-0">
                  {u.ap_mac ? (
                    <span
                      className="mono"
                      title="The access point's hardware (MAC) address, as the phone reported it"
                    >
                      {u.ap_mac}
                    </span>
                  ) : (
                    <span className="text-fg-subtle">not reported</span>
                  )}
                </dd>
                <dt className="text-fg-muted">Last mobile cell</dt>
                <dd className="min-w-0">
                  {u.last_cell ? (
                    <LastCell u={u} />
                  ) : (
                    <span className="text-fg-subtle">not reported</span>
                  )}
                </dd>
              </>
            ) : (
              u.cell && (
                <>
                  <dt className="text-fg-muted">Cell</dt>
                  <dd className="mono min-w-0 break-all">{u.cell}</dd>
                </>
              )
            )}
            <dt className="text-fg-muted">Access known from</dt>
            <dd className="min-w-0">
              <AccessSourceText u={u} />
              {known(u.changed_at) && (
                <span className="text-fg-muted">
                  {" "}
                  · on {accessLabel[u.access]} since <When ts={u.changed_at} />
                </span>
              )}
            </dd>
            <dt className="text-fg-muted">Packet core report</dt>
            <dd className="min-w-0 break-words">
              <PolicyReportText u={u} />
            </dd>
            <dt className="text-fg-muted">Last registered</dt>
            <dd>
              <When ts={u.updated_at} />
              <span className="text-fg-muted">
                {" "}
                over {u.transport.toUpperCase()}
              </span>
            </dd>
            {u.expires_at && new Date(u.expires_at).getFullYear() > 1971 && (
              <>
                <dt className="text-fg-muted">Expires</dt>
                <dd>{fmtTime(u.expires_at)}</dd>
              </>
            )}
          </dl>
        </li>
      ))}
    </ul>
  );
}

/**
 * WrongAPNPanel shows the Wi-Fi registrations the P-CSCF refused because
 * they came from outside the UE pools, with the server's explanation.
 */
export function WrongAPNPanel({
  entries,
  help,
  className,
  link = true,
}: {
  entries: WrongAPN[];
  help: string;
  className?: string;
  /** link adds a pointer to the Wi-Fi Calling page's setup checklist. */
  link?: boolean;
}) {
  if (entries.length === 0) return null;
  return (
    <Callout
      tone="warn"
      title="Wi-Fi registrations refused: the ePDG used the wrong APN (access point name)"
      className={className}
    >
      <ul className="mt-1.5 space-y-1">
        {entries.map((w) => (
          <li key={w.ue_ip + w.impu} className="text-[12.5px]">
            <span className="mono">{w.impu || "unknown identity"}</span>
            <span className="text-fg-muted">
              {" "}
              from <span className="mono">{w.ue_ip}</span> ·{" "}
              {w.count === 1 ? "once" : `${w.count} times`}, last{" "}
              <When ts={w.last} />
              {w.count > 1 && (
                <>
                  , first <When ts={w.first} />
                </>
              )}
            </span>
          </li>
        ))}
      </ul>
      <p className="mt-2 text-[12.5px]">{help}</p>
      {link && (
        <p className="mt-1.5 text-[12.5px]">
          What to set on the ePDG:{" "}
          <Link
            to="/wifi"
            search={{ section: "checklist" }}
            className="text-accent hover:underline"
          >
            Wi-Fi Calling → Setup checklist
          </Link>
          .
        </p>
      )}
    </Callout>
  );
}
