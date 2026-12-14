# ADR-0038: Video calls (ViLTE / ViNR): pass, police and verify

- **Status:** Accepted (phase 7 plan). Built; lab results in the amendment at the end.
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** ADR-0022 (Rx and N5), ADR-0025 (PSTN gateway), ADR-0029 (MMTel, conference focus), ADR-0031 (charging), ADR-0008 (the packet core is never controlled)

## Context

The P-CSCF scripts already parse `m=video`, ask the core for a video media component (Rx through
`ims_qos`, N5 with `medType VIDEO`), rtpengine relays any media type, and charging has a video
service identifier. None of it had been run end to end, and the audio-only parts (the Asterisk PSTN
gateway, the conference focus) had no stated behaviour for an offer with video.

## Decision

1. **Video passes by default.** A site saved before this decision behaves as before.
2. **Audio-only functions decline video.** Both Asterisk instances allow audio codecs only, so
   they answer a video m-line with port 0 and the call goes on as audio. A unit test keeps video
   codecs out of their configuration.
3. **Site setting "Video calls"** (IMS setup, Services): *Allow video calls* and a *bandwidth cap*.
   Blocking is done in the TAS (`VIDEO_BLOCK`, route `VIDEO_POLICY`): the port of every video m-line
   of an INVITE or UPDATE that passes it is set to 0, the way a phone refuses a stream, in new calls
   and re-INVITEs; the P-CSCFs then see a refused stream and ask the core for no video bearer. It
   needs MMTel on. (rtpengine's `sdp-media-remove` was tried first and rejected: the Kamailio module
   cannot pass it, and rtpengine drops the m-line instead of refusing it, which breaks the answer's
   stream count.) The cap (`VIDEO_MAX_KBPS`, P-CSCF) bounds the N5 media component's bandwidth
   (`marBwDl`/`marBwUl`) to the lower of the phone's `b=AS` and the cap. Rx takes its bandwidth from
   the SDP inside `ims_qos`; the cap does not reach it.
4. **Requirements sheet:** a row for the QCI 2 / 5QI 2 PCC rule (and the RAN's QCI 2 bearer),
   shown unless video is blocked.
5. **Trace:** the dialog list shows a Video badge when a video stream was offered and accepted
   (stored as `trace_dialogs.video`, a bit mask of offered and answered).

## Consequences

- The cap is a request to the core, not enforcement: the core's PCC rule decides.
- Blocking needs the TAS and costs a TAS restart to apply; a cap change restarts the P-CSCF.
- Real-phone video is not covered by the lab (UERANSIM cannot modify PDU sessions, and the lab has no video UE).

## Amendment: dev-lab results

- Blocking through rtpengine (`sdp-media-remove`) was tried and dropped: the Kamailio module cannot pass the flag and rtpengine removes the m-line rather than refusing it. The TAS now sets video m-line ports to 0 (INVITE and UPDATE, before `record_route()`).
- A refused video stream made rtpengine write `c=IN IP4 0.0.0.0`, which broke the audio flow address in N5; the P-CSCF now takes the address from the audio stream.
