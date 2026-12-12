// What a test SMS will cost, as internal/sms/smpp.go Encode sends it: the
// GSM 7-bit alphabet in one message up to 160 septets, otherwise UCS-2,
// one message up to 70 UTF-16 units or parts of 67 with a header.

// TS 23.038 §6.2.1 default alphabet (0x1B, the escape, is not a character).
const basic =
  "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞ\u001bÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?" +
  "¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà";
// §6.2.1.1 extension table: two septets each.
const extension = "\f^{}\\[~]|€";

export interface SMSCost {
  encoding: "gsm7" | "ucs2";
  /** Septets (GSM) or UTF-16 code units (UCS-2). */
  units: number;
  parts: number;
  /** Characters the GSM alphabet lacks (why the text goes as UCS-2). */
  outside: string[];
}

export function smsCost(text: string): SMSCost {
  let septets = 0;
  const outside = new Set<string>();
  for (const ch of text) {
    if (ch !== "\u001b" && basic.includes(ch)) septets++;
    else if (extension.includes(ch)) septets += 2;
    else outside.add(ch);
  }
  if (outside.size === 0 && septets <= 160)
    return { encoding: "gsm7", units: septets, parts: text ? 1 : 0, outside: [] };
  const units = text.length; // JS strings are UTF-16
  if (units <= 70) return { encoding: "ucs2", units, parts: 1, outside: [...outside] };
  let parts = 0;
  for (let i = 0; i < units; parts++) {
    let n = Math.min(67, units - i);
    // Don't split a surrogate pair.
    const last = text.charCodeAt(i + n - 1);
    if (i + n < units && last >= 0xd800 && last < 0xdc00) n--;
    i += n;
  }
  return { encoding: "ucs2", units, parts, outside: [...outside] };
}
