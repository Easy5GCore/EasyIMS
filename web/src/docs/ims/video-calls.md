---
title: Video calls
summary: How video calls (ViLTE and ViNR) travel through EasyIMS, what falls back to audio, and the Video calls setting.
order: 12
routes: [/ims]
settings: ["define:VIDEO_BLOCK", "define:VIDEO_MAX_KBPS"]

tags: [video, vilte, vinr, qci2, 5qi2, sdp, bandwidth, h264]
---

A video call is an ordinary call whose SDP also has an `m=video` stream. EasyIMS passes it between
phones, relays its RTP through the media relay (rtpengine), and asks the packet core for a second
bearer (QCI 2 on 4G, 5QI 2 on 5G) for it, next to the voice bearer.

## What happens where

| Part | Video behaviour |
|---|---|
| P-CSCF | Reads the video stream (ports, `b=AS`) and adds a VIDEO media component to the Rx or N5 request. |
| Media relay | Relays the video RTP and RTCP both ways. |
| Call forwarding | The forwarded leg carries the same SDP; video follows. |
| PSTN gateway, conference | Audio only: they answer the video stream with port 0 and the call goes on as audio. |
| Charging | Video calls use the video service identifier and rating group (Charging settings). |

## The setting

IMS setup, Services, **Video calls**:

- **Allow video calls.** Off makes the MMTel application server refuse every video stream (port 0)
  in new calls and re-INVITEs; callers see the stream refused and talk audio only. It needs MMTel
  on, because the application server is where it is done.
- **Video bandwidth cap.** The most the P-CSCF asks the 5G core to reserve for one video stream: the
  phone's own `b=AS` or this value, whichever is lower. The core's PCC rule still decides.

Changing the cap restarts the P-CSCF when deployed; blocking restarts the application server.

## What the packet core needs

A QCI 2 / 5QI 2 PCC rule (no flows) in the `ims` session, and a RAN that supports a QCI 2 bearer.
The requirements sheet lists it unless video is blocked.

## In the trace

A call that offered and accepted a video stream has a **Video** badge in the SIP trace list.
