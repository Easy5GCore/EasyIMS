# ADR-0006: RTPengine 26.0 LTS, two instances, anchoring on by default, opt-in transcoding pack

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 baseline: archive packages, MariaDB, Rx+N5 script, DNS-less default).
- **Amended by [ADR-0025](0025-pstn-asterisk-gateway.md)** (2026-12-12): there is no `rtpengine@interconnect` and no `libavcodec-extra` codec pack. The Asterisk PSTN gateway is the TrGW and does the AMR transcoding.
- **Status:** Accepted as amended. Built: one rtpengine from the Ubuntu archive (`rtpengine-daemon.service`, ng control on loopback) anchors UE media at the P-CSCF. Verified: it carried the media of the real-phone calls of 2026-12-13 ([working baseline](../../test/lab/vms/BASELINE-2026-12-13.md)) and of the dev lab's two-way calls
- **Date:** 2026-12-10
- **Research** (local notes, not published): `05-rtpengine.md`
- **Architecture:** [06-media-rtpengine.md](../architecture/06-media-rtpengine.md)

## Context

- RTPengine now uses year-based LTS branches. mr26.0 is the current LTS.
- Kernel forwarding is `nft_rtpengine` (DKMS), with a userspace fallback.
- There is no config reload: SIGHUP exits the daemon.
- VoLTE UEs use AMR, AMR-WB and EVS, while carriers usually need G.711. Encoding AMR needs `libavcodec-extra` (GPLv3), and EVS needs an operator-supplied library under active patent pools.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Two instances (access, interconnect)** | Restart and fault isolation. Separate port ranges and firewall sets. Transcoding libraries confined to the carrier side. Matches the "separate PSTN subsystem" requirement | Double relay for PSTN calls; two units |
| One instance with several interfaces | One process | Any media config change drops all calls. Transcoding mixed into the access path |
| No anchoring for UE↔UE calls | Less load | No RTP statistics, unpredictable media addresses, no announcements |

## Decision

- **Version:** rtpengine **26.0 LTS** from dfx.at, mirrored and pinned.
- **Instances:** two, `rtpengine@access` and `rtpengine@interconnect`, with loopback ng control. *(Amended by ADR-0025: one instance, the access one. PSTN media crosses the Asterisk gateway instead.)*
- **Kernel forwarding:** used with fallback allowed, and the mode shown in the UI.
- **Anchoring:** UE media is anchored at the P-CSCF by default, with a profile setting for direct media.
- **Transcoding:** only on the interconnect instance, via an **opt-in codec pack** (`libavcodec-extra`) the admin accepts with a licence and patent notice. EVS is bring-your-own library and is never bundled. *(Amended by ADR-0025: rtpengine does not transcode. The gateway transcodes with Asterisk's `codec_amr`, on by default with a licence notice. EVS is not available.)*
- **Redis persistence:** off in v1.

## Consequences

- The UI must state which calls each instance restart drops.
- CI builds the DKMS module against every supported kernel. Kernels 7.1 and later need commit `36a347e` (mr26.3) or a backport.
- Phase 8 verifies with pcaps that Rx/N5 flow descriptions stay correct with anchored media (R-15).
- Without the codec pack, AMR-only UEs cannot reach G.711-only carriers. The carrier wizard detects and explains this. *(Amended by ADR-0025: with the gateway's AMR transcoding on, they can; with it off, the IMS leg offers G.722 and G.711 only.)*
