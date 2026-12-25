// Preprocessor defines (#!define, #!ifdef, #!substdef, #!subst) of the
// EasyIMS CSCF scripts. The site values come from the wizard's site
// includes (internal/ims/templates/kamailio_*/{pcscf,icscf,scscf}.cfg.tmpl),
// rendered from internal/ims/site.go by internal/ims/render.go; a define the
// templates never set leaves the code it gates inactive. No secret values.
import type { DefineDoc } from "./types.ts";

const SETUP = "IMS setup";

export const defines: DefineDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Feature switches set from the site settings                       */
  /* ---------------------------------------------------------------- */
  {
    name: "WITH_IPSEC",
    summary:
      "P-CSCF: IMS-AKA IPsec towards the UEs (TS 33.203). Loads ims_ipsec_pcscf; on the 401 to a REGISTER with Security-Client it creates the SA pair (`ipsec_create`), keeps the `ipsec_clients` table of UE addresses, sends requests and replies to those UEs through their SAs (`ipsec_forward` in REGISTER_reply, MO/MT and their in-dialog routes), refills `ipsec_clients` from pcscf_location at start (event_route[core:worker-one-init]) and removes a dead UE's SAs after failed NAT pings (`ipsec_destroy_by_contact`). Also turns on WITH_SQLOPS.",
    setting: SETUP + " → Addresses → IPsec (3GPP TS 33.203) switch (site `pcscf.ipsec`, on by default)",
  },
  {
    name: "WITH_RX",
    summary:
      "P-CSCF: Diameter Rx to the PCRF for 4G QoS. Loads cdp, cdp_avp and ims_qos; REGISTER subscribes to the signalling bearer (`Rx_AAR_Register`, failures do not block the registration), and the MO/MT reply routes send an AAR for each call's media (`Rx_AAR`, results in route MO_aar_reply / MT_aar_reply). With WITH_N5 also on, Rx is tried first and a UE on NR, or an Rx failure, goes to N5.",
    setting: SETUP + " → Packet core → Rx to the PCRF (4G) switch (site `rx.enabled`, on by default)",
  },
  {
    name: "WITH_N5",
    summary:
      "P-CSCF: N5 (Npcf_PolicyAuthorization over HTTP/2 through the SCP) for 5G QoS. Loads http_client, jansson, uuid and nghttp2; the MO/MT reply routes create or update an application session per call (routes MO_/MT_N5_CALL_PCF_POLICY_AUTH) and delete it at the end of the call (…_DELETE); the PCF's notifications (terminate, events) are received on N5_BIND_IP:N5_BIND_PORT (event_route[nghttp2:request]) and can end a call; sessions to delete are queued in `n5_gone` and deleted by the rtimer route N5_REAPER every 10 s; N5 requests and answers are reported to the SIP trace (N5_TRACE_REQ/RSP).",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) switch (site `n5.enabled`, off by default)",
  },
  {
    name: "WITH_N5_REG",
    summary:
      "P-CSCF, only together with WITH_N5: an N5 application session for each registered UE's IMS signalling (no media, so no PCC rule or QoS-flow change). Created on the first 200 OK to REGISTER (route N5_REG_SIGNALLING), kept on re-registration, deleted on de-registration, on a network de-registration seen in a reg-event NOTIFY (route N5_REG_NOTIFY) or when the registration expires (`n5_reg` expiry → `n5_gone` → N5_REAPER). The `n5_reg` table is saved in the database across restarts. With Rx also on, only UEs on NR get one.",
    setting:
      SETUP + " → Packet core → N5 to the PCF (5G) → Signalling session at registration (site `n5.registration_session`, on by default; needs N5 on)",
  },
  {
    name: "VIDEO_BLOCK",
    summary:
      "TAS, video calls (ADR-0038): defined, route VIDEO_POLICY sets the port of every video m-line of an INVITE or UPDATE that passes the TAS to 0 (new calls and re-INVITEs), so video streams are refused and calls are audio only; the P-CSCFs then ask the packet core for no video bearer. Not defined (the default): video passes as the phones negotiate it. Needs the MMTel application server.",
    setting: SETUP + " → Services → Video calls → Allow video calls (site `video.block`; off defines it)",
  },
  {
    name: "VIDEO_MAX_KBPS",
    summary:
      "P-CSCF, video calls (ADR-0038): defined, the bandwidth in kbit/s asked of the 5G core for one video stream in the N5 media component (`marBwDl`, `marBwUl`) is the phone's `b=AS` or this value, whichever is lower (a video SDP without `b=AS` asks for this value). Rx is not capped. Not defined (the default): the phones' own `b=AS`.",
    setting: SETUP + " → Services → Video calls → Video bandwidth cap (site `video.max_kbps`; 0 leaves it undefined)",
  },
  {
    name: "WITH_WIFI_QOS",
    summary:
      "P-CSCF, Wi-Fi calling (ADR-0028): a UE on Wi-Fi (an ePDG's tunnel) gets per-call QoS like a cellular UE: Rx to the PCRF, then N5, from MO_reply, MT_reply and their in-dialog routes. Without it (the default) route WIFI_CALL_QOS sets `$var(wifi_noqos)` for a UE on Wi-Fi, so those routes skip Rx and N5 for its calls and its media stays on the default bearer of the ePDG's session: an open ePDG carries no dedicated bearer, the request would fail, and a failed bearer can end the call. Registration-time Rx (`Rx_AAR_Register`) is sent either way.",
    setting:
      "Wi-Fi Calling → Call QoS → QoS for phones on Wi-Fi (site `wifi.qos`: `off`, the default, leaves it undefined; `cellular` defines it)",
  },
  {
    name: "WITH_WIFI_POOL_CHECK",
    summary:
      "P-CSCF, Wi-Fi calling (ADR-0028): route REGISTER first calls route WIFI_POOL_CHECK, which refuses with 403 (and a `Warning: 399`) a REGISTER whose P-Access-Network-Info says Wi-Fi but whose source address is outside UE_POOLS, and records it in htable `wifi_bad_apn` for the GUI. Loads ipops for `is_in_subnet()`. An ePDG that uses the IMS APN gives the phone an address from the same IMS pool as on LTE, so a Wi-Fi REGISTER from elsewhere means the ePDG put the phone on another APN. Defined only when at least one UE pool is declared; with none there is no check.",
    setting:
      "Network → Routes → UE pool routing, and the firewall's UE pools: defined when any pool is declared, at the next IMS deployment",
  },
  {
    name: "WITH_NATPING",
    summary:
      "P-CSCF: keep UE NAT bindings and detect dead UEs. Loads uac (and turns on WITH_SQLOPS); the REGISTER 200 OK records each UE in the `natping` / `natpingfrom` tables, the rtimer route NATPING sends an OPTIONS to every entry every 30 s, and event_route[uac:reply] unregisters a UE (and removes its IPsec SAs) after more than 10 failed pings. route preload_pcscf rebuilds the table from pcscf_location after a restart.",
    setting:
      SETUP + " → Services → Registration → Keepalive pings (site `pcscf.nat_ping_mode`: off, auto or all; auto by default)",
  },
  {
    name: "WITH_PROMETHEUS",
    summary:
      "All three CSCFs: serve every Kamailio statistic to the local Prometheus. Adds a loopback TCP listener on PROM_PORT, loads xhttp and xhttp_prom (via WITH_XHTTP), and event_route[xhttp:request] calls route PROMETHEUS, which answers scrapes only on 127.0.0.1:PROM_PORT; any other HTTP request gets 404.",
    setting: SETUP + " → Services → Monitoring switch (site `metrics.enabled`)",
  },
  {
    name: "VM_IP",
    summary:
      "S-CSCF: the voicemail instance's loopback address while voicemail is on (site `mmtel.voicemail.ip`). An INVITE answered with a Contact at that address was answered by voicemail, and `$avp(s:cdr_dir)` is set to `vm` so the call record says so (ADR-0036).",
    setting: "MMTel services → Voicemail → Voicemail address (site `mmtel.voicemail.ip`)",
  },
  {
    name: "WITH_PSTN_GW",
    summary:
      "S-CSCF: PSTN breakout as BGCF. Enables the body of route[PSTN]: a call to a number the HSS does not know (or a short code) is sent to dispatcher set 1, the Asterisk PSTN gateway (`ds_select_domain(\"1\", \"4\")`, onreply pstn_reply, failure_route PSTN_failure), or to a TRF named in Feature-Caps. Without it route[PSTN] answers 404.",
    setting: "PSTN Breakout → Gateway → Run the PSTN gateway (site `pstn.enabled`, on by default)",
  },
  {
    name: "GW_IP",
    summary:
      "S-CSCF: the PSTN gateway's loopback SIP address (Asterisk, default `127.0.1.4`) while the gateway is on. A Contact header with this host is the gateway's own address, which a phone must never receive: route[GW_CONTACT] replaces it. Defined as `\"-\"` (never matches) when the gateway is off.",
    setting: "PSTN Breakout → Gateway → Gateway address (site `pstn.ip`)",
  },
  {
    name: "SCSCF_CONTACT",
    summary:
      "S-CSCF: its own `address:port` (site `scscf.ip` and `scscf.port`), the host route[GW_CONTACT] puts in the Contact it hands a phone in place of the gateway's loopback address: `sip:gw@<address:port>`. The S-CSCF record-routes, so the phone's in-dialog requests come back to it.",
    setting: "Network → S-CSCF address and port (site `scscf.ip`, `scscf.port`)",
  },
  {
    name: "RINGBACK_NETWORK",
    summary:
      "S-CSCF: the network plays the ringback on calls between our phones. On the called phone's 180, route[RINGBACK_REPLY] has rtpengine (RTPENGINE_SOCK) play RINGBACK_FILE to the caller and adds `P-Early-Media: sendonly`; route[RINGBACK_STOP] stops it at the answer or the end of the call. Not defined: each phone makes its own ringing tone, which on the test network code 001/01 is the European one.",
    setting: "PSTN Breakout → Gateway → Ringback (site `pstn.ringback`: `network`, the default, defines it; `phone` leaves it undefined)",
  },
  {
    name: "RINGBACK_FILE",
    summary:
      "S-CSCF, with RINGBACK_NETWORK: the WAV file rtpengine plays as the ringback (`file=` of `play_media()`), `/usr/share/easyims/ringback.wav`. EasyIMS writes it on deployment from the tone zone's ringback definition in Asterisk's indications.conf (the US one is 440+480 Hz, 2 s on, 4 s off, repeated for three minutes).",
    setting: "PSTN Breakout → Gateway → Tone zone (site `pstn.tone_zone`, default `us`)",
  },
  {
    name: "WITH_PLAY_MEDIA",
    summary:
      "S-CSCF: loads rtpengine.so and sets its control socket (RTPENGINE_SOCK), so the script can call `play_media()` and `stop_media()`. Defined when the network plays the ringback (RINGBACK_NETWORK) or the out-of-credit warning tone is on (RO_WARNING_TONE).",
    setting: "PSTN Breakout → Gateway → Ringback, and Charging → Out of credit → Play a warning tone",
  },
  {
    name: "ROUTE_SMS_TO_VECTORCORE",
    summary:
      "S-CSCF: SMS over IMS. A SIP MESSAGE with Content-Type application/vnd.3gpp.sms is relayed to the SMSC (VECTORCORE_SMSC_IP:VECTORCORE_SMSC_PORT) right after REQINIT, before any iFC processing, unless it came from the SMSC's own address (SMSC_SOURCE_IP): those are MT messages and submit reports, which go through normal terminating routing.",
    setting: SETUP + " → Services → SMS over IMS switch (site `smsc.enabled`, off by default)",
  },
  /* ---------------------------------------------------------------- */
  /* Always defined by EasyIMS                                         */
  /* ---------------------------------------------------------------- */
  {
    name: "WITH_TCP",
    summary:
      "All three CSCFs: SIP over TCP is on (`tcp_connection_lifetime`, `tcp_children`, a TCP listener beside UDP); without it Kamailio would run with `disable_tcp=yes`. Always defined in the site includes (also forced on by WITH_TLS, WITH_XMLRPC or WITH_PROMETHEUS).",
  },
  {
    name: "WITH_NAT",
    summary:
      "P-CSCF: always defined by EasyIMS, but nothing in the current scripts tests it; NAT handling (nathelper aliases, FLT_NAT, rtpengine) is unconditional.",
  },
  {
    name: "FORCE_RTPRELAY",
    summary:
      "P-CSCF: always defined. Every SDP goes through rtpengine (the IMS-AGW): route NATMANAGE skips its \"only for NATed UEs\" check (`!isflagset(FLT_NAT) || !check_route_param(\"rm=\")`).",
  },
  {
    name: "WITH_IMS_HDR_CACHE",
    summary:
      "P-CSCF: always defined. onreply_route[REGISTER_reply] caches Service-Route and P-Associated-URI per Call-ID (`serviceroutes`, `associateduris` htables) and adds them back to a 200 OK that arrives without them.",
  },
  {
    name: "WITH_PING_UDP",
    summary:
      "P-CSCF, with WITH_NATPING: always defined. Records UDP registrations in the NAT-ping tables (the target is the UE's protected server port when it registered with IPsec).",
  },
  {
    name: "NATPING_SKIP_IPSEC",
    summary:
      "P-CSCF, with WITH_NATPING: keepalive mode auto. Route REGISTER makes no NAT-ping entry for a UE that registered with IPsec (Security-Verify ipsec-3gpp), and route preload_pcscf skips IPsec contacts (`security_type` 1) after a restart, so only UEs without IPsec, typically softphones behind NAT, are pinged. An IPsec UE is reached on its protected server port and its registration ends with its PDN/PDU session (Rx, N5).",
    setting: SETUP + " → Services → Registration → Keepalive pings: Auto (site `pcscf.nat_ping_mode` auto, the default)",
  },
  {
    name: "WITH_PING_TCP",
    summary:
      "P-CSCF, with WITH_NATPING: always defined. Records TCP registrations in the NAT-ping tables (`;transport=tcp` targets).",
  },
  {
    name: "WITH_SQLOPS",
    summary:
      "P-CSCF: loads sqlops with the `pcscf` connection (SQLOPS_DBURL). Always defined: the access records' lifecycle asks `pcscf_location` (routes UE_ACCESS_FORGET, UE_ACCESS_RECONCILE), as do route preload_pcscf (NAT ping), the refill of `ipsec_clients` (IPsec) and N5_REG_SWEEP / N5_REG_UNREGISTER.",
  },
  {
    name: "WITH_XHTTP",
    summary:
      "P-CSCF (`#!trydef`): loads xhttp once for WITH_PROMETHEUS or WITH_WEBSOCKET and enables event_route[xhttp:request]. The I-CSCF and S-CSCF load xhttp directly under WITH_PROMETHEUS.",
  },
  {
    name: "WITH_CDR",
    summary:
      "S-CSCF: always defined. Loads acc and writes call detail records to the database on FLT_ACCT (set for every request except REGISTER and SUBSCRIBE), with `src_user` = `$fU` and `dst_user` = `$avp(s:cdr_dst_user)`, the R-URI user captured before any PSTN rewriting, and the extras the call records need (`start_ts`, `pani_a`, `pani_b`, `video_o`, `video_a`, `hist`, `dir`; saved in the main route).",
  },
  /* ---------------------------------------------------------------- */
  /* Never defined by EasyIMS: the gated code is inactive             */
  /* ---------------------------------------------------------------- */
  {
    name: "WITH_TLS",
    summary:
      "P-CSCF and I-CSCF: SIP over TLS (loads tls, `enable_tls=yes`). Never defined by EasyIMS: the gated code is inactive.",
  },
  {
    name: "WITH_XMLRPC",
    summary:
      "All three CSCFs: the XML-RPC management interface (xmlrpc module, route XMLRPC, allowed from XMLRPC_WHITELIST_1..3). Never defined by EasyIMS (management uses JSON-RPC through ctl/jsonrpcs): inactive.",
  },
  {
    name: "WITH_WEBSOCKET",
    summary:
      "P-CSCF: SIP over WebSocket (websocket module, route/websocket.cfg, MY_WS_PORT/MY_WSS_PORT checks, WS/WSS rtpengine flag sets). Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_DEBUG",
    summary:
      "All three CSCFs: loads the debugger module and, in the P-CSCF, raises the log level to 9 around the NAT-ping unregistration (that level logs IMS security data). Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_DEBUG_TRACE",
    summary:
      "All three CSCFs: debugger `cfgtrace`, logging every script action executed. Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_ANTIFLOOD",
    summary:
      "P-CSCF: flood protection with pike (`pike_check_req` in REQINIT) and a 5-minute `ipban` table. Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_IPBLOCK",
    summary:
      "P-CSCF: counts failed REGISTER authentications per source IP (`failedauth`) and bans the address in `ipban` after more than 10 (REGISTER_failure, SBC_failure); cleared on a 200 OK. Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_REGINFO",
    summary:
      "P-CSCF: loads pua and makes ims_registrar_pcscf subscribe to and publish the reg event. Never defined by EasyIMS: inactive (the NOTIFY route with `reginfo_handle_notify` is still there).",
  },
  {
    name: "WITH_RTPPING",
    summary: "P-CSCF: loads the rtpping module. Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_SBC",
    summary:
      "P-CSCF: an SBC in front of the P-CSCF (dispatcher set DISPATCHER_LIST_SBC, C-Params header carrying Contact parameters, failure_route SBC_failure for REGISTER). Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_SBC_CALL",
    summary:
      "P-CSCF: route calls (not only REGISTER) through the SBC set as well. Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_PING_TLS",
    summary: "P-CSCF: NAT-ping records for TLS registrations. Never defined by EasyIMS: inactive.",
  },
  {
    name: "WITH_MULTIDOMAIN",
    summary: "S-CSCF: the domain module with a database of served domains. Never defined by EasyIMS: inactive.",
  },
  {
    name: "BLOCK_IMS_SMS",
    summary:
      "S-CSCF: refuse SIP MESSAGE with 403 (and a Contact, so the P-CSCF can send it back through IPsec) so phones fall back to SMS over SGs. Never defined by EasyIMS: inactive.",
  },
  {
    name: "PEERING",
    summary:
      "I-CSCF: ENUM and dispatcher for peering, and route lir_term_user_unknown when the HSS answers User-Unknown to an LIR. Never defined by EasyIMS: inactive.",
  },
  {
    name: "FALLBACK_AUTH",
    summary:
      "I-CSCF: route uar_term_user_unknown when the HSS answers User-Unknown to a UAR. Never defined by EasyIMS: inactive.",
  },
  {
    name: "CXDX_FORCED_PEER",
    summary:
      "I-CSCF and S-CSCF: send every Cx request to one named Diameter peer instead of routing by realm. Never defined by EasyIMS: Cx goes by realm (`cxdx_dest_realm` = NETWORKNAME) to pyHSS.",
  },
  {
    name: "TRF_FUNCTION",
    summary:
      "P-CSCF route[MO]: the URI of a Transit and Roaming Function to put in `$var(trf)`. Never defined by EasyIMS: inactive.",
  },
  {
    name: "REMOVE_BITALIGNED_AMR",
    summary:
      "P-CSCF: route NATMANAGE calls REMOVE_BITALIGNED, which removes from the SDP every audio payload type whose `a=fmtp` starts with `mode-change-capability` (AMR offered without octet-align, i.e. bandwidth-efficient). Never defined by EasyIMS: inactive.",
  },
  {
    name: "CAPTURE_SCRIPT_MODE",
    summary:
      "All three CSCFs: REQINIT sets FLT_CAPTURE and `sip_trace_mode(\"t\")` (trace the whole transaction from the script). Deliberately never defined: its transaction callbacks would keep mirroring even with tracing switched off, and siptrace `trace_mode` 1 already mirrors every message.",
  },
  {
    name: "CAPTURE_TRACE_ON",
    summary:
      "All three CSCFs: start with siptrace (and `$shv(trace_on)`) on. Left undefined (`##!define`): Kamailio starts with tracing off, and EasyIMS switches it at run time with the `siptrace.status` RPC, never a restart (a P-CSCF restart would drop every UE's IPsec SAs).",
    setting: "SIP trace → Start tracing (switches tracing at run time, not this define)",
  },
  {
    name: "DB_URL2",
    summary:
      "All three CSCFs: a second database for db_cluster (`cluster://cluster1`). Never defined by EasyIMS: each CSCF uses its own MariaDB database through DB_URL.",
  },
  {
    name: "XMLRPC_WHITELIST_1",
    summary: "I-CSCF and S-CSCF route XMLRPC: first source address allowed to use XML-RPC. Only with WITH_XMLRPC, which EasyIMS never defines.",
  },
  {
    name: "XMLRPC_WHITELIST_2",
    summary: "Second XML-RPC source address. Only with WITH_XMLRPC: inactive.",
  },
  {
    name: "XMLRPC_WHITELIST_3",
    summary: "Third XML-RPC source address. Only with WITH_XMLRPC: inactive.",
  },
  {
    name: "DISPATCHER_LIST_SBC",
    summary:
      "P-CSCF: dispatcher set 1, the SBC list for the WITH_SBC paths (`ds_is_from_list`, `ds_select_dst`). Defined, but only used in inactive WITH_SBC code.",
  },
  {
    name: "MY_WS_PORT",
    summary: "P-CSCF: WebSocket port (80) checked by the WITH_WEBSOCKET code. Defined, inactive without it.",
  },
  {
    name: "MY_WSS_PORT",
    summary: "P-CSCF: secure WebSocket port (443) checked by the WITH_WEBSOCKET code. Defined, inactive without it.",
  },
  /* ---------------------------------------------------------------- */
  /* Values rendered from the site                                     */
  /* ---------------------------------------------------------------- */
  {
    name: "NETWORKNAME",
    summary:
      "The IMS home domain. P-CSCF: a `#!subst`, so it is also replaced inside strings (e.g. the `@NETWORKNAME` of a rewritten `tel:` identity). I-CSCF and S-CSCF: a define (quoted) and a `#!subst`; used as the Cx destination realm, the home-domain test (`$rd != NETWORKNAME`) and the domain of normalised PSTN R-URIs.",
    setting: SETUP + " → Network identity → IMS domain (default ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org)",
  },
  {
    name: "EXTRA_HOME_REALMS",
    summary:
      "I-CSCF and S-CSCF, only with additional home domains: those domains, separated by spaces. Given to the Cx modules as `cxdx_home_realms` (ims_icscf's UAR and LIR, ims_auth's MAR, ims_registrar_scscf's SAR; EasyIMS's patches 0044–0046): a Cx request about an identity whose host is one of them carries that domain as Destination-Realm; any other carries NETWORKNAME (`cxdx_dest_realm`). Not defined on a site with one home domain.",
    setting: SETUP + " → Network identity → Additional home domains (site `extra_domains`: MCC, MNC and an optional domain each; none by default)",
  },
  {
    name: "HOME_DOMAINS_RE",
    summary:
      "S-CSCF, only with additional home domains: a regular expression matching any of them, whole (`^(<domain>|<domain>)$`, dots escaped). The terminating check of the main route and route[term] / route[RO_TERM_REPLY] test `$rd =~ HOME_DOMAINS_RE`: a Request-URI in one of them is served here and keeps its domain, as one in NETWORKNAME does.",
    setting: SETUP + " → Network identity → Additional home domains (site `extra_domains`: MCC, MNC and an optional domain each; none by default)",
  },
  {
    name: "EXTRA_DOMAIN_1",
    summary:
      "S-CSCF, only with additional home domains: the first additional home domain. Route HOME_DOMAIN tries each `EXTRA_DOMAIN_<n>` in turn as the Request-URI's domain when the callee isn't registered under the one the request names.",
    setting: SETUP + " → Network identity → Additional home domains (site `extra_domains`: MCC, MNC and an optional domain each; none by default)",
  },
  {
    name: "EXTRA_DOMAIN_2",
    summary: "S-CSCF: the second additional home domain, as EXTRA_DOMAIN_1 (defined only when there are two or more).",
    setting: SETUP + " → Network identity → Additional home domains (site `extra_domains`: MCC, MNC and an optional domain each; none by default)",
  },
  {
    name: "EXTRA_DOMAIN_3",
    summary: "S-CSCF: the third additional home domain, as EXTRA_DOMAIN_1 (defined only when there are three).",
    setting: SETUP + " → Network identity → Additional home domains (site `extra_domains`: MCC, MNC and an optional domain each; none by default)",
  },
  {
    name: "NETWORKNAME_ESC",
    summary: "S-CSCF: the IMS domain for use in regular expressions. Defined but not referenced by the current script.",
    setting: SETUP + " → Network identity → IMS domain",
  },
  {
    name: "HOSTNAME",
    summary:
      "The CSCF's own FQDN: `pcscf.<domain>` (P-CSCF `#!subst`), `icscf.<domain>`, `scscf.<domain>` (defines). P-CSCF: ims_registrar_pcscf `pcscf_uri` and the `Path: <sip:term@HOSTNAME;lr>` it adds to REGISTER; S-CSCF: an `alias` and ims_isc `my_uri`; I-CSCF: defined, not referenced.",
    setting: SETUP + " → Network identity → IMS domain",
  },
  {
    name: "HOSTNAME_ESC",
    summary:
      "S-CSCF: its FQDN with escaped dots, for regular expressions; the main route matches `$route_uri =~ \"sip:orig@\" + HOSTNAME_ESC` to recognise originating requests.",
    setting: SETUP + " → Network identity → IMS domain",
  },
  {
    name: "URI",
    summary:
      "S-CSCF: its own SIP URI (`sip:scscf.<domain>:<port>`), given to ims_auth (`name`) and ims_registrar_scscf (`scscf_name`, the Server-Name sent to the HSS in SAR). Not defined in the P-CSCF (the word only appears in log text there).",
    setting: SETUP + " → Network identity → IMS domain; S-CSCF port under Addresses → Internal addresses",
  },
  {
    name: "ICSCF_URI",
    summary:
      "The I-CSCF's SIP address. P-CSCF: `sip:icscf.<domain>:<I-CSCF port>`, where route REGISTER_CONTINUE sends every REGISTER (`$du = ICSCF_URI`); the name resolves through the site's DNS to the I-CSCF address. " +
      "S-CSCF: `sip:<I-CSCF address>:<port>`; originating requests for a callee not registered on this S-CSCF are sent there (`$du = ICSCF_URI` in route FINAL_ORIG) for the HSS location query.",
    setting: SETUP + " → Addresses → Internal addresses (I-CSCF address and port)",
  },
  {
    name: "PCSCF_URL",
    summary: "P-CSCF: its own SIP URI (`sip:pcscf.<domain>:<port>`), used as the From of the NAT-ping OPTIONS.",
    setting: SETUP + " → Network identity → IMS domain; Addresses → SIP port",
  },
  {
    name: "UE_REGISTRATION_EXPIRES",
    summary:
      "The maximum registration time, as a `#!substdef` in all three CSCFs. S-CSCF: default/max registration expiry, reg-event subscription expiry, auth-vector timeouts; P-CSCF: autoexpire of the per-UE htables, ims_registrar_pcscf subscription expiry, `rx_auth_expiry`, fallback lifetime of the N5 registration session; I-CSCF and S-CSCF: `tcp_connection_lifetime`.",
    setting: SETUP + " → Services → Registration → Maximum registration time (s) (site `pcscf.registration_expires`, default 7200)",
  },
  {
    name: "UE_POOLS",
    summary:
      "P-CSCF: the UE address pools declared under Network, as one comma-separated list of CIDR prefixes (IPv4 and IPv6), e.g. `\"10.62.0.0/16,10.45.0.0/16\"`: the second argument of `is_in_subnet($si, UE_POOLS)` in route WIFI_POOL_CHECK. Defined only together with WITH_WIFI_POOL_CHECK, when at least one pool is declared. The pools are rendered into the P-CSCF's configuration, so a pool added or removed takes effect at the next IMS deployment.",
    setting: "Network → Routes → UE pool routing, and the firewall's UE pools (each pool once, in that order)",
  },
  {
    name: "CONTACT_DELETE_DELAY",
    summary:
      "P-CSCF: seconds (120) ims_registrar_pcscf keeps a de-registered contact before deleting it (`delete_delay`), so late in-dialog traffic and replies still find it.",
  },
  {
    name: "TCP_PROCESSES",
    summary:
      "Number of TCP worker processes (`tcp_children`). P-CSCF and S-CSCF: from the site; I-CSCF: not set (the gated default of 3 is only for WITH_XMLRPC), so Kamailio's default applies.",
    setting: SETUP + " → Services → P-CSCF TCP workers / S-CSCF TCP workers",
  },
  {
    name: "REG_AUTH_DEFAULT_ALG",
    summary:
      "S-CSCF: the authentication algorithm every REGISTER is challenged with (`$avp(alg) = REG_AUTH_DEFAULT_ALG` in route REGISTER, then `ims_www_challenge()`); also ims_auth `registration_default_algorithm`. " +
      "`HSS-Selected` sends the MAR with scheme `Unknown` and the HSS picks (pyHSS: Digest-AKAv1-MD5); `AKAv1-MD5` asks for IMS AKA. MD5 is not a choice: pyHSS would answer it with the subscriber's secret key K.",
    setting: SETUP + " → Services → Registration → Authentication (site `scscf.auth_algorithm`)",
  },
  {
    name: "REG_AUTH_ALLOW_AKAV2",
    summary:
      "S-CSCF: when defined, route REGISTER challenges a REGISTER whose Authorization asks for `AKAv2-MD5` (RFC 4169) with it (`$avp(alg) = \"AKAv2-MD5\"`): the MAR asks pyHSS for `Digest-AKAv2-MD5`, and pyHSS (EasyIMS patch 0007) answers with the AKAv2 password base64(HMAC-MD5(XRES||IK||CK, \"http-digest-akav2-password\")) and the derived keys CK'/IK'. When not defined, such a REGISTER is refused with 403 like any other algorithm but AKAv1-MD5.",
    setting: SETUP + " → Services → Registration → Accept AKAv2-MD5 phones (site `scscf.allow_akav2`)",
  },
  {
    name: "ENUM_SUFFIX",
    summary:
      "I-CSCF and S-CSCF: the ENUM domain suffix (`e164.arpa.`) for the enum module. The S-CSCF no longer queries ENUM for PSTN breakout (unknown numbers come back from the HSS as 604); in the I-CSCF it is used only with PEERING.",
  },
  {
    name: "VECTORCORE_SMSC_IP",
    summary: "S-CSCF: the SMSC's name, `smsc.<domain>` (resolved by the EasyIMS DNS), target of SIP MESSAGE with ROUTE_SMS_TO_VECTORCORE.",
    setting: SETUP + " → Services → SMS over IMS → SMSC address",
  },
  {
    name: "VECTORCORE_SMSC_PORT",
    summary: "S-CSCF: the SMSC's SIP port.",
    setting: SETUP + " → Services → SMS over IMS → SMSC port",
  },
  {
    name: "SMSC_SOURCE_IP",
    summary:
      "S-CSCF: the SMSC's IP address. With ROUTE_SMS_TO_VECTORCORE, an SMS MESSAGE whose source address (`$si`) is this one comes from the SMSC (an MT message or a submit report) and is delivered to the UE; every other SMS MESSAGE is relayed to the SMSC, so a UE can't pose as the SMSC.",
    setting: "SMS → Settings → SMSC address",
  },
  {
    name: "PROM_PORT",
    summary:
      "The loopback TCP port of the CSCF's Prometheus metrics listener; route PROMETHEUS answers only on 127.0.0.1:PROM_PORT. Defined only with WITH_PROMETHEUS.",
    setting: SETUP + " → Services → Monitoring → P-CSCF / I-CSCF / S-CSCF port",
  },
  {
    name: "IPSEC_LISTEN_ADDR",
    summary: "P-CSCF: the address the IPsec-protected ports listen on (the UE-facing P-CSCF address).",
    setting: SETUP + " → Addresses → UE-facing address → P-CSCF address",
  },
  {
    name: "IPSEC_CLIENT_PORT",
    summary: "P-CSCF: first protected client port (port-c) of the P-CSCF's SAs; each SA pair takes the next port.",
    setting: SETUP + " → Addresses → IPsec → Protected client port (default 5100)",
  },
  {
    name: "IPSEC_SERVER_PORT",
    summary: "P-CSCF: first protected server port (port-s) of the P-CSCF's SAs.",
    setting: SETUP + " → Addresses → IPsec → Protected server port (default 6100)",
  },
  {
    name: "IPSEC_MAX_CONN",
    summary: "P-CSCF: how many protected port pairs (simultaneous IPsec UEs' sockets) ims_ipsec_pcscf opens.",
    setting: SETUP + " → Addresses → IPsec → Port pairs (default 10)",
  },
  {
    name: "IPSEC_DELETE_UNUSED_TUNNELS",
    summary:
      "P-CSCF: flag 1 to `ipsec_create()`: delete the UE's unused tunnels before creating new SAs on each 401 challenge.",
  },
  {
    name: "IPSEC_FORWARD_FLAGS",
    summary:
      "P-CSCF: flags for `ipsec_forward()`, 897 = 1 (force the send socket) + 128 (build a full destination URI with transport for TCP) + 256 (route replies by Via, requests by the next hop's protocol) + 512 (try TCP when no UDP socket matches). " +
      "The module EasyIMS builds reads the whole value (patch 0009; Ubuntu's read only its first byte, sign-extended). The former IPSEC_FORWARD_ADD_SECVERIFY (1024) is gone: no module implements it, and the P-CSCF never sends Security-Verify to a UE.",
  },
  {
    name: "RX_IMS_REG_DIALOG_DIRECTION",
    summary:
      "P-CSCF: ims_qos `dialog_direction` = 3 (DLG_MOBILE_REGISTER), the direction used to build the AF-signalling flow descriptions of the registration AAR (`Rx_AAR_Register`).",
  },
  {
    name: "RX_AF_SIGNALING_IP",
    summary:
      "P-CSCF: ims_qos `af_signaling_ip`, the P-CSCF address put in the AF-signalling flow descriptions sent to the PCRF.",
    setting: SETUP + " → Addresses → UE-facing address → P-CSCF address",
  },
  {
    name: "PCRF_REALM",
    summary: "P-CSCF (`#!subst`): Destination-Realm of Rx requests (ims_qos `rx_dest_realm`).",
    setting: SETUP + " → Packet core → Rx to the PCRF (4G) → PCRF realm (defaults to the EPC realm)",
  },
  {
    name: "N5_BIND_IP",
    summary:
      "P-CSCF (`#!substdef`): the P-CSCF address of the N5 notification listener (nghttp2 `listen_addr`) and the host of the `notifUri` sent to the PCF: its core-facing address when one is set, else its SIP address.",
    setting: "Network → Service addresses → P-CSCF, N5 towards the PCF (blank: the P-CSCF address)",
  },
  {
    name: "N5_SOURCE_IP",
    summary:
      "P-CSCF: source address of the N5 requests to the SCP (http_client `netinterface`, curl's CURLOPT_INTERFACE). Defined only when the P-CSCF has a core-facing address of its own; otherwise the kernel picks the source by its routes.",
    setting: "Network → Service addresses → P-CSCF, Rx/N5 towards the packet core (blank: not defined)",
  },
  {
    name: "N5_BIND_PORT",
    summary: "P-CSCF (`#!substdef`): the TCP port of the N5 notification listener (HTTP/2 without TLS) and of the `notifUri`.",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → P-CSCF HTTP/2 port (default 7777)",
  },
  {
    name: "SCP_BIND_IP",
    summary:
      "P-CSCF (`#!substdef`): the SCP's name, `scp.<5GC domain>`, host of every Npcf_PolicyAuthorization URL the P-CSCF calls.",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → SCP address (published as scp.<5GC domain>)",
  },
  {
    name: "SCP_BIND_PORT",
    summary: "P-CSCF (`#!substdef`): the SCP's port in the Npcf_PolicyAuthorization URLs.",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → SCP port (default 7777)",
  },
  {
    name: "N5_QOS_REF_AUDIO",
    summary:
      "P-CSCF (`#!substdef`): the `qosReference` sent for an audio media component; empty leaves it out, so the PCF maps by media type. A value must exist in the PCF's QoS profiles or it answers 403.",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → Audio QoS reference",
  },
  {
    name: "N5_QOS_REF_VIDEO",
    summary: "P-CSCF (`#!substdef`): the `qosReference` sent for a video media component; empty leaves it out.",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → Video QoS reference",
  },
  {
    name: "RTPENGINE_SOCK",
    summary:
      "rtpengine's control socket, `udp:ims-agw.<domain>:2223` (the IMS-AGW media relay). P-CSCF: set 1; every `rtpengine_manage()` goes there. S-CSCF (only with WITH_PLAY_MEDIA): the same relay, used by `play_media()` and `stop_media()` for the ringback between phones and the out-of-credit warning.",
    setting: SETUP + " → Network identity → IMS domain (the media address is under Addresses → Media address)",
  },
  {
    name: "DB_URL",
    summary:
      "Each CSCF's MariaDB URL (its own database and user, password rendered from the secrets store). P-CSCF: ims_usrloc_pcscf (pcscf_location), ims_dialog, the persistent `ue_access` htable; I-CSCF: ims_icscf's S-CSCF list; S-CSCF: ims_usrloc_scscf, ims_dialog, presence, acc (CDRs). Holds a secret: never shown.",
  },
  {
    name: "SQLOPS_DBURL",
    summary:
      "P-CSCF: the sqlops connection `pcscf` to the same database (used by route preload_pcscf and the IPsec client refill). Holds a secret: never shown.",
  },
  {
    name: "CAPTURE_NODE",
    summary:
      "All three CSCFs: the HEP collector, `sip:127.0.10.80:9060` (the EasyIMS SIP-trace collector). Its presence loads siptrace (HEPv3, `trace_mode` 1) and, in the P-CSCF, lets routes N5_TRACE_REQ/RSP report N5 traffic with `hlog()`.",
  },
  {
    name: "HEP_CAPTURE_ID",
    summary: "The HEP capture id of each CSCF (P-CSCF 101, I-CSCF 102, S-CSCF 103), so the collector knows which node mirrored a message.",
  },
  /* ---------------------------------------------------------------- */
  /* Flags and AVP names (fixed in the scripts)                        */
  /* ---------------------------------------------------------------- */
  {
    name: "FLT_MOBILE_ORIG",
    summary:
      "P-CSCF message flag 1: set for requests from the UE (route MO and the originating branch of the main route), so reply and RTP handling know the transaction is mobile-originating.",
  },
  {
    name: "FLT_DIALOG",
    summary:
      "Message flag 2 in the P-CSCF and S-CSCF: ims_dialog's `dlg_flag`; setting it on an initial request makes ims_dialog track the dialog. Both CSCFs set it on every request except REGISTER and SUBSCRIBE.",
  },
  {
    name: "FLT_NAT",
    summary:
      "P-CSCF message flag 3: the UE is behind NAT or reached by alias (set after `handle_ruri_alias()` or for requests from the UE); used by route NATMANAGE.",
  },
  {
    name: "FLT_RTP",
    summary:
      "P-CSCF message flag 4: rtpengine has been engaged for this transaction (set in NATMANAGE), so later replies are handled too.",
  },
  {
    name: "FLT_CAPTURE",
    summary:
      "siptrace `trace_flag` (P-CSCF 5, I-CSCF 1, S-CSCF 1). Only set by the inactive CAPTURE_SCRIPT_MODE code; mirroring is done by siptrace `trace_mode` instead.",
  },
  {
    name: "FLT_ACCT",
    summary: "S-CSCF message flag 3: acc's `db_flag` and `db_missed_flag` (WITH_CDR); set for every request except REGISTER and SUBSCRIBE.",
  },
  {
    name: "RR_CUSTOM_USER_AVP",
    summary:
      "Meant to name the AVP that rr `custom_user_avp` writes into the Record-Route user part (`mo` / `mt`, which is how `$route_uri` later tells the legs apart). Its value (P-CSCF `i:5`, S-CSCF `i:2`) is never used: Kamailio does not expand defines inside `$avp(...)` or inside the modparam string, so both the script and rr use an AVP literally named `RR_CUSTOM_USER_AVP`. That still works, because both sides use the same name.",
  },
  {
    name: "DLG_TIMEOUT_AVP",
    summary: "The AVP (P-CSCF `i:6`, S-CSCF `i:1`) given to ims_dialog `timeout_avp`, to set a per-dialog timeout from the script.",
  },
  {
    name: "DISPATCHER_DST_AVP",
    summary: "AVP id for dispatcher destinations. Defined, but the modparams using it are commented out (dispatcher uses its default xavps).",
  },
  {
    name: "DISPATCHER_GRP_AVP",
    summary: "AVP id for the dispatcher group. Defined, unused (modparam commented out).",
  },
  {
    name: "DISPATCHER_CNT_AVP",
    summary: "AVP id for the dispatcher destination count. Defined, unused (modparam commented out).",
  },
  {
    name: "DISPATCHER_SOCK_AVP",
    summary: "AVP id for the dispatcher send socket. Defined, unused (modparam commented out).",
  },
  /* ---------------------------------------------------------------- */
  /* Online charging (ADR-0031), set on the Charging page               */
  /* ---------------------------------------------------------------- */
  {
    name: "WITH_RO",
    summary:
      "S-CSCF: online charging over Diameter Ro (ADR-0031). Loads EasyIMS's build of ims_charging and the statistics module. An originating INVITE gets a CCR-Initial in route RO_ORIG (called from route PSTN_handling, after the emergency check and number normalisation); with WITH_RO_TERM a terminating one gets it in route RO_TERM. Route RO_ANSWER reads the answer: granted, the call goes on; out of credit (4012, or a grant of no time), RO_NOCREDIT_CODE after the announcement (RO_ANNOUNCE); another refusal (4010, 5030, 5031…), 403; 4011 (not credit-controlled), on uncharged; no answer or a 3xxx error, the failure policy (route RO_FAILED, RO_SETUP_CONTINUE). CCRs go to RO_DEST_REALM: the operator's OCS, or in CHF mode EasyIMS's Ro→Nchf gateway easyims-chfgw on loopback. Each decision is counted in a statistics variable `charging_*` (Charging page → Status). Not defined: nothing is charged and the S-CSCF never talks Ro.",
    setting: "Charging → Settings → Online charging (site `charging.enabled`, off by default)",
  },
  {
    name: "WITH_RO_TERM",
    summary:
      "S-CSCF, with WITH_RO: also charge the called subscriber for calls they receive. Route term calls route RO_TERM for an INVITE once the terminating iFCs are done; the identity charged is the Request-URI (the called subscriber). A refusal answers the caller 480 Temporarily Unavailable: the caller isn't told about the called subscriber's credit. Not defined: only the side that places a call pays.",
    setting: "Charging → What is charged → Calls subscribers receive (site `charging.scope.terminating`, off by default)",
  },
  {
    name: "RO_CHARGE_ORIG",
    summary:
      "S-CSCF, with WITH_RO: charge originating calls. Route RO_ORIG sends the CCR-Initial for the caller, or on a forwarded leg or a conference dial-out for the subscriber who pays. Not defined: route RO_ORIG returns at once, so originating calls, forwarded legs and conference dial-outs all go uncharged.",
    setting: "Charging → What is charged → Calls subscribers make (site `charging.scope.originating`, on by default)",
  },
  {
    name: "RO_CHARGE_FORWARDED",
    summary:
      "S-CSCF, with WITH_RO: charge a forwarded call's onward leg to the subscriber who forwarded it, with `Ro_CCR` direction `fwd` (Role-Of-Node FORWARDING, EasyIMS's ims_charging build). The TAS names that subscriber in X-EasyIMS-Charge-To; the S-CSCF believes the header only from the TAS's address (RO_TAS_IP). Not defined: forwarded legs are not charged (logged), and the caller pays only for the call they made.",
    setting: "Charging → What is charged → Forwarded legs (site `charging.scope.forwarding`, on by default; needs MMTel)",
  },
  {
    name: "RO_CHARGE_CONFERENCE",
    summary:
      "S-CSCF, with WITH_RO: charge the conference focus's dial-outs to the conference's creator, whom the TAS names in X-EasyIMS-Charge-To with `role=conf`. Not defined: dial-outs are not charged (logged), which leaves a conference a free path to any number.",
    setting: "Charging → What is charged → Conference dial-outs (site `charging.scope.conference`, on by default; needs MMTel conferences)",
  },
  {
    name: "RO_IDENTITY_SIP",
    summary:
      "S-CSCF, with WITH_RO: route RO_IDENTITY sends the SIP URI the call carries as the Subscription-Id (END_USER_SIP_URI), as it is. Not defined (the default): a number is sent as END_USER_E164 digits without the `+`, and this network's IMSI-based identity as END_USER_IMSI, the way the packet core's Gy names the subscriber, so one account serves data, voice and SMS.",
    setting: "Charging → Identity and service identifiers → Subscriber identity (site `charging.identity`: `msisdn`, the default, leaves it undefined; `sip` defines it)",
  },
  {
    name: "RO_SETUP_CONTINUE",
    summary:
      "S-CSCF, with WITH_RO: the failure policy at call setup is continue. When the charging system can't be reached (no peer connected, no answer within Tx, a 3xxx protocol error) or a call can't be charged (no SDP offer, nobody to charge a forwarded or conference leg to), route RO_FAILED lets the call through uncharged, counts it in `charging_uncharged` and caps it at RO_CAP_SECS with `dlg_set_timeout()`. Not defined (policy reject): such calls are refused with RO_REJECT_CODE and counted in `charging_rejected`.",
    setting: "Charging → Failure policy → At call setup (site `charging.failure.setup`: `continue`, the default, defines it; `reject` leaves it undefined)",
  },
  {
    name: "RO_ANNOUNCE",
    summary:
      "S-CSCF, with WITH_RO: a caller refused for lack of credit (4012, or a grant of no time) first hears an announcement. Route RO_ANNOUNCEMENT sends the call to the PSTN gateway's `easyims-outofcredit` extension with the prompt in X-EasyIMS-Prompt (RO_PROMPT_HDR); the gateway plays it as early media and failure_route RO_NOCREDIT then answers RO_NOCREDIT_CODE. Defined only when the PSTN gateway runs (it plays the prompt). Not defined: the refusal is sent at once.",
    setting: "Charging → Out of credit → Play an announcement before refusing a call (site `charging.out_of_credit.announce`, on by default; needs the PSTN gateway)",
  },
  {
    name: "RO_WARNING_TONE",
    summary:
      "S-CSCF, with WITH_RO: RO_WARNING_SECS before ims_charging ends a call whose credit is final, event_route[charging:outofcredit] asks rtpengine (RTPENGINE_SOCK) to play RO_TONE_FILE to the subscriber who pays. Loads rtpengine.so. Not defined: the call ends without a warning.",
    setting: "Charging → Out of credit → Play a warning tone (site `charging.out_of_credit.warning`, on by default)",
  },
  {
    name: "RO_DEST_REALM",
    summary:
      "S-CSCF: the Destination-Realm of every CCR (ims_charging `destination_realm`): the OCS's realm, or `charging.<IMS domain>` for EasyIMS's CHF gateway. cdp routes CCRs by this realm's routes in scscf.xml (the first connected charging peer, by metric, so the backup takes over); updates and terminations go to the peer that answered the CCR-Initial. Never the IMS domain, which is the HSS's realm.",
    setting: "Charging → OCS → OCS realm (site `charging.ocs.realm`, default the EPC realm); fixed in CHF mode",
  },
  {
    name: "RO_RESERVE",
    summary:
      "S-CSCF: seconds of talk time requested in the CCR-Initial (third argument of `Ro_CCR`). The charging system may grant more or less; SigScale OCS grants at least 60.",
    setting: "Charging → Timers → Initial reservation (site `charging.timers.reservation_secs`, default 30)",
  },
  {
    name: "RO_UPDATE",
    summary: "S-CSCF: seconds requested in each CCR-Update (ims_charging `interim_update_credits`).",
    setting: "Charging → Timers → Update reservation (site `charging.timers.update_secs`, default 30)",
  },
  {
    name: "RO_EARLY",
    summary:
      "S-CSCF: each CCR-Update is sent this many seconds before the granted time ends (ims_charging `timer_buffer`). A Time-Quota-Threshold from the charging system overrides it.",
    setting: "Charging → Timers → Update early by (site `charging.timers.early_secs`, default 5)",
  },
  {
    name: "RO_VALIDITY",
    summary:
      "S-CSCF: the lifetime of an Ro session in cdp (ims_charging `ro_auth_expiry`), in seconds. A longer call is still charged: its updates renew the session.",
    setting: "Charging → Timers → Ro session lifetime (site `charging.timers.validity_secs`, default 7200)",
  },
  {
    name: "RO_VOICE_SI",
    summary: "S-CSCF: the Service-Identifier of voice calls in the CCRs (ims_charging `voice_service_identifier`).",
    setting: "Charging → Identity and service identifiers → Voice Service-Identifier (site `charging.service.voice_service_id`, default 1000)",
  },
  {
    name: "RO_VOICE_RG",
    summary: "S-CSCF: the Rating-Group of voice calls in the CCRs (ims_charging `voice_rating_group`); the charging system rates by it.",
    setting: "Charging → Identity and service identifiers → Voice Rating-Group (site `charging.service.voice_rating_group`, default 100)",
  },
  {
    name: "RO_VIDEO_SI",
    summary: "S-CSCF: the Service-Identifier of calls whose SDP offer has video (ims_charging `video_service_identifier`).",
    setting: "Charging → Identity and service identifiers → Video Service-Identifier (site `charging.service.video_service_id`, default 1001)",
  },
  {
    name: "RO_VIDEO_RG",
    summary: "S-CSCF: the Rating-Group of calls whose SDP offer has video (ims_charging `video_rating_group`).",
    setting: "Charging → Identity and service identifiers → Video Rating-Group (site `charging.service.video_rating_group`, default 200)",
  },
  {
    name: "RO_MIDCALL_CONTINUE",
    summary:
      "S-CSCF: the mid-call failure policy (ims_charging `ccfh_midcall`, EasyIMS's build). `1`: when a CCR-Update can't be sent, gets no answer or meets a 3xxx protocol error, the call goes on uncharged for at most RO_CAP_SECS (counted in `ccfh_midcall_continued`). `0`: the call ends when its reservation runs out. A refusal (4xxx/5xxx, or no time granted) is not a failure.",
    setting: "Charging → Failure policy → During a call (site `charging.failure.mid_call`: `continue`, the default, writes 1; `terminate` writes 0)",
  },
  {
    name: "RO_CAP_SECS",
    summary:
      "S-CSCF: the longest an uncharged call may last, in seconds. At setup route RO_FAILED sets it on the dialog with `dlg_set_timeout()`; mid-call it is ims_charging's `ccfh_midcall_cap`. When it is reached the call is ended with a BYE both ways.",
    setting: "Charging → Failure policy → Longest uncharged call (site `charging.failure.cap_minutes`, default 60 minutes, written in seconds)",
  },
  {
    name: "RO_REJECT_CODE",
    summary: "S-CSCF: the SIP response to a call refused because the charging system can't be reached (failure policy reject, route RO_FAILED).",
    setting: "Charging → Failure policy → Rejection code (site `charging.failure.reject_code`: 403, 480 or 500; default 500. No 503: proxies on the way to the phone turn it into a 500)",
  },
  {
    name: "RO_REJECT_REASON",
    summary:
      "S-CSCF: the reason phrase sent with RO_REJECT_CODE: the code's standard phrase followed by `- Charging system unreachable` (with the default 500: `Server Internal Error - Charging system unreachable`).",
    setting: "Charging → Failure policy → Rejection code (the phrase follows the code)",
  },
  {
    name: "RO_NOCREDIT_CODE",
    summary:
      "S-CSCF: the SIP response to a call refused for lack of credit (4012, or a grant of no time): sent by route RO_REFUSED, or by failure_route RO_NOCREDIT after the announcement. A terminating refusal always answers 480 instead.",
    setting: "Charging → Out of credit → Response code (site `charging.out_of_credit.response_code`: 402, 403, 480 or 486; default 402 Payment Required)",
  },
  {
    name: "RO_NOCREDIT_REASON",
    summary:
      "S-CSCF: the reason phrase sent with RO_NOCREDIT_CODE: the code's standard phrase followed by `- Credit limit reached` (with the default 402: `Payment Required - Credit limit reached`).",
    setting: "Charging → Out of credit → Response code (the phrase follows the code)",
  },
  {
    name: "RO_PROMPT_HDR",
    summary:
      "S-CSCF: the whole header line `X-EasyIMS-Prompt: <sound names>` (with CRLF) that route RO_ANNOUNCEMENT adds for the PSTN gateway: the Asterisk sound files of the out-of-credit announcement, without extension, joined with `&`. The gateway plays only plain sound names; to change the audio, put your own sound files on the host and name them here.",
    setting: "Charging → Out of credit → Play an announcement before refusing a call (site `charging.out_of_credit.prompt`, default `im-sorry&cannot-complete-as-dialed`)",
  },
  {
    name: "RO_WARNING_SECS",
    summary:
      "S-CSCF: how many seconds before the cut-off event_route[charging:outofcredit] runs (ims_charging `outofcredit_warning`, EasyIMS's build); `0` is off.",
    setting: "Charging → Out of credit → Tone before the cut-off (site `charging.out_of_credit.warning_secs`, default 15; 0 while the tone is off)",
  },
  {
    name: "RO_TONE_FILE",
    summary:
      "S-CSCF: the WAV file rtpengine plays as the out-of-credit warning (`file=` of `play_media()`). It must exist on the media relay's host; to change the tone, put your own WAV there and name it here.",
    setting: "Charging → Out of credit → Tone file (site `charging.out_of_credit.tone_file`, default `/usr/share/asterisk/sounds/en/beep.wav`)",
  },
  {
    name: "RO_RECORD_FILE",
    summary:
      "S-CSCF: the file ims_charging appends a charging record to when a call leg's charging is over (`record_file`, EasyIMS's build): one JSON line with the parties, setup, answer and end times, seconds requested, granted and used, the Result-Codes and how it ended. easyims-agent moves it aside every 15 seconds and the API stores the records for the Charging page's Charged calls list.",
    setting: "Fixed: `/var/lib/kamailio_scscf/charging-records.jsonl`, in the S-CSCF's StateDirectory. How long records are kept: Charging → Charged calls → Retention",
  },
  {
    name: "RO_RECORD_POLICY",
    summary:
      "S-CSCF: the setup failure policy of route RO_FAILED (`continue` or `reject`, as RO_SETUP_CONTINUE), which ims_charging names in its records (`record_setup_policy`): a call whose CCR-Initial got no usable answer is recorded as uncharged or rejected. The module does not act on it.",
    setting: "Charging → Failure policy → At call setup (site `charging.failure.setup`, default `continue`)",
  },
  {
    name: "RO_IMSI_RE",
    summary:
      "S-CSCF: a regular expression for this network's IMSIs, `^<MCC><MNC>[0-9]{n}$` (15 digits in all); with additional home domains, an alternation that also matches their PLMNs' IMSIs, `^(<MCC><MNC>[0-9]{n}|<MCC2><MNC2>[0-9]{m})$`. In route RO_IDENTITY an identity that matches is charged as `imsi:<digits>` (END_USER_IMSI, EasyIMS's ims_charging build); other numbers as `tel:+<digits>`.",
    setting: SETUP + " → Network identity → MCC and MNC (and Additional home domains)",
  },
  {
    name: "RO_TAS_IP",
    summary:
      "S-CSCF: the address of EasyIMS's TAS, the only source whose X-EasyIMS-Charge-To header the S-CSCF believes (`$si == RO_TAS_IP` in the main route). The header is removed from every request either way, so it never leaves the S-CSCF. Empty without MMTel: then no source is believed.",
    setting: "MMTel services → TAS address (site `mmtel.ip`); empty while MMTel is off",
  },
  {
    name: "RO_CONF_DOMAIN",
    summary:
      "S-CSCF: the domain of the conference URIs, `conf.<IMS domain>`. In route RO_ORIG an INVITE asserting a conference URI (`$ai`) without X-EasyIMS-Charge-To is a conference dial-out with nobody to charge it to: it follows the failure policy. Defined only with conferences on.",
    setting: "MMTel services → Conferences switch (with MMTel on)",
  },
  {
    name: "RO_EXEMPT",
    summary:
      "S-CSCF: a regular expression of the dialled numbers that are never charged: the emergency numbers, the emergency routing test (999), the PSTN gateway's short codes when they are exempt (not aliases, which call a real number) and the operator's extra numbers. Route RO_ORIG matches it on the number as dialled (`$avp(ro_dialled)`, separators removed) and on the normalised one (`$rU`); `#` is written as the escape `\\x23`. Not defined when the list is empty. `urn:service:sos` is matched separately.",
    setting: "Charging → What is charged → Never charge short codes and More exempt numbers (site `charging.scope.exempt_short_codes`, `charging.scope.exempt`); PSTN Breakout → Emergency and Short codes",
  },
  {
    name: "RO_MCC",
    summary: "S-CSCF: the MCC part of the voice Service-Context-Id `<ext>.<MNC>.<MCC>.<release>.32260@3gpp.org` (ims_charging `service_context_id_mcc`).",
    setting: SETUP + " → Network identity → MCC",
  },
  {
    name: "RO_MNC",
    summary: "S-CSCF: the MNC part of the voice Service-Context-Id (ims_charging `service_context_id_mnc`).",
    setting: SETUP + " → Network identity → MNC",
  },
  {
    name: "RO_ROOT",
    summary:
      "S-CSCF: the root of the voice Service-Context-Id (ims_charging `service_context_id_root`), `32260@3gpp.org`: IMS charging (TS 32.260). Fixed.",
  },
  {
    name: "RO_EXT",
    summary: "S-CSCF: the first part of the voice Service-Context-Id (ims_charging `service_context_id_ext`).",
    setting: "Charging → Identity and service identifiers → Voice context: first part (site `charging.service.context_ext`, default `ext`)",
  },
  {
    name: "RO_RELEASE",
    summary: "S-CSCF: the 3GPP release part of the voice Service-Context-Id (ims_charging `service_context_id_release`).",
    setting: "Charging → Identity and service identifiers → Voice context: release (site `charging.service.context_release`, default 8)",
  },
  {
    name: "DLG_HASH_SIZE",
    summary: "P-CSCF: the size of ims_dialog's dialog table (4096 slots, ims_dialog's default; a power of two). A dialog's slot is the core hash of its Call-ID reduced to this size, which route N5_END_CALL recomputes with {s.corehash} to name the dialog in the dlg2.end_dlg RPC. Fixed by EasyIMS, not a GUI setting. The script computes the slot itself because ims_dialog's $dlg(h_entry) is compiled out in Kamailio 6.0.5 (it returns the reference count).",
  },
];
