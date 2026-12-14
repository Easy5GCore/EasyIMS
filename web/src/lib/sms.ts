// What an SMS will cost, as internal/sms/segment.go EncodeText sends it:
// GSM 7-bit alphabet in one message up to 160 septets or parts of 153
// (an escaped character is never split), otherwise UCS-2, one message up
// to 70 UTF-16 units or parts of 67 (a surrogate pair is never split).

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
  /** Units one message holds: 160 or 153, 70 or 67. */
  perPart: number;
  /** Units left in the last message. */
  remaining: number;
  /** Characters the GSM alphabet lacks (why the text goes as UCS-2). */
  outside: string[];
}

export const maxSMSParts = 10;

export function smsCost(text: string): SMSCost {
  const sept: number[] = []; // each character's septets (1 or 2)
  const outside = new Set<string>();
  for (const ch of text) {
    if (ch !== "\u001b" && basic.includes(ch)) sept.push(1);
    else if (extension.includes(ch)) sept.push(2);
    else outside.add(ch);
  }
  if (outside.size === 0) {
    const n = sept.reduce((a, b) => a + b, 0);
    if (n <= 160) return { encoding: "gsm7", units: n, parts: text ? 1 : 0, perPart: 160, remaining: 160 - n, outside: [] };
    let parts = 1;
    let used = 0;
    for (const w of sept) {
      if (used + w > 153) {
        parts++;
        used = 0;
      }
      used += w;
    }
    return { encoding: "gsm7", units: n, parts, perPart: 153, remaining: 153 - used, outside: [] };
  }
  const units = text.length; // JS strings are UTF-16
  if (units <= 70) return { encoding: "ucs2", units, parts: 1, perPart: 70, remaining: 70 - units, outside: [...outside] };
  let parts = 0;
  let last = 0;
  for (let i = 0; i < units; parts++) {
    let n = Math.min(67, units - i);
    // Don't split a surrogate pair.
    const c = text.charCodeAt(i + n - 1);
    if (i + n < units && c >= 0xd800 && c < 0xdc00) n--;
    i += n;
    last = n;
  }
  return { encoding: "ucs2", units, parts, perPart: 67, remaining: 67 - last, outside: [...outside] };
}
