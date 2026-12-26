// GET /owner as a shared query: the shell's banner, the read-only pages and
// the Owner page read it.
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { useMe } from "@/lib/auth";
import type { OwnerStatus } from "@/lib/owner";

export const ownerKey = ["owner"] as const;

/** useOwner is GET /owner for any signed-in user (every 30 s; every 5 s while a code waits). */
export function useOwner() {
  const { data: me } = useMe();
  return useQuery({
    queryKey: ownerKey,
    queryFn: () => unwrap(api.GET("/owner")),
    enabled: !!me && !me.mfa_setup_required,
    refetchInterval: (q) => {
      const st = q.state.data as OwnerStatus | undefined;
      return st?.code?.state === "waiting" || st?.code?.state === "contacted" ? 5_000 : 30_000;
    },
    retry: false,
  });
}
