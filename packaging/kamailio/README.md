# P-CSCF Kamailio modules

EasyIMS runs Ubuntu's Kamailio packages, except for four P-CSCF modules it
rebuilds from upstream master: `ims_ipsec_pcscf`, `ims_usrloc_pcscf`,
`ims_registrar_pcscf` and `ims_qos`.

## Why

Ubuntu 26.04 ships Kamailio 6.0.5 (January 2026). Its `ims_ipsec_pcscf`:

- re-offers the SPIs of the tunnel in use when it re-authenticates a UE, so
  the UE cannot install the new SA set and the REGISTER fails (on VM 110:
  sipp_ipsec "File exists");
- stores a 401 tunnel's parameters, and subscribes to the contact's expiry to
  remove it, only when the UE's REGISTER came from port 5060. Nothing requires
  a UE to use 5060; for the others SAs and SPI pairs leak, and once
  `ipsec_max_connections` pairs are gone every REGISTER gets 503 (Create ipsec
  failed). Its only general clean-up, `ipsec_reconfig()`, wipes all IPsec
  state when a REGISTER arrives while no contact is stored at all: it hides
  the leak in a lab and never runs on a P-CSCF in service.

Upstream fixed this and the rest of the tunnel life cycle on master only
(none of it is in 6.0.x or 6.1.x):

| commit | fix |
|---|---|
| cc2d733d92 | remove the port 5060 requirement |
| b04b4f15be | free the leaked `ipsec_t` in `ipsec_create()` |
| 3a6d0181ce | keep the registered tunnel until the new one is used (TS 33.203 7.4) |
| 2e5ff09367 | keep the P-CSCF's SPIs apart from the UE's (TS 33.203 7.2) |
| 3f7c9c6a91 | restore the tunnels after a restart |
| 817e5f3e59 | `ipsec_forward()` for local requests to a UE |
| c34c075200 | AES-GCM and AES-GMAC (TS 33.203) |

The new tunnel handling changes structures `ims_usrloc_pcscf` shares with
`ims_registrar_pcscf` and `ims_qos`, so all four come from the same upstream
commit. They also carry the double-free and bounds fixes released in 6.0.6+.
`ims_qos_npn` uses the same structures and is not rebuilt: the P-CSCF does
not load it, and it must not be loaded.

## Build

`make kamailio-pcscf` (Docker, on the build machine only) unpacks Ubuntu's
source package for the pinned `KAM_DEB`, replaces the four modules' `.c` and
`.h` files with upstream's at `PIN`, applies `patches/` (master code that
6.0.5's core does not offer yet: the Min-Requested-Bandwidth AVP codes and
`get_body_str()`, copied from upstream), builds the package with Ubuntu's own
rules, and keeps the four modules, upstream's `ims_usrloc_pcscf-create.sql`
and `BUILD_INFO` in `build/kamailio-pcscf`. Using Ubuntu's rules gives the
modules the core's exact version string and compile flags, which Kamailio
checks at load time. `make dist` adds them to the release.

## Install

`install-pcscf-modules.sh` (run by `install.sh`) installs them to
`/usr/lib/easyims/kamailio` only when the installed `kamailio` package is the
one they were built for, all four together, and then holds the kamailio
packages: an upgraded core would refuse them. The P-CSCF's `mpath` lists that
directory first; without it Ubuntu's modules load.

Upstream's `pcscf_location` is table version 10 (Ubuntu's is 7).
`pcscf-location-reset`, run before every P-CSCF start, recreates the table in
the layout of the modules that will load. It holds nothing across restarts.

## Updating

When Ubuntu publishes a new kamailio package, or to take newer upstream
fixes: set `KAM_DEB`/`PIN` in `build-pcscf-modules.sh`, rebuild, run the
VoLTE tests, release. Drop all of this once a Kamailio release that Ubuntu
ships contains the commits above.
