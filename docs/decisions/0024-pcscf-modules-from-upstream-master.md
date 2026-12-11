# ADR-0024: Build the P-CSCF's Kamailio modules from upstream master

- **Status:** Accepted (owner, 2026-12-11: "if we have to compile and integrate the fix ourselves we will"; include the SPI fix)
- **Date:** 2026-12-11
- **Deciders:** project owner, architect
- **Amends:** [ADR-0022](0022-align-with-reference-vm103.md) (Kamailio from the Ubuntu archive)

## Context

Ubuntu 26.04 ships Kamailio 6.0.5. Its `ims_ipsec_pcscf` mishandles the IPsec
tunnel life cycle:

- on re-authentication it offers the SPIs of the tunnel in use again, so the
  UE cannot install the new SA set and the REGISTER fails. Measured on
  VM 110: sipp_ipsec's re-authentication got "File exists" for the UE's
  SA to the P-CSCF's protected server port;
- it stores a 401 tunnel's parameters, and subscribes to the contact's expiry
  to remove it, only for UEs whose REGISTER comes from port 5060 (upstream:
  "destroy_ipsec_tunnel() leaves SAs" for the others), so SAs and SPI pairs
  leak; once `ipsec_max_connections` pairs are gone every REGISTER gets 503;
- the only general clean-up, `ipsec_reconfig()`, wipes every SA, policy and
  SPI when a REGISTER arrives while no contact is stored at all. It hides
  the leak in a small lab and never runs on a P-CSCF in service.

The owner has met stale IPsec state in other projects too. Upstream fixed all
of this on master in 2026 (port requirement, tunnel hand-over per TS 33.203
7.4, SPIs apart from the UE's per 7.2, restore after restart); none of it is
in a 6.0.x or 6.1.x release. The fix changes structures that
`ims_usrloc_pcscf`, `ims_registrar_pcscf` and `ims_qos` share.

## Decision

EasyIMS builds `ims_ipsec_pcscf`, `ims_usrloc_pcscf`, `ims_registrar_pcscf`
and `ims_qos` from one pinned upstream master commit, inside Ubuntu's own
kamailio source package (so version string and compile flags match the core),
ships them in the release, installs them to `/usr/lib/easyims/kamailio`
(first in the P-CSCF's `mpath`) only on the kamailio package they were built
for, and holds the kamailio packages. The rest of Kamailio stays Ubuntu's.
Details and the commit list: `packaging/kamailio/README.md`.

## Consequences

- Kamailio upgrades become an EasyIMS release step: rebuild for the new
  package, re-run the VoLTE tests, release. Until then the packages stay held.
- `pcscf_location` uses upstream's table version 10; it is recreated before
  each P-CSCF start in the layout of the modules that load.
- Without the EasyIMS modules (e.g. a kamailio version they were not built
  for) the P-CSCF falls back to Ubuntu's, and the prerequisites say so.
- `ims_qos_npn` must not be loaded with these modules.
- Drop this once a Kamailio release that Ubuntu ships contains the fixes.
