import { withBase } from './env.ts'
// Ringback between phones: which tone zones the network can play. The list
// is the "ring" definitions of Asterisk's stock indications.conf, the same
// as internal/tones in the server (a test keeps the two in step).

export const toneZones = [
  "us",
  "uk",
  "au",
  "at",
  "be",
  "br",
  "bg",
  "ch",
  "cl",
  "cn",
  "cz",
  "de",
  "dk",
  "ee",
  "es",
  "fi",
  "fr",
  "gr",
  "hu",
  "il",
  "in",
  "it",
  "jp",
  "lt",
  "mx",
  "my",
  "nl",
  "no",
  "nz",
  "ph",
  "pl",
  "pt",
  "ru",
  "se",
  "sg",
  "th",
  "tw",
  "ve",
  "za",
];

export type Ringback = "network" | "phone";

/** RingbackProfile is one entry of the ringback tone list the server sends. */
export type RingbackProfile = {
  id: string;
  label: string;
  description: string;
};

/** ringbackToneLabel is a list entry's text: the name and its cadence. */
export function ringbackToneLabel(p: RingbackProfile): string {
  return `${p.label} (${p.description})`;
}

/** ringbackSampleId is what the Listen button plays: the chosen tone, else the tone zone's. */
export function ringbackSampleId(tone: string | undefined, zone: string) {
  return tone || zone;
}

/** ringbackSampleURL is the endpoint that renders a few seconds of a tone. */
export function ringbackSampleURL(id: string): string {
  return withBase(`/api/v1/pstn/ringback-tones/${encodeURIComponent(id)}/sample`);
}

/** ringbackToneError is the problem with a tone zone when the network plays it. */
export function ringbackToneError(
  ringback: string | undefined,
  zone: string,
  tone?: string,
): string | undefined {
  if ((ringback ?? "network") !== "network") return undefined;
  if (tone) return undefined; // the chosen tone does not depend on the zone
  if (toneZones.includes(zone)) return undefined;
  return "The network has no ringback tone for this zone: pick one from the list, or let each phone play its own";
}
