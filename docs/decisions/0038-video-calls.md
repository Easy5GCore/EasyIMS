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
   Blocking is done where every call passes and where re-INVITEs are seen, the P-CSCF's media
   relay: rtpengine gets `sdp-media-remove=video` on offers, answers and in-dialog messages (the
   m-line stays with port 0), and the Rx/N5 request leaves the video component out. The cap bounds
   the N5 media component's bandwidth (`marBwDl`/`marBwUl`) to the lower of the phone's `b=AS` and
   the cap. Rx takes its bandwidth from the SDP inside `ims_qos`; the cap does not reach it.
   Both are rendered as `VIDEO_BLOCK` and `VIDEO_MAX_KBPS` and, like all P-CSCF script changes,
   apply with a P-CSCF restart.
4. **Requirements sheet:** a row for the QCI 2 / 5QI 2 PCC rule (and the RAN's QCI 2 bearer),
   shown unless video is blocked.
5. **Trace:** the dialog list shows a Video badge when a video stream was offered and accepted
   (stored as `trace_dialogs.video`, a bit mask of offered and answered).

## Consequences

- The cap is a request to the core, not enforcement: the core's PCC rule decides.
- Blocking costs a P-CSCF restart to apply.
- Real-phone video is not covered by the lab (UERANSIM cannot modify PDU sessions, and the lab has no video UE).
