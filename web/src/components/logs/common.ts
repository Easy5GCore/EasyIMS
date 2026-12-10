import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";

/** Syslog priorities, most severe first. */
export const PRIORITIES = [
  { value: 0, short: "EMERG", label: "Emergency" },
  { value: 1, short: "ALERT", label: "Alert" },
  { value: 2, short: "CRIT", label: "Critical" },
  { value: 3, short: "ERR", label: "Error" },
  { value: 4, short: "WARN", label: "Warning" },
  { value: 5, short: "NOTICE", label: "Notice" },
  { value: 6, short: "INFO", label: "Info" },
  { value: 7, short: "DEBUG", label: "Debug" },
];

/** The log sources grouped by function. */
export function useLogFunctions() {
  return useQuery({
    queryKey: ["log-functions"],
    queryFn: () => unwrap(api.GET("/logs/functions")),
    staleTime: 60_000,
  });
}
