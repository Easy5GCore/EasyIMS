---
title: Building a test lab
summary: A small, isolated network to learn and test EasyIMS on, with a RAN, Open5GS, programmable SIMs and test phones.
order: 3
tags: [lab, test plmn, 001/01, sim, usim, isim, sdr, small cell, testing]
---

A lab lets you learn how IMS behaves, test a change before it reaches users, and reproduce a
problem with full traces. It does not need to be big: one radio, two hosts and two phones show
everything that matters.

![A minimal lab on one LAN](img/getting-started-lab.svg "A RAN, an Open5GS host, the EasyIMS appliance and a workstation on one LAN, with the UE pool routed via the Open5GS host.")

## The parts

| Part | What to use | Notes |
|---|---|---|
| Radio | An LTE eNodeB or 5G gNodeB: a small cell, or an SDR with open-source RAN software | It must support a QCI 1 (or 5QI 1) bearer for voice. |
| Packet core | Open5GS on its own host or VM | EasyIMS gives you the configuration snippets for your release. |
| IMS | The EasyIMS appliance on its own host or VM | Ubuntu 26.04, amd64, 4 GB of RAM, 8 GB of disk at least. |
| SIMs | Programmable USIM or ISIM cards whose K and OPc you set | Write the test PLMN 001/01 into them. |
| Phones | Handsets that allow VoLTE on a network they don't know | Many need VoLTE switched on in settings; some need an IMS profile for the PLMN. |
| Workstation | Any browser on the LAN | For the web interface on port 8443. |

### SIMs

The SIM holds the IMSI, the subscriber key **K**, and **OPc** (or the operator key OP from which
OPc is derived). Its authentication algorithm, Milenage, runs on the card; the HSS runs the same
algorithm with the same keys. If the keys differ, the phone can't authenticate, to the packet core
or to the IMS.

A card with an **ISIM** application carries its own IMS identities. A card with only a USIM works
too: the phone derives its IMS private identity from the IMSI as `<IMSI>@ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org`,
which is exactly the identity EasyIMS provisions. See
[Subscribers and the HSS](/docs/ims/subscribers-and-hss#identities).

> [!IMPORTANT]
> Use the test PLMN **001/01** (MCC 001, MNC 01) in a lab, or a PLMN you are licensed for. The
> EasyIMS defaults already use 001/01, so the IMS domain becomes
> `ims.mnc001.mcc001.3gppnetwork.org`.

### Phones

Phones decide on their own whether to use VoLTE. A phone that has VoLTE off, or that doesn't
trust an unknown network for VoLTE, never opens the `ims` session and never sends a REGISTER. When a
phone stays silent:

- switch VoLTE or "4G calling" on in its settings;
- check that the `ims` APN exists in the phone (some phones need it added by hand);
- for 5G calls, check that the phone has voice over NR (VoNR) turned on: many phones (Pixels on a
  test PLMN, for example) don't, and the radio then refuses their voice flow;
- prefer models known to work with private networks, and keep a note of which ones do.

## Addressing

Use separate, clearly documented ranges. The diagrams in this guide use:

| What | Example |
|---|---|
| Lab LAN | `198.51.100.0/24` |
| Open5GS host | `198.51.100.20` |
| EasyIMS (P-CSCF and media) | `198.51.100.30` |
| RAN | `198.51.100.40` |
| UE IMS pool (the `ims` session) | `203.0.113.0/24` |

The UE pool lives on the Open5GS host (its UPF). EasyIMS needs a static route for it:
**Network → Routes → UE pool routing**, pool `203.0.113.0/24` via `198.51.100.20`. The UPF must
forward the pool without NAT, so the P-CSCF sees each phone's real address. See
[Routing](/docs/network/routing) and [Packet core integration](/docs/ims/packet-core-integration).

> [!TIP]
> Give the `ims` session its own pool, separate from the internet session's pool. Then the route,
> the firewall rules and the traces all describe exactly the IMS traffic.

## Bring it up

1. Install Open5GS and get phones attached with data working on the internet APN.
2. Install EasyIMS and follow [First setup](/docs/getting-started/first-setup).
3. Apply the snippets from the **Packet core** page to Open5GS and run the checks.
4. Import the subscribers from Open5GS, so the keys are identical.
5. Turn VoLTE on in the phones and watch the **SIP trace**.

## Testing without phones

A SIP test client that supports IMS AKA and IPsec can register and call like a phone, which is handy
for load and regression tests. Keep in mind that it reaches the P-CSCF directly, not through the
packet core: there is no `ims` session, so no QoS request can succeed for it. Either test with Rx
and N5 off, or accept that calls are released when the QoS request fails.

> [!NOTE]
> The IPsec switch in the wizard can be turned off for test clients that can't do IPsec. Leave it
> on for real handsets: VoLTE phones expect it. The few that register without IPsec (some Samsung
> phones, with Digest AKAv2-MD5) still register with it on, as long as **Accept AKAv2-MD5 phones**
> stays on. See [Registration and security](/docs/ims/registration-and-security#ims-aka-authentication-with-the-sim).

## Good lab habits

- **Keep the lab isolated** from production networks and from the real PLMN. Radios on a test PLMN
  still transmit; respect the spectrum rules where you are.
- **Write down every SIM's IMSI, MSISDN and keys** in a safe place. EasyIMS never shows keys again
  once they are stored.
- **Change one thing at a time**, and keep the SIP trace of the last good run for comparison.
- **Snapshot the virtual machines** before larger changes. EasyIMS keeps the previous configuration
  files for every deploy, but a snapshot also covers the packet core.
- **Use the Health page and the Packet core checks** after every change; they catch most
  configuration mistakes before a phone does.

## See also

- [First setup](/docs/getting-started/first-setup)
- [Packet core integration](/docs/ims/packet-core-integration)
- [Registration and security](/docs/ims/registration-and-security)
- [Troubleshooting](/docs/operations/troubleshooting)
