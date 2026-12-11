// Knowledge base: SDP lines as they appear in VoLTE traces.
//
// Each entry matches one whole SDP line. Specific entries come before
// generic ones (the engine keeps file order within a kind); the last two
// entries are the generic "a=" and any-line fallbacks.
//
// Our stack: rtpengine is driven by the P-CSCF (route/rtp.cfg). It anchors
// the media, rewrites o= and c= to its own address (replace-origin,
// replace-session-connection) and adds a=rtcp; it adds or strips ICE per
// the rm Record-Route mode. The P-CSCF also removes QoS precondition lines
// in some cases, and reads b=AS for N5 / Rx bandwidth.

import type { Entry } from "../types.ts";

export const sdpEntries: Entry[] = [
  // ----- session-level lines -----
  {
    id: "sdp.v",
    kind: "sdp-line",
    match: /^v=(?<ver>\d+)$/,
    title: "v={ver}: SDP version",
    text: "Protocol version of the session description; always 0. It starts every SDP body.",
    severity: "muted",
    source: "RFC 8866 §5.1 (was RFC 4566)",
  },
  {
    id: "sdp.o",
    kind: "sdp-line",
    match:
      /^o=(?<user>\S+) (?<sess>\d+) (?<ver>\d+) IN (?<af>IP4|IP6) (?<addr>\S+)$/,
    title: "Origin: session {sess}, version {ver}, from {addr|who}",
    text: "Identifies who created this session description. The version must grow whenever the sender changes its SDP (a re-offer with a new version is a real change, same version means unchanged). When rtpengine anchors the call, the P-CSCF rewrites the address to rtpengine's (replace-origin), so it shows the P-CSCF rather than the UE.",
    source: "RFC 8866 §5.2; RFC 3264 §8; EasyIMS kamailio_pcscf/route/rtp.cfg",
    fields: {
      user: "Username",
      sess: "Session id",
      ver: "Session version",
      addr: "Address",
    },
  },
  {
    id: "sdp.s",
    kind: "sdp-line",
    match: /^s=(?<name>.*)$/,
    title: "Session name",
    text: 'Free-text session name; VoLTE UEs usually send "-" or a single word. It has no effect on the call.',
    severity: "muted",
    source: "RFC 8866 §5.3",
  },
  {
    id: "sdp.c.hold-zero",
    kind: "sdp-line",
    match: /^c=IN IP4 0\.0\.0\.0$/,
    title: "Connection address 0.0.0.0 (old-style hold)",
    text: 'An unspecified address means "do not send me media". This is the pre-RFC 3264 way of putting a call on hold; current UAs use a=sendonly or a=inactive instead.',
    severity: "warn",
    source: "RFC 3264 §8.4; RFC 8866 §5.7",
  },
  {
    id: "sdp.c",
    kind: "sdp-line",
    match: /^c=IN (?<af>IP4|IP6) (?<addr>[^\s/]+)(?:\/(?<ttl>\d+))?(?:\/\d+)?$/,
    title: "Media address: {addr|who}",
    text: "Where the sender wants to receive the media (RTP). From a UE it is the UE's own IP; after the P-CSCF it is rtpengine's address (replace-session-connection), so each side sends its media to rtpengine, which relays it. A media-level c= overrides the session-level one.",
    source: "RFC 8866 §5.7; EasyIMS kamailio_pcscf/route/rtp.cfg",
  },
  {
    id: "sdp.t",
    kind: "sdp-line",
    match: /^t=0 0$/,
    title: "t=0 0: permanent session",
    text: "No start or stop time: the session lasts until it is ended by signalling (BYE). Every call SDP has this line.",
    severity: "muted",
    source: "RFC 8866 §5.9",
  },
  {
    id: "sdp.t.timed",
    kind: "sdp-line",
    match: /^t=(?<start>\d+) (?<stop>\d+)$/,
    title: "Session time {start} to {stop}",
    text: "Start and stop times as NTP seconds; 0 means unbounded.",
    source: "RFC 8866 §5.9",
  },
  {
    id: "sdp.other-session",
    kind: "sdp-line",
    match: /^(?<type>[iuepzrk])=(?<val>.*)$/,
    title: "{type}= line",
    text: "i= session or media title, u= URI with more information, e= email address, p= phone number, r= repeat times, z= time-zone adjustments, k= encryption key (obsolete). None of these affect a VoLTE call.",
    severity: "muted",
    source: "RFC 8866 §5.4-5.6, §5.10-5.12",
  },

  // ----- media lines -----
  {
    id: "sdp.m.rejected",
    kind: "sdp-line",
    match: /^m=(?<media>\S+) 0(?:\/\d+)? (?<proto>\S+)(?<fmts>(?: \S+)*)$/,
    title: "{media} stream rejected or removed (port 0)",
    text: "Port 0 in an answer means this media stream was declined; in an offer it removes a stream that existed before. The line stays so the m= lines keep their positions. A rejected audio stream in a voice call means no codec matched or the media was refused.",
    severity: "warn",
    action:
      "If audio is rejected, compare the codecs (payload types and a=rtpmap) in offer and answer.",
    source: "RFC 3264 §6, §8.2",
  },
  {
    id: "sdp.m.avp",
    kind: "sdp-line",
    match:
      /^m=(?<media>audio|video|text) (?<port>\d+)(?:\/(?<count>\d+))? (?<proto>RTP\/AVP) (?<fmts>\d+(?: \d+)*)$/,
    title: "{media} on port {port}, RTP/AVP, payload types {fmts}",
    text: "A {media} stream with plain RTP (RTP/AVP profile) received on port {port} at the c= address. Payload types are listed in order of preference; 0-95 are static (0 PCMU, 8 PCMA, 9 G722), 96-127 are dynamic and defined by a=rtpmap lines. Most VoLTE phones and our test UEs use RTP/AVP; TS 26.114 clients may offer RTP/AVPF instead.",
    source: "RFC 8866 §5.14; RFC 3551 §6; TS 26.114 §6.2.2",
    fields: {
      media: "Media",
      port: "RTP port",
      proto: "Profile",
      fmts: "Payload types",
    },
  },
  {
    id: "sdp.m.avpf",
    kind: "sdp-line",
    match:
      /^m=(?<media>audio|video|text) (?<port>\d+)(?:\/(?<count>\d+))? (?<proto>RTP\/AVPF) (?<fmts>\d+(?: \d+)*)$/,
    title: "{media} on port {port}, RTP/AVPF, payload types {fmts}",
    text: 'RTP with the AVPF profile: like RTP/AVP plus early RTCP feedback (a=rtcp-fb, for example picture-loss and NACK for video). Used by TS 26.114 clients and WebRTC. Our P-CSCF asks rtpengine for RTP/AVP toward plain RTP sides (the "RTP AVP" flag in every rm mode), so the profile may differ on the two sides of the P-CSCF.',
    source: "RFC 4585; TS 26.114 §6.2.3; EasyIMS kamailio_pcscf/route/rtp.cfg",
    fields: {
      media: "Media",
      port: "RTP port",
      proto: "Profile",
      fmts: "Payload types",
    },
  },
  {
    id: "sdp.m.secure",
    kind: "sdp-line",
    match:
      /^m=(?<media>audio|video|text) (?<port>\d+)(?:\/(?<count>\d+))? (?<proto>RTP\/SAVPF?|UDP\/TLS\/RTP\/SAVPF?) (?<fmts>\d+(?: \d+)*)$/,
    title: "{media} on port {port}, {proto} (encrypted media)",
    text: "SRTP: the media is encrypted. RTP/SAVP(F) usually carries SDES keys in a=crypto; UDP/TLS/RTP/SAVPF is DTLS-SRTP as used by WebRTC (a=fingerprint, a=setup). Our P-CSCF lets rtpengine translate between SRTP on the TLS/WebSocket side and plain RTP on the core side (rm 1, 2, 5, 6).",
    source:
      "RFC 3711; RFC 4568; RFC 5764; EasyIMS kamailio_pcscf/route/rtp.cfg",
    fields: {
      media: "Media",
      port: "RTP port",
      proto: "Profile",
      fmts: "Payload types",
    },
  },
  {
    id: "sdp.m",
    kind: "sdp-line",
    match:
      /^m=(?<media>\S+) (?<port>\d+)(?:\/(?<count>\d+))? (?<proto>\S+)(?<fmts>(?: \S+)*)$/,
    title: "{media} stream on port {port} ({proto})",
    text: "A media description: media type, receive port, transport protocol and formats. Everything after it up to the next m= line belongs to this stream.",
    source: "RFC 8866 §5.14",
    fields: {
      media: "Media",
      port: "Port",
      proto: "Protocol",
      fmts: "Formats",
    },
  },

  // ----- bandwidth -----
  {
    id: "sdp.b.as",
    kind: "sdp-line",
    match: /^b=AS:(?<kbps>\d+)$/,
    title: "b=AS: {kbps} kbit/s for this stream",
    text: "Application-specific maximum bandwidth in kbit/s, including IP/UDP/RTP overhead. For VoLTE it sizes the dedicated bearer: our P-CSCF reads the audio b=AS value and sends it to the PCF over N5 as marBwUl and marBwDl.",
    source:
      "RFC 8866 §5.8; TS 26.114 §6.2.5; EasyIMS kamailio_pcscf/route/mo.cfg",
  },
  {
    id: "sdp.b.rs-rr",
    kind: "sdp-line",
    match: /^b=(?<mod>RS|RR):(?<bps>\d+)$/,
    title: "b={mod}: {bps} bit/s RTCP bandwidth",
    text: "RTCP bandwidth in bit/s (not kbit/s): RS for active senders, RR for other participants. When both are 0 no participant gets any RTCP bandwidth.",
    source: "RFC 3556 §2; TS 26.114 §6.2.5",
  },
  {
    id: "sdp.b.tias",
    kind: "sdp-line",
    match: /^b=TIAS:(?<bps>\d+)$/,
    title: "b=TIAS: {bps} bit/s",
    text: "Transport-independent maximum bandwidth in bit/s: the media bit rate without IP/UDP/RTP overhead.",
    source: "RFC 3890",
  },
  {
    id: "sdp.b.ct",
    kind: "sdp-line",
    match: /^b=CT:(?<kbps>\d+)$/,
    title: "b=CT: {kbps} kbit/s conference total",
    text: "Upper limit on the total bandwidth of all media of the session or conference, in kbit/s.",
    source: "RFC 8866 §5.8",
  },
  {
    id: "sdp.b",
    kind: "sdp-line",
    match: /^b=(?<mod>[\w-]+):(?<bw>\d+)$/,
    title: "b={mod}: bandwidth {bw}",
    text: "A bandwidth line with modifier {mod}. The unit depends on the modifier (kbit/s for AS and CT, bit/s for RS, RR and TIAS).",
    source: "RFC 8866 §5.8",
  },

  // ----- rtpmap -----
  {
    id: "sdp.rtpmap.amr",
    kind: "sdp-line",
    match: /^a=rtpmap:(?<pt>\d+) AMR\/8000(?:\/1)?$/i,
    title: "Payload {pt}: AMR narrowband",
    text: "Adaptive Multi-Rate speech, 8 kHz audio, 4.75 to 12.2 kbit/s. Mandatory for every MTSI (VoLTE) terminal; usually offered twice, bandwidth-efficient and octet-aligned, distinguished by the a=fmtp lines.",
    source: "RFC 4867 §8.1; TS 26.114 §5.2.1.1, Annex G.3",
  },
  {
    id: "sdp.rtpmap.amr-wb",
    kind: "sdp-line",
    match: /^a=rtpmap:(?<pt>\d+) AMR-WB\/16000(?:\/1)?$/i,
    title: "Payload {pt}: AMR-WB (HD voice)",
    text: "Adaptive Multi-Rate Wideband speech, 16 kHz audio, 6.6 to 23.85 kbit/s. The HD voice codec; mandatory for MTSI terminals that offer wideband speech.",
    source: "RFC 4867 §8.2; TS 26.114 §5.2.1.1",
  },
  {
    id: "sdp.rtpmap.evs",
    kind: "sdp-line",
    match: /^a=rtpmap:(?<pt>\d+) EVS\/16000(?:\/1)?$/i,
    title: "Payload {pt}: EVS (Enhanced Voice Services)",
    text: "The 3GPP EVS codec: narrowband to fullband audio, 5.9 to 128 kbit/s, with an AMR-WB interoperable mode; mandatory for MTSI terminals that offer super-wideband or fullband speech. The RTP clock is always 16000 whatever the audio bandwidth.",
    source: "TS 26.445 Annex A; TS 26.114 §5.2.1.1",
  },
  {
    id: "sdp.rtpmap.pcma",
    kind: "sdp-line",
    match: /^a=rtpmap:8 PCMA\/8000(?:\/1)?$/i,
    title: "Payload 8: G.711 A-law (PCMA)",
    text: "Uncompressed 64 kbit/s narrowband telephony audio, the European/international PSTN law. Static payload type 8. Common toward PSTN gateways and test UEs; not a 3GPP VoLTE codec, so a real phone may not offer it.",
    source: "RFC 3551 §4.5.14, §6",
  },
  {
    id: "sdp.rtpmap.pcmu",
    kind: "sdp-line",
    match: /^a=rtpmap:0 PCMU\/8000(?:\/1)?$/i,
    title: "Payload 0: G.711 mu-law (PCMU)",
    text: "Uncompressed 64 kbit/s narrowband telephony audio, the North American/Japanese PSTN law. Static payload type 0. Common toward PSTN gateways.",
    source: "RFC 3551 §4.5.14, §6",
  },
  {
    id: "sdp.rtpmap.g722",
    kind: "sdp-line",
    match: /^a=rtpmap:9 G722\/8000(?:\/1)?$/i,
    title: "Payload 9: G.722 wideband",
    text: "64 kbit/s wideband audio sampled at 16 kHz. Its RTP clock rate is 8000 for historical reasons, which is correct.",
    source: "RFC 3551 §4.5.2",
  },
  {
    id: "sdp.rtpmap.telephone-event",
    kind: "sdp-line",
    match: /^a=rtpmap:(?<pt>\d+) telephone-event\/(?<rate>\d+)$/i,
    title: "Payload {pt}: DTMF events at {rate} Hz",
    text: "Key presses (DTMF) sent as RTP events rather than as tones in the audio. An MTSI client offers one telephone-event per voice clock rate in the offer (8000 for AMR and G.711, 16000 for AMR-WB and EVS); the answer keeps the one matching the selected codec.",
    source: "RFC 4733; TS 26.114 Annex G.3",
  },
  {
    id: "sdp.rtpmap",
    kind: "sdp-line",
    match:
      /^a=rtpmap:(?<pt>\d+) (?<enc>[^/\s]+)\/(?<rate>\d+)(?:\/(?<ch>\d+))?$/,
    title: "Payload {pt}: {enc} at {rate} Hz",
    text: "Maps payload type {pt} on the m= line to codec {enc} with RTP clock rate {rate}.",
    source: "RFC 8866 §6.6",
    fields: {
      pt: "Payload type",
      enc: "Encoding",
      rate: "Clock rate",
      ch: "Channels",
    },
  },

  // ----- fmtp -----
  {
    id: "sdp.fmtp.telephone-event",
    kind: "sdp-line",
    match: /^a=fmtp:(?<pt>\d+) (?<ev>0-1[56])$/,
    title: "Payload {pt}: DTMF events {ev}",
    text: "Supported events: 0-9 are the digits, 10 is *, 11 is #, 12-15 are A-D (and 16 is flash when the range is 0-16). 0-15 is also the default when no fmtp line is given.",
    source: "RFC 4733 §3.2, §7.1.1; TS 26.114 Annex G.3",
  },
  {
    id: "sdp.fmtp.evs",
    kind: "sdp-line",
    match:
      /^a=fmtp:(?<pt>\d+) (?=.*\b(?:br|bw|br-send|br-recv|bw-send|bw-recv|evs-mode-switch|hf-only|ch-aw-recv|cmr)=)(?<params>.+)$/,
    title: "Payload {pt}: EVS parameters",
    text: "br: allowed bit-rate range in kbit/s (for example 5.9-24.4). bw: audio bandwidth (nb, wb, swb, fb or a range such as nb-swb). evs-mode-switch=1: start in the AMR-WB interoperable mode. hf-only=1: header-full payload only. Directional -send/-recv variants apply to one direction.",
    source: "TS 26.445 Annex A; TS 23.333 §5.12.3; TS 26.114 §6.2.2",
    fields: { params: "Parameters" },
  },
  {
    id: "sdp.fmtp.amr.octet",
    kind: "sdp-line",
    match: /^a=fmtp:(?<pt>\d+) (?=.*\boctet-align=1\b)(?<params>.+)$/,
    title: "Payload {pt}: AMR / AMR-WB, octet-aligned",
    text: "octet-align=1: each payload field is padded to whole bytes; both ends must use the same mode, which is why UEs offer AMR twice. mode-set limits the codec modes (AMR 0-7 = 4.75-12.2 kbit/s, AMR-WB 0-8 = 6.6-23.85 kbit/s); mode-change-capability=2: can restrict mode changes to every other frame; max-red: maximum redundancy delay in ms (0 = none).",
    source: "RFC 4867 §8.1; TS 26.114 §7.4.2",
    fields: { params: "Parameters" },
  },
  {
    id: "sdp.fmtp.amr",
    kind: "sdp-line",
    match:
      /^a=fmtp:(?<pt>\d+) (?=.*\b(?:mode-set|octet-align|mode-change-capability|mode-change-period|mode-change-neighbor|max-red|robust-sorting|interleaving)=)(?<params>.+)$/,
    title: "Payload {pt}: AMR / AMR-WB parameters",
    text: "Without octet-align=1 the bandwidth-efficient payload format is used (the format MTSI clients prefer). mode-set limits the codec modes (AMR 0-7 = 4.75-12.2 kbit/s, AMR-WB 0-8 = 6.6-23.85 kbit/s); mode-change-capability=2: can restrict mode changes to every other frame; max-red: maximum redundancy delay in ms (0 = none).",
    source: "RFC 4867 §8.1; TS 26.114 §7.4.2",
    fields: { params: "Parameters" },
  },
  {
    id: "sdp.fmtp.h264",
    kind: "sdp-line",
    match: /^a=fmtp:(?<pt>\d+) (?=.*\bprofile-level-id=)(?<params>.+)$/,
    title: "Payload {pt}: H.264 video parameters",
    text: "profile-level-id gives the H.264 profile and level (resolution and bit-rate class); packetization-mode 0 or 1 says how NAL units are packed into RTP.",
    source: "RFC 6184 §8.1",
    fields: { params: "Parameters" },
  },
  {
    id: "sdp.fmtp",
    kind: "sdp-line",
    match: /^a=fmtp:(?<pt>\d+) (?<params>.+)$/,
    title: "Payload {pt}: format parameters",
    text: "Codec-specific parameters for payload type {pt}; the meaning depends on the codec named in its a=rtpmap line.",
    source: "RFC 8866 §6.15",
    fields: { params: "Parameters" },
  },

  // ----- packetization and direction -----
  {
    id: "sdp.ptime",
    kind: "sdp-line",
    match: /^a=ptime:(?<ms>\d+)$/,
    title: "ptime: {ms} ms of audio per packet",
    text: "Preferred packet duration. VoLTE uses 20 ms (one speech frame per RTP packet); the sender should follow the value received from the other side.",
    source: "RFC 8866 §6.4; TS 26.114 §7.4.2",
  },
  {
    id: "sdp.maxptime",
    kind: "sdp-line",
    match: /^a=maxptime:(?<ms>\d+)$/,
    title: "maxptime: at most {ms} ms per packet",
    text: "Longest packet the receiver accepts. VoLTE UEs commonly send 240 (up to 12 AMR frames including redundancy).",
    source: "RFC 8866 §6.5; TS 26.114 §7.4.2",
  },
  {
    id: "sdp.dir.sendrecv",
    kind: "sdp-line",
    match: /^a=sendrecv$/,
    title: "sendrecv: two-way media",
    text: "Normal two-way media; also the default when no direction attribute is present.",
    source: "RFC 8866 §6.7.2; RFC 3264 §6.1",
  },
  {
    id: "sdp.dir.sendonly",
    kind: "sdp-line",
    match: /^a=sendonly$/,
    title: "sendonly: the sender puts the call on hold",
    text: "This side will send but not receive media, which is how a UA puts the other party on hold (music on hold possible). The answer then says recvonly.",
    severity: "warn",
    source: "RFC 8866 §6.7.3; RFC 3264 §8.4",
  },
  {
    id: "sdp.dir.recvonly",
    kind: "sdp-line",
    match: /^a=recvonly$/,
    title: "recvonly: receive only",
    text: "This side will receive but not send media, usually the answer to a hold (sendonly) offer.",
    severity: "warn",
    source: "RFC 8866 §6.7.1; RFC 3264 §6.1",
  },
  {
    id: "sdp.dir.inactive",
    kind: "sdp-line",
    match: /^a=inactive$/,
    title: "inactive: no media in either direction",
    text: "Neither side sends media: both on hold, or a UE waiting for QoS preconditions before starting media. Our P-CSCF's route[NATMANAGE] rewrites the first a=inactive of an SDP to a=sendrecv (workaround for UEs without preconditions), so the other side of the P-CSCF may see sendrecv.",
    severity: "warn",
    source:
      "RFC 8866 §6.7.4; RFC 3264 §8.4; EasyIMS kamailio_pcscf/route/rtp.cfg",
  },

  // ----- preconditions -----
  {
    id: "sdp.precond.curr",
    kind: "sdp-line",
    match:
      /^a=curr:qos (?<tag>local|remote|e2e) (?<dir>none|send|recv|sendrecv)$/i,
    title: "Current QoS ({tag}): {dir}",
    text: 'Current resource status, from the SDP sender\'s view: for the {tag} segment, resources are reserved in direction "{dir}" (none = no bearer yet). The callee must not ring until current meets desired. Our P-CSCF removes these lines from offers of real UEs and from INVITEs to a terminating UE.',
    source:
      "RFC 3312 §5; RFC 4032; EasyIMS kamailio_pcscf/route/rtp.cfg, route/mt.cfg",
    fields: { tag: "Segment", dir: "Reserved direction" },
  },
  {
    id: "sdp.precond.des",
    kind: "sdp-line",
    match:
      /^a=des:qos (?<strength>mandatory|optional|none|failure|unknown) (?<tag>local|remote|e2e) (?<dir>none|send|recv|sendrecv)$/i,
    title: "Desired QoS: {strength} {tag} {dir}",
    text: 'Desired resource status: reservation for the {tag} segment in direction "{dir}" is {strength}. mandatory means the session must not proceed (no alerting) until it is met; failure means the precondition could not be met.',
    source: "RFC 3312 §5; RFC 4032",
    fields: { strength: "Strength", tag: "Segment", dir: "Direction" },
  },
  {
    id: "sdp.precond.conf",
    kind: "sdp-line",
    match:
      /^a=conf:qos (?<tag>local|remote|e2e) (?<dir>none|send|recv|sendrecv)$/i,
    title: "Confirm QoS ({tag}): {dir}",
    text: 'Asks the other side to send an updated offer (normally UPDATE) when its resources for direction "{dir}" are reserved.',
    source: "RFC 3312 §5; RFC 4032",
    fields: { tag: "Segment", dir: "Direction" },
  },

  // ----- RTCP -----
  {
    id: "sdp.rtcp",
    kind: "sdp-line",
    match: /^a=rtcp:(?<port>\d+)(?: IN (?<af>IP4|IP6) (?<addr>\S+))?$/,
    title: "RTCP on port {port}",
    text: "Port for RTCP (control and quality reports) when it is not simply the RTP port + 1. rtpengine adds this line with its own RTCP port when it rewrites the SDP.",
    source: "RFC 3605",
  },
  {
    id: "sdp.rtcp-mux",
    kind: "sdp-line",
    match: /^a=rtcp-mux$/,
    title: "rtcp-mux: RTP and RTCP on one port",
    text: "The sender can multiplex RTCP onto the RTP port. Usual for WebRTC; rtpengine can accept or remove it per side.",
    source: "RFC 5761 §5.1",
  },
  {
    id: "sdp.rtcp-fb",
    kind: "sdp-line",
    match: /^a=rtcp-fb:(?<pt>\*|\d+) (?<fb>.+)$/,
    title: "RTCP feedback for {pt}: {fb}",
    text: "Early feedback the receiver may send (AVPF profile): nack (lost packets), nack pli (picture loss), ccm fir (full intra frame request), trr-int (minimum report interval), goog-remb/transport-cc (bandwidth estimation).",
    source: "RFC 4585 §4.2; RFC 5104",
  },

  // ----- ICE -----
  {
    id: "sdp.ice.candidate",
    kind: "sdp-line",
    match:
      /^a=candidate:(?<foundation>\S+) (?<comp>\d+) (?<transport>\S+) (?<prio>\d+) (?<addr>\S+) (?<port>\d+) typ (?<typ>host|srflx|prflx|relay)(?: .*)?$/i,
    title: "ICE {typ} candidate {addr|who}:{port}",
    text: "An address where this side might receive media, tested with STUN connectivity checks (host = local interface, srflx = public address seen by a STUN server, relay = TURN relay). Component 1 is RTP, 2 is RTCP. rtpengine adds its own candidates toward sides with ICE=force and strips ICE with ICE=remove, per the P-CSCF media mode (rm).",
    source:
      "RFC 8445 §5.1; RFC 8839 §5.1; EasyIMS kamailio_pcscf/route/rtp.cfg",
    fields: {
      comp: "Component",
      transport: "Transport",
      prio: "Priority",
      typ: "Type",
    },
  },
  {
    id: "sdp.ice.credentials",
    kind: "sdp-line",
    match: /^a=(?<attr>ice-ufrag|ice-pwd):/,
    title: "ICE {attr}",
    text: "Per-session username fragment and password used to authenticate the ICE connectivity checks. They are generated per call and are not subscriber credentials.",
    severity: "muted",
    source: "RFC 8839 §5.4",
  },
  {
    id: "sdp.ice.other",
    kind: "sdp-line",
    match:
      /^a=(?<attr>ice-options|ice-lite|end-of-candidates|remote-candidates|ice-mismatch)(?::.*)?$/,
    title: "ICE: {attr}",
    text: "ice-options lists ICE extensions (for example trickle); ice-lite means the side only answers checks (servers such as rtpengine can act this way); end-of-candidates says no more candidates follow; remote-candidates confirms the chosen pair; ice-mismatch reports that the c=/m= address matched no candidate.",
    source: "RFC 8839 §5.2-5.7",
  },

  // ----- grouping, labels, security -----
  {
    id: "sdp.mid",
    kind: "sdp-line",
    match: /^a=mid:(?<mid>\S+)$/,
    title: "Media id {mid}",
    text: "Names this m= line so a=group (for example BUNDLE) and other attributes can refer to it.",
    source: "RFC 5888 §4",
  },
  {
    id: "sdp.group",
    kind: "sdp-line",
    match: /^a=group:(?<sem>\S+)(?<ids>(?: \S+)*)$/,
    title: "Media group {sem}:{ids}",
    text: "Groups m= lines by their a=mid: BUNDLE means they share one transport (one port), LS means lip synchronization.",
    source: "RFC 5888 §5; RFC 9143",
  },
  {
    id: "sdp.label",
    kind: "sdp-line",
    match: /^a=label:(?<label>\S+)$/,
    title: "Media label {label}",
    text: "Opaque label for this media stream so it can be referenced from outside the SDP (for example by a conference server or a floor-control protocol).",
    source: "RFC 4574",
  },
  {
    id: "sdp.crypto",
    kind: "sdp-line",
    match: /^a=crypto:(?<tag>\d+) (?<suite>\S+) /,
    title: "SRTP key (SDES) {suite}",
    text: "Security description: the SRTP crypto suite and master key for this stream, sent in the signalling. Only safe when the signalling itself is encrypted (TLS or IPsec). rtpengine terminates it for the TLS side (rm 1/2).",
    source: "RFC 4568 §9",
  },
  {
    id: "sdp.fingerprint",
    kind: "sdp-line",
    match: /^a=(?<attr>fingerprint|setup|tls-id):/,
    title: "DTLS-SRTP {attr}",
    text: "DTLS-SRTP keying (WebRTC): fingerprint is the hash of the certificate the peer will present, setup says which side starts the DTLS handshake (active, passive, actpass). rtpengine uses DTLS=passive toward secure WebSocket clients (rm 5/6).",
    source:
      "RFC 8122 §5; RFC 4145 §4; RFC 5763; EasyIMS kamailio_pcscf/route/rtp.cfg",
  },
  {
    id: "sdp.ssrc",
    kind: "sdp-line",
    match: /^a=ssrc:(?<ssrc>\d+)(?: .*)?$/,
    title: "SSRC {ssrc}",
    text: "Declares an RTP synchronization source (stream id) the sender will use, optionally with attributes such as cname.",
    source: "RFC 5576 §4.1",
  },
  {
    id: "sdp.extmap",
    kind: "sdp-line",
    match: /^a=extmap:(?<id>\d+)(?:\/\w+)? (?<uri>\S+)/,
    title: "RTP header extension {id}: {uri}",
    text: "Maps RTP header extension id {id} to the extension named by the URI (for example audio level or video orientation, which MTSI video uses for rotation).",
    source: "RFC 8285 §5; TS 26.114 §7.4.5",
  },

  // ----- fallbacks -----
  {
    id: "sdp.a",
    kind: "sdp-line",
    match: /^a=(?<attr>[^:\s]+)(?::(?<val>.*))?$/,
    title: "Attribute {attr}",
    text: "An SDP attribute; its meaning is defined by the attribute name. Unknown attributes are ignored by receivers.",
    source: "RFC 8866 §5.13",
  },
  {
    id: "sdp.line",
    kind: "sdp-line",
    match: /^(?<type>[a-z])=(?<val>.*)$/,
    title: "SDP {type}= line",
    text: "A line of the session description; the letter gives its type.",
    severity: "muted",
    source: "RFC 8866 §5",
  },
];
