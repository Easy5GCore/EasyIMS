// What a GUI de-registration did, in words. The HSS and the S-CSCF can
// disagree (after a database failure or restore): the result says what
// each had and what was cleared (internal/subscribers/deregister.go).

export interface DeregisterOutcome {
  mode: "reregister" | "block";
  was_registered: boolean;
  sent_to: string;
  scscf_checked: boolean;
  scscf_registered: boolean;
  scscf_ended: string[] | null;
  scscf_contacts: number;
  scscf_error?: string;
}

export interface DeregisterSummary {
  /** warn: nothing could be ended, or only half of it. */
  tone: "info" | "warn";
  /** Something was ended (the page then follows the phone). */
  acted: boolean;
  text: string;
}

function plural(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`;
}

/** deregisterSummary says what each side had and what was done. */
export function deregisterSummary(r: DeregisterOutcome): DeregisterSummary {
  const ended = r.scscf_ended ?? [];
  const block = r.mode === "block";
  const after = block
    ? "it registers again and is refused, as the subscriber is disabled"
    : "it registers again";
  if (ended.length > 0) {
    const hss = r.was_registered
      ? "The HSS's S-CSCF is not connected, so no Registration-Termination-Request could reach it"
      : "The HSS had no S-CSCF recorded for the subscriber";
    return {
      tone: "info",
      acted: true,
      text: `${hss}, but the S-CSCF still held the phone. EasyIMS ended that registration at the S-CSCF directly (${plural(r.scscf_contacts, "binding", "bindings")} of ${ended.join(", ")}): the phone's reg-event NOTIFY says deactivated, and ${after}.`,
    };
  }
  if (r.sent_to) {
    const scscf =
      r.scscf_checked && !r.scscf_registered
        ? " The S-CSCF held no registration of the subscriber: the HSS's record was out of date and is cleared."
        : "";
    return {
      tone: "info",
      acted: r.scscf_registered || !r.scscf_checked,
      text: scscf.trim(),
    };
  }
  if (r.scscf_error) {
    return {
      tone: "warn",
      acted: false,
      text: r.was_registered
        ? `The HSS had an S-CSCF recorded but it is not connected, so no Registration-Termination-Request was sent; the HSS's record is cleared. ${r.scscf_error}.`
        : `The HSS had no S-CSCF recorded (nothing to clear there). ${r.scscf_error}, so whether a phone is still registered there is not known.`,
    };
  }
  if (r.was_registered) {
    return {
      tone: "warn",
      acted: false,
      text: "The HSS had an S-CSCF recorded but it is not connected, and the S-CSCF holds no registration of the subscriber: the HSS's record is cleared, nothing else was sent.",
    };
  }
  return {
    tone: "warn",
    acted: false,
    text: r.scscf_checked
      ? "Neither the HSS nor the S-CSCF had the subscriber registered: nothing was sent."
      : "The subscriber was not registered at the HSS: nothing was sent.",
  };
}
