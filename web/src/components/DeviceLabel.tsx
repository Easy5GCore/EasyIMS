import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import {
  deviceIndex,
  deviceTitle,
  findDevice,
  type DeviceInfo,
} from "@/lib/devices";

// The device (vendor, model, OS) next to a subscriber, in every table that
// shows one. One query serves all of them. The server reads the model from
// the User-Agent of the phone's REGISTER; the raw User-Agent and the time
// last seen are on hover. Without a stored device it shows nothing.

/** useDevices lists the devices seen, by identity. A user without the right
 * to read subscribers gets none, unless the page supplies the devices. */
export function useDevices(provided?: readonly DeviceInfo[]) {
  const q = useQuery({
    enabled: provided === undefined,
    queryKey: ["devices"],
    queryFn: () => unwrap(api.GET("/devices")),
    staleTime: 30_000,
    refetchInterval: 60_000,
    retry: false,
  });
  return deviceIndex(provided ?? ((q.data?.devices ?? []) as DeviceInfo[]));
}

/** DeviceText shows one known device: its label, dimmed when not registered. */
export function DeviceText({
  device,
  className,
}: {
  device: DeviceInfo;
  className?: string;
}) {
  const seen = `${fmtRelative(device.last_seen)} (${fmtTime(device.last_seen)})`;
  return (
    <span
      className={cn(
        "text-[12px]",
        device.registered ? "text-fg-muted" : "text-fg-subtle",
        className,
      )}
      title={deviceTitle(device, seen)}
    >
      {device.label}
      {!device.registered && (
        <span> · last seen {fmtRelative(device.last_seen)}</span>
      )}
    </span>
  );
}

/**
 * DeviceLabel shows the device behind the first of the identities (IMSI,
 * MSISDN, SIP or tel URI) that has one.
 */
export function DeviceLabel({
  ids,
  className,
  empty,
  devices,
}: {
  /** Devices the page already has (the call records carry theirs, so a user
   * without subscribers.read still sees them); omitted: GET /devices. */
  devices?: readonly DeviceInfo[];
  ids: (string | null | undefined)[];
  className?: string;
  /** What to show when no device was seen for the identities. */
  empty?: ReactNode;
}) {
  const idx = useDevices(devices);
  const d = findDevice(idx, ...ids);
  if (!d)
    return empty == null ? null : (
      <span className={cn("text-[12px] text-fg-subtle", className)}>{empty}</span>
    );
  return <DeviceText device={d} className={className} />;
}
