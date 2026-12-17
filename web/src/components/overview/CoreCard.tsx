// The Overview's "Packet core" card: radios connected, phones attached and
// data sessions, read from the core's own metrics (read-only), with the
// signals worth a look, for example a radio connected to the core whose
// cell is off air. Without a metrics endpoint it says how to turn it on.
import { Link } from "@tanstack/react-router";
import { RadioTower } from "lucide-react";
import { useCan } from "@/lib/auth";
import { Badge } from "@/components/ui";
import {
  SignalList,
  StatusFigures,
  useCoreStatus,
  worstTone,
} from "@/components/packetcore/CoreStatus";
import { SplitCard, drill } from "./parts";

export function CoreCard() {
  const can = useCan();
  const q = useCoreStatus(can("config.read"));
  if (!can("config.read") || q.isPending || q.error) return null;
  const s = q.data;
  const link = (
    <Link to="/packet-core" className={drill}>
      Packet core
    </Link>
  );
  if (!s.configured) {
    return (
      <SplitCard
        className="mb-4"
        icon={<RadioTower />}
        title="Packet core"
        link={link}
      >
        <p className="bg-surface px-4 py-3 text-[13px] text-fg-muted">
          Radios, phones and sessions aren't shown: no metrics endpoint is set
          for the core's MME or AMF. Set them on the{" "}
          <Link to="/packet-core" className="text-accent hover:underline">
            Packet core page
          </Link>
          .
        </p>
      </SplitCard>
    );
  }
  const tone = worstTone(s.signals);
  const attention = s.signals.filter((g) => g.level !== "ok");
  return (
    <SplitCard
      className="mb-4"
      icon={<RadioTower />}
      title="Packet core"
      badge={
        tone === "warn" || tone === "err" ? (
          <Badge tone={tone}>
            {attention.length === 1 ? "1 to look at" : `${attention.length} to look at`}
          </Badge>
        ) : undefined
      }
      link={link}
    >
      <StatusFigures s={s} className="grid-cols-2 xl:grid-cols-5" />
      {attention.length > 0 && (
        <div className="border-t border-line bg-surface px-4 py-3">
          <SignalList signals={attention} />
        </div>
      )}
    </SplitCard>
  );
}
