// The SIP trace's access words: the Access filter and column, the badges
// ("VoNR → VoWiFi") and where a ladder column's access comes from. The
// server classifies P-Access-Network-Info with internal/ims ParsePANI, the
// same rule as the P-CSCF's route UE_ON_NR (internal/tracing/access.go).
import type { Entry } from "../types.ts";

const SRC = "TS 24.229 §7.2A.4; EasyIMS internal/tracing/access.go";
const VO = "Vo(?:LTE|NR|WiFi)";

export const accessEntries: Entry[] = [
  {
    id: "access.filter",
    kind: "access",
    match: ["Access", "access"],
    title: "Access: which radio the dialog's UEs used",
    text:
      "VoLTE (LTE), VoNR (5G NR) or VoWiFi (Wi-Fi or another non-3GPP access), read from the P-Access-Network-Info header the UEs put in their SIP. " +
      "Only the UE-facing messages count: the PSTN gateway, the SMSC and the CSCFs add nothing, and an MGCF's GSTN value names no UE. " +
      "A UE that sends no header in a dialog (many answer calls without it) is on what it said before, normally in its REGISTER, as the P-CSCF remembers it. " +
      "The filter keeps the dialogs with a UE on any of the chosen accesses, on either side, so a call from Wi-Fi to NR is found under VoWiFi and under VoNR; with none chosen, every dialog is shown. " +
      "It is applied by the server, together with the other filters.",
    source: SRC,
  },
  {
    id: "access.lte",
    kind: "access",
    match: ["lte", "VoLTE"],
    title: "VoLTE: voice over LTE",
    text:
      "The UE is on LTE (4G, E-UTRAN): its P-Access-Network-Info starts with 3GPP-E-UTRAN (FDD or TDD). " +
      "Other 3GPP radios, such as 3G UTRAN or LTE through a satellite, count with LTE too, as in the P-CSCF, which then asks the PCRF over Rx for the call's QoS.",
    source: SRC,
  },
  {
    id: "access.nr",
    kind: "access",
    match: ["nr", "VoNR"],
    title: "VoNR: voice over 5G NR",
    text:
      "The UE is on 5G New Radio: its P-Access-Network-Info starts with 3GPP-NR (FDD, TDD, NR-U, satellite, RedCap...). " +
      "With N5 enabled the P-CSCF asks the 5G core's PCF for the call's QoS rather than the PCRF.",
    source: SRC,
  },
  {
    id: "access.wifi",
    kind: "access",
    match: ["wifi", "VoWiFi", "Wi-Fi"],
    title: "VoWiFi: voice over Wi-Fi",
    text:
      "The UE is on Wi-Fi calling, through the ePDG's IPsec tunnel: its P-Access-Network-Info is IEEE-802.11 (or a variant), 3GPP-WLAN, untrusted-non-3GPP-VIRTUAL-EPC, or another non-3GPP access (wired, DSL, cable, fibre, satellite broadband, 3GPP2), which EasyIMS counts the same way. " +
      "The P-CSCF applies the Wi-Fi calling QoS policy and refuses a Wi-Fi REGISTER from outside the declared UE pools.",
    source: SRC + "; EasyIMS ADR-0028",
  },
  {
    id: "access.mixed",
    kind: "access",
    match: new RegExp(
      `^(?<mo>${VO}(?: \\+ ${VO})*) → (?<mt>${VO}(?: \\+ ${VO})*)$`,
    ),
    title: "{mo} → {mt}: the two sides on different accesses",
    text:
      "Left of the arrow is the originating side (MO: the caller, the SMS sender, the subscriber), right of it the terminating side (MT: the called party, the recipient, the notifier). " +
      "The originating UE is on {mo}, the terminating one on {mt}; a + joins the accesses of one side that changed during the dialog. " +
      "The dialog matches each of them in the Access filter. The ladder shows each UE's own access under its column.",
    source: SRC,
  },
  {
    id: "access.several",
    kind: "access",
    match: new RegExp(`^(?<list>${VO}(?: \\+ ${VO})+)$`),
    title: "{list}: one side on several accesses",
    text:
      "The same side said different accesses during the dialog, joined by +: the phone moved between LTE, NR and Wi-Fi (a re-REGISTER over the new access, or a handover during the call), or both sides are on these accesses. " +
      "The dialog matches each of them in the Access filter.",
    source: SRC,
  },
  {
    id: "access.none",
    kind: "access",
    match: ["—", "none"],
    title: "No access known",
    text:
      "No UE in this dialog said its access and none had said it before: the dialog is between network functions (the PSTN gateway, the SMSC, the TAS), its UE-facing messages were not traced, or the UE sends no P-Access-Network-Info at all. " +
      "It matches no access in the Access filter.",
    source: SRC,
  },
  {
    id: "access.from.dialog",
    kind: "access",
    match: ["dialog", "from this dialog"],
    title: "Said in this dialog",
    text: "The UE's own messages in this dialog carry P-Access-Network-Info, or its side's do (an answer from the same UE through the P-CSCF), and that is the access shown.",
    source: SRC,
  },
  {
    id: "access.from.earlier",
    kind: "access",
    match: ["earlier", "from its earlier messages"],
    title: "Said earlier, normally in its REGISTER",
    text:
      "The UE sent no P-Access-Network-Info in this dialog (phones often leave it out of their answers), so the access shown is the last one its address said before the dialog, normally in its REGISTER. " +
      "The P-CSCF classifies the UE the same way (htable ue_access, route UE_ON_NR). The ladder draws it with a dashed outline.",
    source: SRC + "; EasyIMS kamailio_pcscf.cfg route[UE_ON_NR]",
  },
];
