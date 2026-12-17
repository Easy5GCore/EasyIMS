import { Link } from "@tanstack/react-router";
import { Badge } from "@/components/ui";
import { accessTone, isAccess, serviceLabel, type Access } from "@/lib/access";

// The one badge for an access (VoLTE, VoNR, VoWiFi) wherever it is shown:
// call records, the SIP trace list and detail, the Overview, Wi-Fi Calling,
// Health and the subscriber pages. Words and tones are lib/access's.

const accessTitle: Record<Access, string> = {
  lte: "Registered over LTE (4G radio), through the packet core",
  nr: "Registered over 5G NR (New Radio), through the packet core",
  wifi: "Registered over Wi-Fi, through the packet core's ePDG (evolved Packet Data Gateway): an encrypted tunnel from the phone over the internet",
};

/** AccessBadge says how a phone reached the IMS: VoLTE, VoNR or VoWiFi.
 * With linked, a Wi-Fi badge leads to the Wi-Fi Calling page. A title
 * given replaces the default hover text. */
export function AccessBadge({
  access,
  linked,
  title,
  className,
}: {
  access: Access;
  linked?: boolean;
  title?: string;
  className?: string;
}) {
  const link = linked && access === "wifi";
  const t = title ?? accessTitle[access];
  const badge = (
    <Badge
      tone={accessTone[access]}
      title={link ? `${t}. Open the Wi-Fi Calling page.` : t}
      className={`px-1.5${link ? " hover:underline" : ""}${className ? ` ${className}` : ""}`}
    >
      {serviceLabel[access]}
    </Badge>
  );
  return link ? (
    <Link to="/wifi" className="inline-flex">
      {badge}
    </Link>
  ) : (
    badge
  );
}

/** AccessBadges shows a set of accesses ("lte,wifi" or a list) as badges,
 * a dash when empty. */
export function AccessBadges({
  list,
  className,
}: {
  list: string | readonly string[] | null | undefined;
  className?: string;
}) {
  const items = (typeof list === "string" ? list.split(",") : (list ?? []))
    .map((x) => x.trim())
    .filter(isAccess);
  if (!items.length) return <span className="text-fg-subtle">—</span>;
  return (
    <span className={`inline-flex flex-wrap items-center gap-1 ${className ?? ""}`}>
      {items.map((a) => (
        <AccessBadge key={a} access={a} />
      ))}
    </span>
  );
}
