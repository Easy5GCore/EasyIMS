/**
 * The Network page's list boxes (addresses, DNS servers, the firewall's
 * address sets, a custom rule's sources): one entry per line, typed into a
 * text box that edits a list in the draft.
 */

/** parseList reads a box's text as the list: one entry per line or per
 * comma, spaces trimmed, blank entries dropped. */
export function parseList(text: string): string[] {
  return text
    .split(/[\n,]+/)
    .map((x) => x.trim())
    .filter(Boolean);
}

/** listText is what a box shows for its list. While the typed text still
 * reads as the list it is kept as typed (a half-typed address, a new line
 * just started). When the list changed somewhere else (the firewall's "Use
 * the UE pool routes" link, Discard, a reload after Apply) the box shows the
 * list, one entry per line, so the box and what gets applied never differ. */
export function listText(typed: string, list: readonly string[]): string {
  const read = parseList(typed);
  const same =
    read.length === list.length && read.every((x, i) => x === list[i]);
  return same ? typed : list.join("\n");
}
