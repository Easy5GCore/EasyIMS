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

/** ringbackToneError is the problem with a tone zone when the network plays it. */
export function ringbackToneError(
  ringback: string | undefined,
  zone: string,
): string | undefined {
  if ((ringback ?? "network") !== "network") return undefined;
  if (toneZones.includes(zone)) return undefined;
  return "The network has no ringback tone for this zone: pick one from the list, or let each phone play its own";
}
