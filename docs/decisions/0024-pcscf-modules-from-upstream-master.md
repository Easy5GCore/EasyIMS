# ADR-0024: Build the P-CSCF's Kamailio modules from upstream master

- **Status:** Accepted (owner, 2026-12-11: "if we have to compile and integrate the fix ourselves we will"; include the SPI fix). Built: `packaging/kamailio/build-pcscf-modules.sh` runs at install time; the real-phone baseline of 2026-12-13 ran on it ([working baseline](../../test/lab/vms/BASELINE-2026-12-13.md))
- **Date:** 2026-12-11
- **Deciders:** project owner, architect
- **Amends:** [ADR-0022](0022-align-with-reference-vm103.md) (Kamailio from the Ubuntu archive)
- **Extended (2026-12-11 to 2026-12-14):** the same build now compiles twelve modules, with patches 0001–0035 and 0040. Besides the four P-CSCF modules, it builds Ubuntu's own `ims_auth`, `auth` and `cdp` with patches 0003–0005 (no secrets in the log; cdp's peer socket race), and Kamailio's `nghttp2`, which Ubuntu does not package, with patches 0006–0008 (h2c; no second reply). `nghttp2` serves the PCF's N5 notifications ([ADR-0009](0009-policy-rx-n5.md#amendment-2026-12-12-n5-as-built)). Later patches build Ubuntu's own `ims_registrar_scscf`, `ims_usrloc_scscf`, `ims_dialog` and `ims_charging` too (S-CSCF fixes, no leaked dialogs, online charging). Details: [`packaging/kamailio/README.md`](../../packaging/kamailio/README.md)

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

EasyIMS owns its host components; users do not upgrade them. The installer
builds `ims_ipsec_pcscf`, `ims_usrloc_pcscf`, `ims_registrar_pcscf` and
`ims_qos` on the target, from upstream sources vendored at one pinned master
commit (`packaging/kamailio/upstream`), inside Ubuntu's source package of the
installed kamailio version, configured as Ubuntu's `debian/rules` configures
it (so version string and compile flags match the core; the build checks
both). It installs them to `/usr/lib/easyims/kamailio` (first in the
P-CSCF's `mpath`) and holds the kamailio packages. No compiled code is
shipped, and no Docker is involved. The rest of Kamailio stays Ubuntu's.
Details and the commit list: `packaging/kamailio/README.md`.

## Consequences

- The installer needs Ubuntu's archive (deb-src) and briefly a compiler; the
  build dependencies it adds are removed again.
- Kamailio upgrades become an EasyIMS release step: vendor newer upstream
  sources if needed, re-run the VoLTE tests, release. The packages stay held.
- `pcscf_location` uses upstream's table version 10, recreated before a
  P-CSCF start only when its layout does not match the modules that load.
- Registrations survive P-CSCF restarts: the contacts stay in
  `pcscf_location`, the modules take their IPsec tunnels over, and the config
  refills its IPsec client list from the table.
- Without the EasyIMS modules the P-CSCF falls back to Ubuntu's (contacts
  then cleared at each start), and the prerequisites say so.
- `ims_qos_npn` must not be loaded with these modules.
- Drop this once a Kamailio release that Ubuntu ships contains the fixes.
