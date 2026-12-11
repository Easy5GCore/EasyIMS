import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import {
  defaultSite,
  Roles,
  type Participant,
  type SiteInfo,
} from "@/lib/explain/roles";

/** The IMS site settings that name ports and peers; defaults until loaded. */
export function useSite(): SiteInfo {
  const q = useQuery({
    queryKey: ["ims", "site"],
    queryFn: () => unwrap(api.GET("/ims/site")),
    staleTime: 5 * 60_000,
    retry: false,
  });
  return useMemo(() => {
    const s = q.data?.site as Partial<SiteInfo> | undefined;
    if (!s) return defaultSite;
    return {
      pcscf: s.pcscf ?? defaultSite.pcscf,
      icscf: s.icscf ?? defaultSite.icscf,
      scscf: s.scscf ?? defaultSite.scscf,
      hss: s.hss ?? defaultSite.hss,
      n5: s.n5,
      rx: s.rx,
    };
  }, [q.data]);
}

/** Address → role for one flow. */
export function useRoles(parts: Participant[] | undefined): Roles {
  const site = useSite();
  return useMemo(() => new Roles(parts ?? [], site), [parts, site]);
}
