// P-CSCF UE access: the hash tables, variables and regexes of the access
// helpers (route UE_ON_NR, UE_ACCESS_FROM_MSG / _FROM_TREQ, UE_ACCESS_RECORD)
// and of Wi-Fi calling (ADR-0028: route WIFI_CALL_QOS, WIFI_POOL_CHECK).
// Sources: internal/ims/templates/kamailio_pcscf/kamailio_pcscf.cfg and
// route/register.cfg, internal/ims/access.go (how the GUI reads the
// records), TS 24.229 7.2A.4 and 7.2.15.
import type { NameDoc } from "./types.ts";

const P = "pcscf";
const WIFI_QOS = "Wi-Fi Calling → Call QoS → QoS for phones on Wi-Fi (site `wifi.qos`, off by default)";
const POOLS = "Network → Routes → UE pool routing, and the firewall's UE pools (rendered into the P-CSCF at the next IMS deployment)";

export const pcscfAccessNames: NameDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Hash tables                                                        */
  /* ---------------------------------------------------------------- */
  {
    type: "htable",
    name: "ue_access",
    component: P,
    summary: "The access each UE is on, by UE IP address: `0` = LTE (or another 3GPP access), `1` = NR (5G), `2` = Wi-Fi (an ePDG's tunnel).",
    details:
      "Written by route UE_ON_NR from the P-Access-Network-Info of a message from the UE (`3GPP-NR...` gives 1; a non-3GPP access, such as `IEEE-802.11...`, `3GPP-WLAN` or `untrusted-non-3GPP-VIRTUAL-EPC`, gives 2; any other value 0) and by route N5_EVENT when the PCF reports ACCESS_TYPE_CHANGE (ratType `NR` gives 1, `WLAN` 2, another RAT type 0). Read by UE_ON_NR when a message carries no P-Access-Network-Info, and compared there with the new access to log an access change. It decides whether a UE's media and signalling go to N5 directly instead of Rx (REGISTER, MO_reply, MT_reply and their in-dialog replies, N5_REG_SIGNALLING) and whether a Wi-Fi UE's calls get per-call QoS (WIFI_CALL_QOS); REG_AAR_REPLY reads it for its Wi-Fi hint. `autoexpire=UE_REGISTRATION_EXPIRES`; saved to the database table `htable` at shutdown and reloaded with the expiry at start (`dbmode=1`, `db_expires`), so a restart does not take a UE on NR or Wi-Fi for LTE.",
    values: {
      "0": "LTE, or another 3GPP access",
      "1": "NR (5G)",
      "2": "Wi-Fi (Wi-Fi calling through an ePDG)",
    },
    ref: "TS 24.229 7.2A.4",
  },
  {
    type: "htable",
    name: "ue_acc",
    component: P,
    summary:
      "Each registered UE's access as the GUI shows it, by UE IP address: `<lte|nr|wifi>|<updated>|<expires>|<transport>|<IMPU>|<Cellular-Network-Info>|<P-Access-Network-Info>` (times in Unix seconds).",
    details:
      "Written by route UE_ACCESS_RECORD on the 200 OK of every REGISTER (registration and re-registration, so an access change shows at once), with its own expiry (`$shtex`): the registration's granted time plus 60 s. Removed on the 200 OK of a de-registration. easyims-agent reads it with the `htable.dump` RPC (only this table and `wifi_bad_apn`) for the Subscribers page (access badge, Wi-Fi access point MAC from i-wlan-node-id, last cell from Cellular-Network-Info), the Overview's split of registered UEs by access and Health. `size=8;autoexpire=UE_REGISTRATION_EXPIRES`, memory only: after a restart it fills again as UEs re-register.",
    ref: "TS 24.229 7.2A.4, 7.2.15",
  },
  {
    type: "htable",
    name: "wifi_bad_apn",
    component: P,
    summary:
      "REGISTERs refused because they said Wi-Fi but came from outside the declared UE pools, by UE IP address: `<first>|<last>|<count>|<IMPU>|<P-Access-Network-Info>` (times in Unix seconds).",
    details:
      "Written by route WIFI_POOL_CHECK (only with WITH_WIFI_POOL_CHECK) each time it refuses a REGISTER from that address: the first time is kept, the last time and the count move. The sign of an ePDG that put the phone's session on another APN than `ims` (osmo-epdg keeps the first APN each IMSI attached with, such as `internet`, until it restarts). easyims-agent reads it for Health, the subscriber page and the Packet core page's check \"Phones on Wi-Fi register from the IMS pool\". `size=4;autoexpire=86400`: an entry is kept a day after it was last written, memory only.",
    setting: POOLS,
  },

  /* ---------------------------------------------------------------- */
  /* Route UE_ON_NR and its inputs                                      */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "pani",
    component: P,
    summary: "The P-Access-Network-Info of the UE's message (or of the request of the transaction, on the MO side), or empty when it carries none.",
    details:
      "Set by UE_ACCESS_FROM_MSG (`$hdr(P-Access-Network-Info)`) and UE_ACCESS_FROM_TREQ (`$T_req(...)`) and read by UE_ON_NR, which logs it with an access change; UE_ACCESS_RECORD keeps it as the last field of the `ue_acc` record. Route WIFI_POOL_CHECK sets it from the REGISTER itself and keeps it in the `wifi_bad_apn` record.",
    phrase: "the P-Access-Network-Info",
    values: { "": "the message carried no P-Access-Network-Info (the stored access in `ue_access` is used)" },
    ref: "TS 24.229 7.2A.4",
  },
  {
    type: "var",
    name: "ue_acc",
    component: P,
    summary: "The UE's access, the main output of route UE_ON_NR: 0 LTE (or another 3GPP access), 1 NR, 2 Wi-Fi.",
    details:
      "From the message's P-Access-Network-Info when it has one (then stored in `ue_access`), else from `ue_access`, else 0. Read by WIFI_CALL_QOS (2: the Wi-Fi calling QoS policy applies), and turned by UE_ON_NR into `$var(ue_acc_name)` and `$var(ue_nr)`.",
    phrase: "the UE's access",
    values: {
      "0": "LTE, or another 3GPP access (or not known)",
      "1": "NR (5G): N5 for its QoS",
      "2": "Wi-Fi: an ePDG's tunnel (Wi-Fi calling)",
    },
    ref: "TS 24.229 7.2A.4",
  },
  {
    type: "var",
    name: "ue_acc_name",
    component: P,
    summary: "The UE's access as a word, from route UE_ON_NR: `lte`, `nr` or `wifi`; the first field of the `ue_acc` record the GUI reads.",
    phrase: "the UE's access",
    values: { lte: "LTE or another 3GPP access", nr: "NR (5G)", wifi: "Wi-Fi calling" },
  },
  {
    type: "var",
    name: "ue_acc_was",
    component: P,
    summary: "The access stored in `ue_access` before this message (0 LTE, 1 NR, 2 Wi-Fi), when it differs from the new one: only logged (\"changed access from X to Y\").",
    details:
      "A phone that moves between LTE, NR and Wi-Fi re-registers over its new access with a new P-Access-Network-Info (GSMA IR.51 2.2.1, IR.92); UE_ON_NR logs the change once, at the first message that shows it.",
    values: { "0": "it was on LTE", "1": "it was on NR", "2": "it was on Wi-Fi" },
  },
  {
    type: "var",
    name: "ue_nr",
    component: P,
    summary: "Whether the UE is on NR (5G): 1 on NR, 0 otherwise (LTE, Wi-Fi, unknown). Set by route UE_ON_NR from `$var(ue_acc)`.",
    details:
      "A UE on NR has no PCRF session, so the REGISTER skips the Rx subscription and the call replies go to N5 straight away instead of Rx. A UE on Wi-Fi is 0 here: its S2b session at the PGW has a Gx session like LTE's, so Rx is tried first.",
    phrase: "the UE is on NR",
    values: { "1": "the UE is on NR (5G): use N5", "0": "not on NR, or unknown: use Rx" },
  },

  /* ---------------------------------------------------------------- */
  /* Route WIFI_CALL_QOS                                                */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "wifi_noqos",
    component: P,
    summary: "The output of route WIFI_CALL_QOS: 1 when this call leg gets no per-call QoS because the UE is on Wi-Fi and Wi-Fi calling QoS is off.",
    details:
      "MO_reply, MO_indialog_reply, MT_reply and MT_indialog_reply test it after keeping the call's tags: 1 ends the reply route there (`exit`), before Rx and N5, and the reply goes on to the UE; the call's media stays on the default bearer of the ePDG's session. Always 0 with WITH_WIFI_QOS.",
    phrase: "this leg gets no per-call QoS",
    values: {
      "1": "UE on Wi-Fi with Wi-Fi calling QoS off: no Rx/N5 for this call",
      "0": "the usual QoS: Rx, then N5 (cellular UE, or Wi-Fi calling QoS same as cellular)",
    },
    setting: WIFI_QOS,
  },

  /* ---------------------------------------------------------------- */
  /* Route UE_ACCESS_RECORD                                             */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "uar_ip",
    component: P,
    summary: "The UE's address in route UE_ACCESS_RECORD: the source of the REGISTER the 200 OK answers (`$T_req($si)`), the key of its `ue_acc` record.",
  },
  {
    type: "var",
    name: "uar_exp",
    component: P,
    summary:
      "How long the UE's `ue_acc` record lives, in seconds: the expiry the 200 OK grants (`$expires(max)`), else the one the REGISTER asked for, else UE_REGISTRATION_EXPIRES; plus 60, so a refresh that arrives late does not lose the record.",
    phrase: "the registration expiry",
    values: { "0": "no expiry found in that message (absent or 0): try the next source" },
  },
  {
    type: "var",
    name: "uar_until",
    component: P,
    summary: "When the UE's `ue_acc` record expires, in Unix seconds (`$Ts` + `$var(uar_exp)`): its `<expires>` field, which the GUI shows.",
  },
  {
    type: "var",
    name: "uar_cni",
    component: P,
    summary:
      "The REGISTER's Cellular-Network-Info (the last cell a UE on Wi-Fi saw, with its cell-info-age), with any `|` turned into `/`, or empty: the sixth field of the `ue_acc` record.",
    values: { "": "the REGISTER has no Cellular-Network-Info (a cellular UE, or a Wi-Fi UE that sent none)" },
    ref: "TS 24.229 7.2.15",
  },

  /* ---------------------------------------------------------------- */
  /* Route WIFI_POOL_CHECK                                              */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "wba_n",
    component: P,
    summary: "How many REGISTERs from this address route WIFI_POOL_CHECK has refused, this one included: 1, or the stored count (field 2 of the `wifi_bad_apn` record) plus 1.",
    setting: POOLS,
  },
  {
    type: "var",
    name: "wba_first",
    component: P,
    summary: "When route WIFI_POOL_CHECK first refused a REGISTER from this address, in Unix seconds: now (`$Ts`), or the stored first time (field 0 of the `wifi_bad_apn` record).",
    setting: POOLS,
  },
  {
    type: "var",
    name: "wba_prev",
    component: P,
    summary: "The address's previous `wifi_bad_apn` record (`<first>|<last>|<count>|<IMPU>|<P-Access-Network-Info>`), read to keep its first time and add to its count.",
    setting: POOLS,
  },

  /* ---------------------------------------------------------------- */
  /* Regexes                                                            */
  /* ---------------------------------------------------------------- */
  {
    type: "regex",
    name: "^[ ]*3GPP-NR",
    component: P,
    summary:
      "Matches a P-Access-Network-Info whose first access type, after any spaces, starts with `3GPP-NR` (3GPP-NR-FDD, 3GPP-NR-TDD, 3GPP-NR-U-FDD...; case-insensitive): the UE is on NR (5G).",
    ref: "TS 24.229 7.2A.4",
  },
  {
    type: "regex",
    name: "^[ ]*(IEEE-802[.]|3GPP-WLAN|3GPP-GAN|untrusted-non-3GPP|trusted-non-3GPP|VIRTUAL-no-PS|WLAN-no-PS|xDSL|ADSL|RADSL|SDSL|HDSL|G[.]SHDSL|VDSL|IDSL|DOCSIS|GPON|XGPON|DVB-RCS|3GPP2-)",
    component: P,
    summary:
      "Matches a P-Access-Network-Info whose first value, after any spaces, is a non-3GPP access, which EasyIMS counts as Wi-Fi (case-insensitive; `[.]` is a literal dot, `^[ ]*` allows leading spaces, `|` separates the alternatives). " +
      "Wi-Fi: `IEEE-802[.]` is the access type IEEE-802.11 and its variants (11a, b, g, n, ac, ax, be...) and also wired Ethernet, IEEE-802.3 and its variants. " +
      "Access classes, used in a network-provided value: `3GPP-WLAN` (a WLAN access), `3GPP-GAN` (Generic Access Network, voice over Wi-Fi), `untrusted-non-3GPP` (also `untrusted-non-3GPP-VIRTUAL-EPC`, a UE behind an ePDG), `trusted-non-3GPP` (also its `-VIRTUAL-EPC` form, a trusted WLAN), `VIRTUAL-no-PS` and `WLAN-no-PS` (a non-3GPP access without packet-switched 3GPP service). " +
      "Other non-3GPP access types: DSL (`xDSL`, `ADSL` with ADSL2 and ADSL2+, `RADSL`, `SDSL`, `HDSL` with HDSL2, `G[.]SHDSL`, `VDSL`, `IDSL`), cable (`DOCSIS`), fibre (`GPON`, `XGPON` for XGPON1), satellite broadband (`DVB-RCS` for DVB-RCS2) and CDMA networks (`3GPP2-`: 3GPP2-1X, 3GPP2-1X-HRPD, 3GPP2-UMB...).",
    details:
      "A UE on Wi-Fi calling sends `IEEE-802.11` (or a variant) with `i-wlan-node-id=<AP MAC>` when it knows the access point, and often a Cellular-Network-Info with the last cell it saw. The others reach the IMS outside the 3GPP radio too (through an ePDG or a trusted gateway), so they are treated the same: no per-call QoS unless Wi-Fi calling QoS is on, and only from a declared UE pool. " +
      "The same match classifies the UE in route UE_ON_NR and picks the REGISTERs route WIFI_POOL_CHECK checks. The list is internal/ims `PANIWiFiPrefixes`, which the SIP trace classifies with too (its VoWiFi filter and badges), so the trace, the subscriber badges and the Overview's counts agree.",
    ref: "TS 24.229 7.2A.4.2, 7.2A.4.3; RFC 7315; RFC 7913",
  },
];
