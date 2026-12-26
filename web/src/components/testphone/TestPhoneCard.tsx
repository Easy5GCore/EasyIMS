// The test phone's state as one card, for the Overview and the Health page
// ("Test call OK 2 min ago"). Shown only to those who may read it, and only
// once the test phone has been switched on at least once.
import { Link } from "@tanstack/react-router";
import { PhoneCall } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { Badge, Card, CardHeader } from "@/components/ui";
import { firstFailed, headline, ms, stateLabel, stateTone } from "@/lib/testphone";
import { useLiveQuery } from "@/lib/live";

export function useTestPhone(enabled = true) {
  const can = useCan();
  return useLiveQuery({
    topic: "status:testphone",
    queryKey: ["testphone"],
    queryFn: () => unwrap(api.GET("/testphone")),
    enabled: enabled && can("testphone.read"),
    refetchInterval: 5000,
  });
}

export function TestPhoneCard({ className }: { className?: string }) {
  const q = useTestPhone();
  const st = q.data;
  // Off and never run: nothing to report, the page explains it.
  if (!st || (st.state === "disabled" && !st.last)) return null;
  const failed = st.last ? firstFailed(st.last) : undefined;
  return (
    <Card className={className}>
      <CardHeader
        title="Test phone"
        description="Two synthetic lines register, call each other through the P-CSCF and the media proxy, and hang up."
        actions={
          <Link to="/testphone" className="text-[12.5px] text-accent hover:underline">
            Details
          </Link>
        }
      />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
        <PhoneCall className="size-4 text-fg-subtle" />
        <Badge tone={stateTone(st.state)}>{stateLabel(st.state)}</Badge>
        <span className="text-[13px]">{headline(st)}</span>
        {st.last && st.state !== "failing" && (
          <span className="text-[12px] text-fg-muted">
            last run took {ms(st.last.duration_ms)} · {st.ok_24h}/{st.runs_24h} passed in 24 h
          </span>
        )}
      </div>
      {st.state === "failing" && failed && (
        <p className="border-t border-line px-4 py-2.5 text-[12.5px] text-err">
          {failed.label}: {failed.detail}
        </p>
      )}
    </Card>
  );
}
