// P-CSCF UE access: the hash tables, variables and regexes of the access
// helpers (route UE_ON_NR, UE_ACCESS_FROM_MSG / _FROM_TREQ, UE_ACCESS_RECORD),
// of the access record's lifecycle and the packet core's access reports
// (UE_ACCESS_FACT, UE_ACCESS_REC_SPLIT / _JOIN, UE_ACCESS_FORGET,
// UE_ACCESS_POLICY, UE_ACC_SAVE, UE_ACCESS_RECONCILE, the usrloc and ims_qos
// event routes of patches 0029 and 0030) and of Wi-Fi calling (ADR-0028:
// route WIFI_CALL_QOS, WIFI_POOL_CHECK).
// Sources: internal/ims/templates/kamailio_pcscf/kamailio_pcscf.cfg and
// route/register.cfg, internal/ims/access.go (how the GUI reads the
// records), TS 24.229 7.2A.4 and 7.2.15.
import type { NameDoc } from "./types.ts";

const P = "pcscf";
const WIFI_QOS =
  "Wi-Fi Calling → Call QoS → QoS for phones on Wi-Fi (site `wifi.qos`, off by default)";
const POOLS =
  "Network → Routes → UE pool routing, and the firewall's UE pools (rendered into the P-CSCF at the next IMS deployment)";

export const pcscfAccessNames: NameDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Hash tables                                                        */
  /* ---------------------------------------------------------------- */
  {
    type: "htable",
    name: "ue_access",
    component: P,
    summary:
      "The access each UE is on, by UE IP address: `0` = LTE (or another 3GPP access), `1` = NR (5G), `2` = Wi-Fi (an ePDG's tunnel).",
    details:
      "Written by route UE_ACCESS_FACT, the newer fact winning: from the P-Access-Network-Info of a message from the UE (route UE_ON_NR: `3GPP-NR...` gives 1; a non-3GPP access, such as `IEEE-802.11...`, `3GPP-WLAN` or `untrusted-non-3GPP-VIRTUAL-EPC`, gives 2; any other value 0), dated when the UE sent it, and from the packet core's reports (route UE_ACCESS_POLICY: an Rx RAR's RAT-Type or IP-CAN-Type, an N5 ACCESS_TYPE_CHANGE's accessType and ratType), dated when they arrive. Read by UE_ON_NR for every message. It decides whether a UE's media and signalling go to N5 directly instead of Rx (REGISTER, MO_reply, MT_reply and their in-dialog replies, N5_REG_SIGNALLING) and whether a Wi-Fi UE's calls get per-call QoS (WIFI_CALL_QOS); REG_AAR_REPLY reads it for its Wi-Fi hint. Removed with the UE's last registered contact (route UE_ACCESS_FORGET). Lives as long as the registration (`$shtex` at each 200 OK; `autoexpire=UE_REGISTRATION_EXPIRES` before); saved to the database table `htable` every 15 s when it changed (route UE_ACC_SAVE) and at shutdown, reloaded with the expiry at start (`dbmode=1`, `db_expires`), so a restart does not take a UE on NR or Wi-Fi for LTE; route UE_ACCESS_RECONCILE then drops the entries of UEs no longer registered.",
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
      "Each registered UE's access record as the GUI shows it, by UE IP address: " +
      "`2|<access>|<source>|<confirmed>|<changed>|<registered>|<expires>|<transport>|<IMPU>|<SIP at>|<policy source>|<policy at>|<policy access>|<IP-CAN type or accessType>|<RAT type>|<access gateway>|<ULI>|<Cellular-Network-Info>|<P-Access-Network-Info>`" +
      " (nineteen fields, times in Unix seconds).",
    details:
      "Made by route UE_ACCESS_RECORD on the 200 OK of a REGISTER and refreshed at every re-registration (registered time, expiry, transport, IMPU, Cellular-Network-Info), with its own expiry (`$shtex`): the registration's granted time plus 60 s. Every newer fact about the access updates it at once (route UE_ACCESS_FACT): the access, its source (`sip`, `rx`, `n5`, or `none` for a UE that never sent P-Access-Network-Info), when it was last confirmed and last changed; a packet core report also fills the policy fields (`rx` or `n5`, when, the access it names, the IP-CAN-Type number or N5 accessType, the RAT-Type number or N5 ratType, the access gateway address, the 3GPP-User-Location-Info in hex). Fields are read with `{s.select,N,|}` (route UE_ACCESS_REC_SPLIT) and written back whole (route UE_ACCESS_REC_JOIN); any `|` inside a header becomes `/`. Removed in the same step as the UE's last registered contact, whatever removed it (event_route[pcscf:contact-removed], route UE_ACCESS_FORGET). easyims-agent reads it with the `htable.dump` RPC (only this table and `wifi_bad_apn`) for the Subscribers page and the Wi-Fi Calling page (access badge, source, last confirmed, the packet core's report, Wi-Fi access point MAC from i-wlan-node-id, last cell from Cellular-Network-Info), the Overview's split of registered UEs by access and Health (UEs with a packet core report against SIP only). `size=8;autoexpire=UE_REGISTRATION_EXPIRES`; saved to its own database table `ue_acc` every 15 s when it changed (route UE_ACC_SAVE) and at shutdown, reloaded at start (`dbmode=1`), then reconciled with `pcscf_location` (route UE_ACCESS_RECONCILE).",
    ref: "TS 24.229 7.2A.4, 7.2.15",
  },
  {
    type: "htable",
    name: "ue_dev",
    component: P,
    summary:
      "The device behind each registered UE, by UE IP address: the User-Agent of its last REGISTER, as sent.",
    details:
      "Written by route UE_ACCESS_RECORD on the 200 OK of a REGISTER, only when the REGISTER carried a User-Agent (`$T_req($hdr(User-Agent))`), with the registration's expiry (`$shtex`) so it goes when the UE's other records go; removed with them by route UE_ACCESS_FORGET (`sht_rm`). Not saved to the database: easyims-api reads it with the `htable.dump` RPC (only this table, `ue_acc`, `ue_access` and `wifi_bad_apn`), names the vendor, model and operating system from it, and keeps the last device it saw for each identity in its own database, so the GUI can still show the device (with when it was last seen) after the phone left. `size=8;autoexpire=UE_REGISTRATION_EXPIRES`. Only the User-Agent is read here; the IMEI's TAC is in `ue_imei`.",
    ref: "RFC 3261 20.41",
  },
  {
    type: "htable",
    name: "ue_imei",
    component: P,
    summary:
      "The IMEI's TAC (the first 8 digits, which name the phone's model) of each registered UE, by UE IP address, read from the `+sip.instance` of its REGISTER's Contact.",
    details:
      "Written by route UE_ACCESS_RECORD on the 200 OK of a REGISTER, only when the first Contact carried `+sip.instance=\"<urn:gsma:imei:TAC-SNR-CD>\"` (TS 23.003: the IMEI as TAC 8 digits, serial 6, check digit): the TAC is cut out with `{re.subst}` and kept with the registration's expiry (`$shtex`); removed with the UE's other records by route UE_ACCESS_FORGET (`sht_rm`). Only the TAC is kept, never the serial number. Not saved to the database: easyims-api reads it with the `htable.dump` RPC, keeps the last TAC of each identity beside its device, and reports it with the device name to a linked EasyOpen5GS, so that every SIM in the same phone model shows the model there. `size=8;autoexpire=UE_REGISTRATION_EXPIRES`.",
    ref: "TS 23.003 6.2, RFC 5626 4.1",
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
    summary:
      "The P-Access-Network-Info of the UE's message (or of the request of the transaction, on the MO side), or empty when it carries none.",
    details:
      "Set by UE_ACCESS_FROM_MSG (`$hdr(P-Access-Network-Info)`) and UE_ACCESS_FROM_TREQ (`$T_req(...)`) and read by UE_ON_NR, which logs it with an access change; UE_ACCESS_RECORD keeps it as the last field of the `ue_acc` record. Route WIFI_POOL_CHECK sets it from the REGISTER itself and keeps it in the `wifi_bad_apn` record.",
    phrase: "the P-Access-Network-Info",
    values: {
      "": "the message carried no P-Access-Network-Info (the stored access in `ue_access` is used)",
    },
    ref: "TS 24.229 7.2A.4",
  },
  {
    type: "var",
    name: "ue_acc",
    component: P,
    summary:
      "The UE's access, the main output of route UE_ON_NR: 0 LTE (or another 3GPP access), 1 NR, 2 Wi-Fi.",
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
    summary:
      "The UE's access as a word, from route UE_ON_NR: `lte`, `nr` or `wifi`; the first field of the `ue_acc` record the GUI reads.",
    phrase: "the UE's access",
    values: {
      lte: "LTE or another 3GPP access",
      nr: "NR (5G)",
      wifi: "Wi-Fi calling",
    },
  },
  {
    type: "var",
    name: "ue_acc_was",
    component: P,
    summary:
      'The access stored in `ue_access` before this message (0 LTE, 1 NR, 2 Wi-Fi), when it differs from the new one: only logged ("changed access from X to Y").',
    details:
      "A phone that moves between LTE, NR and Wi-Fi re-registers over its new access with a new P-Access-Network-Info (GSMA IR.51 2.2.1, IR.92); UE_ON_NR logs the change once, at the first message that shows it.",
    values: {
      "0": "it was on LTE",
      "1": "it was on NR",
      "2": "it was on Wi-Fi",
    },
  },
  {
    type: "var",
    name: "ue_nr",
    component: P,
    summary:
      "Whether the UE is on NR (5G): 1 on NR, 0 otherwise (LTE, Wi-Fi, unknown). Set by route UE_ON_NR from `$var(ue_acc)`.",
    details:
      "A UE on NR has no PCRF session, so the REGISTER skips the Rx subscription and the call replies go to N5 straight away instead of Rx. A UE on Wi-Fi is 0 here: its S2b session at the PGW has a Gx session like LTE's, so Rx is tried first.",
    phrase: "the UE is on NR",
    values: {
      "1": "the UE is on NR (5G): use N5",
      "0": "not on NR, or unknown: use Rx",
    },
  },

  /* ---------------------------------------------------------------- */
  /* Route WIFI_CALL_QOS                                                */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "wifi_noqos",
    component: P,
    summary:
      "The output of route WIFI_CALL_QOS: 1 when this call leg gets no per-call QoS because the UE is on Wi-Fi and Wi-Fi calling QoS is off.",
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
    summary:
      "The UE's address in route UE_ACCESS_RECORD: the source of the REGISTER the 200 OK answers (`$T_req($si)`), the key of its `ue_acc` record.",
  },
  {
    type: "var",
    name: "uar_exp",
    component: P,
    summary:
      "How long the UE's `ue_acc` record lives, in seconds: the expiry the 200 OK grants (`$expires(max)`), else the one the REGISTER asked for, else UE_REGISTRATION_EXPIRES; plus 60, so a refresh that arrives late does not lose the record.",
    phrase: "the registration expiry",
    values: {
      "0": "no expiry found in that message (absent or 0): try the next source",
    },
  },
  {
    type: "var",
    name: "uar_until",
    component: P,
    summary:
      "When the UE's `ue_acc` record expires, in Unix seconds (`$Ts` + `$var(uar_exp)`): its `<expires>` field, which the GUI shows.",
  },
  {
    type: "var",
    name: "uar_cni",
    component: P,
    summary:
      "The REGISTER's Cellular-Network-Info (the last cell a UE on Wi-Fi saw, with its cell-info-age), with any `|` turned into `/`, or empty: the sixth field of the `ue_acc` record.",
    values: {
      "": "the REGISTER has no Cellular-Network-Info (a cellular UE, or a Wi-Fi UE that sent none)",
    },
    ref: "TS 24.229 7.2.15",
  },

  {
    type: "var",
    name: "uar_ct",
    component: P,
    summary:
      "The REGISTER's first Contact header as sent (`$T_req($hdr(Contact))`), read for the `+sip.instance` that carries the phone's IMEI; empty when it has none.",
    values: {
      "": "the REGISTER has no Contact header",
    },
    ref: "RFC 5626 4.1",
  },
  {
    type: "var",
    name: "uar_tac",
    component: P,
    summary:
      "The 8 digits after `urn:gsma:imei:` in the Contact: the IMEI's Type Allocation Code, stored in `ue_imei`. Anything that is not exactly 8 digits is dropped.",
    ref: "TS 23.003 6.2",
  },
  {
    type: "regex",
    name: "urn:gsma:imei:[0-9]{8}",
    component: P,
    summary:
      "Matches a Contact that carries the phone's IMEI in `+sip.instance` (`urn:gsma:imei:` followed by at least 8 digits; `[0-9]{8}` is eight digits, POSIX extended regex).",
    ref: "TS 24.229 7.2A.4, RFC 5626 4.1",
  },
  {
    type: "regex",
    name: "/^.*urn:gsma:imei:([0-9]{8}).*$/\\1/",
    component: P,
    summary:
      "Keeps only the 8 digits after `urn:gsma:imei:` (the TAC) of the whole Contact value: `^.*` and `.*$` match everything before and after, the group `([0-9]{8})` is what is kept, and `\\1` writes that group back as the result.",
    ref: "TS 23.003 6.2",
  },
  {
    type: "regex",
    name: "^[0-9]{8}$",
    component: P,
    summary:
      "Matches a value that is exactly 8 digits (`^` start, `[0-9]{8}` eight digits, `$` end): the TAC is only stored when it is well formed.",
  },

  /* ---------------------------------------------------------------- */
  /* Route WIFI_POOL_CHECK                                              */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "wba_n",
    component: P,
    summary:
      "How many REGISTERs from this address route WIFI_POOL_CHECK has refused, this one included: 1, or the stored count (field 2 of the `wifi_bad_apn` record) plus 1.",
    setting: POOLS,
  },
  {
    type: "var",
    name: "wba_first",
    component: P,
    summary:
      "When route WIFI_POOL_CHECK first refused a REGISTER from this address, in Unix seconds: now (`$Ts`), or the stored first time (field 0 of the `wifi_bad_apn` record).",
    setting: POOLS,
  },
  {
    type: "var",
    name: "wba_prev",
    component: P,
    summary:
      "The address's previous `wifi_bad_apn` record (`<first>|<last>|<count>|<IMPU>|<P-Access-Network-Info>`), read to keep its first time and add to its count.",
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
  {
    type: "htable",
    name: "ue_acc_reg",
    component: P,
    summary:
      "Route UE_ACCESS_RECONCILE's scratch table: each UE address with a registered or registering contact in `pcscf_location`, by address (value 1).",
    details:
      "Filled from the query, read while the route walks `ue_acc` and `ue_access`, emptied (`sht_reset`) at the start and end of the route. `size=8;autoexpire=300`, memory only.",
  },
  {
    type: "htable",
    name: "ue_acc_stale",
    component: P,
    summary:
      "Route UE_ACCESS_RECONCILE's scratch table: the UE addresses whose access entries are to be removed (value 1).",
    details:
      "Filled while the route walks `ue_acc` and `ue_access` (an htable iterator must not delete from the table it walks), then walked to remove them; emptied with `sht_reset`. `size=4;autoexpire=300`, memory only.",
  },
  {
    type: "shv",
    name: "ue_acc_dirty",
    component: P,
    summary:
      "`1` when `ue_acc` or `ue_access` changed since route UE_ACC_SAVE last stored them; `0` when the saved copies are current.",
    details:
      "Set by every write to the two tables (routes UE_ACCESS_FACT, UE_ACCESS_REC_JOIN, UE_ACCESS_FORGET, UE_ACCESS_RECONCILE); route UE_ACC_SAVE (rtimer, own process, every 15 s) clears it and runs `htable.store` for both, and sets it again when a store fails. A P-CSCF that was killed then loses at most 15 s of access changes. Shared by all processes, `0` at start (`shvset`).",
    phrase: "the unsaved access changes mark",
    values: {
      "0": "the database copies are current",
      "1": "an access table changed (or a store failed): store them on the next run",
    },
  },
  {
    type: "shv",
    name: "ue_acc_checked",
    component: P,
    summary:
      "`1` once route UE_ACCESS_RECONCILE ran since this start; `0` before.",
    details:
      "Route UE_ACC_SAVE runs the reconcile on its first pass (about 15 s after start, when the database and usrloc are up), before its first store. Shared by all processes, `0` at start.",
    phrase: "the access records were reconciled since this start",
    values: { "0": "not reconciled yet since this start", "1": "reconciled" },
  },
  {
    type: "avp",
    name: "ue_req_at",
    component: P,
    summary:
      "When the P-CSCF received the request (Unix seconds, `$Ts`), set at the top of the request route; it travels with the transaction.",
    details:
      "Route UE_ACCESS_FROM_TREQ dates the request's P-Access-Network-Info with it on the reply (the 200 OK of a REGISTER, an MO call's replies), so a packet core report that arrived between the request and its reply is not overwritten by the older header (route UE_ACCESS_FACT).",
  },
  {
    type: "var",
    name: "pani_at",
    component: P,
    summary:
      "When the P-Access-Network-Info in `$var(pani)` was sent (Unix seconds): now for a message from the UE, the request's arrival (`$avp(ue_req_at)`) on a reply to it.",
    details:
      "Set by routes UE_ACCESS_FROM_MSG and UE_ACCESS_FROM_TREQ; route UE_ON_NR hands it to UE_ACCESS_FACT as the fact's time, and UE_ACCESS_RECORD dates a new record with it.",
  },
  {
    type: "var",
    name: "uaf_ip",
    component: P,
    summary: "Route UE_ACCESS_FACT's input: the UE address the fact is about.",
  },
  {
    type: "var",
    name: "uaf_acc",
    component: P,
    summary: "Route UE_ACCESS_FACT's input: the access the fact names.",
    values: {
      "-1": "none named (a report with no access type or RAT type): only the report is kept",
      "0": "LTE, or another 3GPP access",
      "1": "NR (5G)",
      "2": "Wi-Fi",
    },
  },
  {
    type: "var",
    name: "uaf_src",
    component: P,
    summary: "Route UE_ACCESS_FACT's input: where the fact comes from.",
    values: {
      sip: "the UE's own P-Access-Network-Info",
      rx: "the PCRF's RAR on Rx",
      n5: "the PCF's notification on N5",
    },
  },
  {
    type: "var",
    name: "uaf_at",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's input: when the fact was true (Unix seconds); a fact older than the record's last one is dropped.",
  },
  {
    type: "var",
    name: "uaf_why",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's input, for its log line: the P-Access-Network-Info, or a description of the packet core's report.",
  },
  {
    type: "var",
    name: "uaf_pipcan",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's input for a packet core report: the Rx IP-CAN-Type number or the N5 accessType.",
  },
  {
    type: "var",
    name: "uaf_prat",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's input for a packet core report: the Rx RAT-Type number or the N5 ratType.",
  },
  {
    type: "var",
    name: "uaf_pangw",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's input for a packet core report: the access gateway's address (Rx AN-GW-Address, N5 anGwAddr), the ePDG on Wi-Fi.",
  },
  {
    type: "var",
    name: "uaf_puli",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's input for a packet core report: the 3GPP-User-Location-Info in hex (Rx only).",
  },
  {
    type: "var",
    name: "uaf_applied",
    component: P,
    summary:
      "Route UE_ACCESS_FACT's output: `1` when the fact was taken, `0` when it was older than the record's last fact.",
    values: { "0": "dropped: older than the record's last fact", "1": "taken" },
  },
  {
    type: "var",
    name: "uaf_was",
    component: P,
    summary:
      "The access `ue_access` held before a fact changed it (0 LTE, 1 NR, 2 Wi-Fi), for the change's log line and the left-Wi-Fi note.",
    values: { "0": "was on LTE", "1": "was on NR", "2": "was on Wi-Fi" },
  },
  {
    type: "var",
    name: "uaf_wn",
    component: P,
    summary:
      "The access a UE left, as the counter's `from` label: `lte`, `nr` or `wifi` (from `$var(uaf_was)`).",
  },
  {
    type: "var",
    name: "uaf_an",
    component: P,
    summary:
      "The access a UE moved to, as the counter's `to` label: `lte`, `nr` or `wifi` (from `$var(uaf_acc)`).",
  },
  {
    type: "var",
    name: "ur_ip",
    component: P,
    summary:
      "The UE address whose `ue_acc` record routes UE_ACCESS_REC_SPLIT and UE_ACCESS_REC_JOIN read and write.",
  },
  {
    type: "var",
    name: "ur_rec",
    component: P,
    summary:
      "The UE's `ue_acc` record as stored (route UE_ACCESS_REC_SPLIT), or empty.",
  },
  {
    type: "var",
    name: "ur_have",
    component: P,
    summary:
      "`1` when the UE has a `ue_acc` record in the current layout (its first field is `2`), else `0`: a fact then only updates `ue_access`, and UE_ACCESS_RECORD makes a new record.",
    values: {
      "0": "no record (or one in the old layout)",
      "1": "a record in the current layout",
    },
  },
  {
    type: "var",
    name: "ur_acc",
    component: P,
    summary: "Record field 1: the UE's access, `lte`, `nr` or `wifi`.",
  },
  {
    type: "var",
    name: "ur_new_acc",
    component: P,
    summary:
      "The access a fact names, as a record word (`lte`, `nr`, `wifi`), compared with `$var(ur_acc)` to stamp a change.",
  },
  {
    type: "var",
    name: "ur_src",
    component: P,
    summary:
      "Record field 2: where the access came from: `sip`, `rx`, `n5`, or `none` (a UE that never sent P-Access-Network-Info, counted as LTE).",
  },
  {
    type: "var",
    name: "ur_conf",
    component: P,
    summary:
      "Record field 3: when the access was last confirmed (the last fact taken, Unix seconds).",
  },
  {
    type: "var",
    name: "ur_chg",
    component: P,
    summary: "Record field 4: when the access last changed (Unix seconds).",
  },
  {
    type: "var",
    name: "ur_reg",
    component: P,
    summary: "Record field 5: the UE's last REGISTER's 200 OK (Unix seconds).",
  },
  {
    type: "var",
    name: "ur_exp",
    component: P,
    summary:
      "Record field 6: when the registration expires (Unix seconds); the record's own expiry follows it.",
  },
  {
    type: "var",
    name: "ur_tr",
    component: P,
    summary:
      "Record field 7: the REGISTER's transport (`$T_req($pr)`: udp, tcp, tls).",
  },
  {
    type: "var",
    name: "ur_impu",
    component: P,
    summary:
      "Record field 8: the registered public identity (the REGISTER's To URI without parameters).",
  },
  {
    type: "var",
    name: "ur_sipat",
    component: P,
    summary:
      "Record field 9: when the UE last named its access in P-Access-Network-Info (Unix seconds; 0 when it never did).",
  },
  {
    type: "var",
    name: "ur_psrc",
    component: P,
    summary:
      "Record field 10: the source of the packet core's last report, `rx` or `n5`, empty when none came.",
  },
  {
    type: "var",
    name: "ur_pat",
    component: P,
    summary:
      "Record field 11: when the packet core's last report arrived (Unix seconds; 0 when none came).",
  },
  {
    type: "var",
    name: "ur_pacc",
    component: P,
    summary:
      "Record field 12: the access the packet core's last report named (`lte`, `nr`, `wifi`), empty when it named none.",
  },
  {
    type: "var",
    name: "ur_pipcan",
    component: P,
    summary:
      "Record field 13: the report's IP-CAN-Type number (Rx, TS 29.212 5.3.27) or accessType (N5, TS 29.571).",
  },
  {
    type: "var",
    name: "ur_prat",
    component: P,
    summary:
      "Record field 14: the report's RAT-Type number (Rx, TS 29.212 5.3.31) or ratType (N5, TS 29.571).",
  },
  {
    type: "var",
    name: "ur_pangw",
    component: P,
    summary:
      "Record field 15: the report's access gateway address: the ePDG on Wi-Fi, the SGW on LTE.",
  },
  {
    type: "var",
    name: "ur_puli",
    component: P,
    summary: "Record field 16: the report's 3GPP-User-Location-Info, hex (Rx).",
  },
  {
    type: "var",
    name: "ur_cni",
    component: P,
    summary:
      "Record field 17: the REGISTER's Cellular-Network-Info (the last cell a UE on Wi-Fi saw), `|` turned into `/`.",
  },
  {
    type: "var",
    name: "ur_pani",
    component: P,
    summary:
      "Record field 18: the last P-Access-Network-Info the UE sent, `|` turned into `/`.",
  },
  {
    type: "var",
    name: "ur_new",
    component: P,
    summary:
      "The record route UE_ACCESS_REC_JOIN writes: the nineteen fields joined with `|`.",
  },
  {
    type: "var",
    name: "ur_left",
    component: P,
    summary:
      "Seconds until the record expires: the registration's expiry minus now, at least 60.",
  },
  {
    type: "var",
    name: "uf_ip",
    component: P,
    summary:
      "The UE address of the contact that stopped being registered (the event's `received_host`, without IPv6 brackets).",
  },
  {
    type: "var",
    name: "uf_aor",
    component: P,
    summary:
      "The contact (its URI) that stopped being registered, for the log.",
  },
  {
    type: "var",
    name: "uf_why",
    component: P,
    summary:
      "Why the contact stopped being registered, from the event: `deleted`, `expired` or `deregistered`.",
    values: {
      deleted:
        "removed from usrloc: a de-registration, a reg-event NOTIFY that ended it, IPsec clean-up",
      expired: "its registration ran out",
      deregistered:
        "marked not registered and kept a little longer: failed keepalives, the end of its Rx session, a delayed delete",
    },
  },
  {
    type: "var",
    name: "uf_left",
    component: P,
    summary:
      "How many other contacts from the UE address are still registered or registering (`$xavp(ulpc=>others)`): above 0 its access stays.",
    values: { "0": "none: the UE is no longer registered" },
  },
  {
    type: "var",
    name: "pa_ip",
    component: P,
    summary:
      "A packet core report's UE address (route UE_ACCESS_POLICY's input).",
  },
  {
    type: "var",
    name: "pa_src",
    component: P,
    summary:
      "A packet core report's source: `rx` (a RAR) or `n5` (an ACCESS_TYPE_CHANGE notification).",
    values: { rx: "the PCRF's RAR", n5: "the PCF's notification" },
  },
  {
    type: "var",
    name: "pa_acc",
    component: P,
    summary:
      "The access a packet core report names (route UE_ACCESS_POLICY's input).",
    values: {
      "-1": "none named",
      "0": "LTE, or another 3GPP access",
      "1": "NR (5G)",
      "2": "Wi-Fi",
    },
  },
  {
    type: "var",
    name: "pa_ipcan",
    component: P,
    summary:
      "The report's IP-CAN-Type (Rx number, -1 when absent; emptied before it is stored) or N5 accessType.",
  },
  {
    type: "var",
    name: "pa_rat",
    component: P,
    summary:
      "The report's RAT-Type (Rx number, -1 when absent; emptied before it is stored) or N5 ratType.",
    details:
      "Rx values (TS 29.212 5.3.31): 0 to 999 non-3GPP (WLAN 0, VIRTUAL 1, TRUSTED-N3GA 2, WIRELINE 3 to 5), 1000 to 1999 3GPP (UTRAN 1000, GERAN 1001, GAN 1002, HSPA_EVOLUTION 1003, EUTRAN 1004, EUTRAN-NB-IoT 1005, NR 1006, LTE-M 1007, NR-U 1008, satellite variants 1011 to 1038, NR-REDCAP 1039, NR-EREDCAP 1040), 2000 and up 3GPP2.",
  },
  {
    type: "var",
    name: "pa_angw",
    component: P,
    summary:
      "The report's access gateway address (Rx AN-GW-Address, N5 anGwAddr): the ePDG on Wi-Fi.",
  },
  {
    type: "var",
    name: "pa_uli",
    component: P,
    summary: "The report's 3GPP-User-Location-Info in hex (Rx), empty for N5.",
  },
  {
    type: "var",
    name: "pa_why",
    component: P,
    summary:
      "The report described for the log: the RAR's Specific-Action, IP-CAN-Type and RAT-Type, or the notification's accessType and ratType.",
  },
  {
    type: "var",
    name: "rc_start",
    component: P,
    summary:
      "When route UE_ACCESS_RECONCILE began (Unix seconds): records made since are kept.",
  },
  {
    type: "var",
    name: "rc_q",
    component: P,
    summary:
      "The reconcile query's result: 1 rows, 2 no registered UE, negative a failure.",
    values: {
      "1": "rows",
      "2": "no registered UE: every loaded entry is stale",
      "0": "the limit: below 0 the query failed",
      "-1": "the query failed: nothing is removed",
    },
  },
  {
    type: "var",
    name: "rc_i",
    component: P,
    summary:
      "The row index while route UE_ACCESS_RECONCILE copies the registered addresses into `ue_acc_reg`.",
  },
  {
    type: "var",
    name: "rc_h",
    component: P,
    summary: "One registered UE address from the reconcile query.",
  },
  {
    type: "var",
    name: "rc_k",
    component: P,
    summary: "The UE address (key) the reconcile's iterator is on.",
  },
  {
    type: "var",
    name: "rc_reg",
    component: P,
    summary:
      "The registered time (field 5) of the `ue_acc` record the reconcile's iterator is on.",
  },
  {
    type: "var",
    name: "rc_n",
    component: P,
    summary: "How many UE addresses route UE_ACCESS_RECONCILE removed.",
  },
  {
    type: "iterator",
    name: "rci",
    component: P,
    summary:
      "Route UE_ACCESS_RECONCILE's walks over `ue_acc`, `ue_access` and then `ue_acc_stale`; each walk is ended (`sht_iterator_end`) before the next starts or the tables change.",
  },
  {
    type: "xavp",
    name: "ulpc",
    component: P,
    summary:
      "The contact that stopped being registered, inside event_route[pcscf:contact-removed] (patch 0029): `reason` (deleted, expired, deregistered), `aor` (the contact URI), `received_host`, `received_port`, `received_proto` (1 UDP, 2 TCP, 3 TLS), `state` (its state before: registered, reg pending, reg pending AAR) and `others` (how many other contacts from the same received address are still registered or registering).",
    details:
      "Set by ims_usrloc_pcscf just before it runs the event route and removed right after; the event runs once per contact, in the process that removed it, with the contact's usrloc slot locked. `others` is counted in memory in that slot (usrloc picks a contact's slot by its Via host, the UE's address), so no database is needed: the Diameter processes, which end a contact when its Rx session ends, have no database connection.",
  },
  {
    type: "xavp",
    name: "rxac",
    component: P,
    summary:
      "The access a PCRF's RAR reported, inside event_route[qos:access-change] (patch 0030): `ue_ip`, `session_id`, `call_id`, `registration` (1 for the registration's Rx session), `actions` (the Specific-Action values, comma-separated), `ip_can_type`, `rat_type` and `an_trusted` (numbers, -1 when absent), `an_gw` (AN-GW-Address values, comma-separated) and `uli` (3GPP-User-Location-Info, hex).",
    details:
      "Set by ims_qos after it answered the RAR and unlocked the Rx session, only for a RAR with Specific-Action IP-CAN_CHANGE (6) or ACCESS_NETWORK_INFO_REPORT (12) or any access AVP.",
    ref: "TS 29.214 4.4.6.4, 4.4.6.7, 5.6.3",
  },
  {
    type: "sql",
    name: "select distinct received from pcscf_location where reg_state in (2, 4, 8)",
    component: P,
    summary:
      "Lists each UE address with a registered or registering contact, to drop the access entries of the others after a restart.",
    details:
      "Run once per start by route UE_ACCESS_RECONCILE into result `rcq`.",
  },
  {
    type: "sqlres",
    name: "rcq",
    component: P,
    summary:
      "Route UE_ACCESS_RECONCILE's rows: column 0 `received`, a UE address with a registered or registering contact.",
    details: 'Freed with `sql_result_free("rcq")`.',
  },
  {
    type: "regex",
    name: "^\\\\[",
    component: P,
    summary:
      "Matches a value that starts with `[` (an IPv6 address written in brackets); `\\\\[` is a literal bracket.",
  },
];
