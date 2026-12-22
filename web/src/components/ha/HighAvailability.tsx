import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";

/** The role of this node and whether it is paired (public): the High availability page, the standby gate and the sidebar read it. */
export function useHARole() {
  return useQuery({
    queryKey: ["ha-role"],
    queryFn: () => unwrap(api.GET("/ha/role")),
    staleTime: 30_000,
  });
}
