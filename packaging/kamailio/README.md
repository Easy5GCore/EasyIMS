# P-CSCF Kamailio modules

EasyIMS runs Ubuntu's Kamailio packages, except for four P-CSCF modules it
rebuilds from upstream master: `ims_ipsec_pcscf`, `ims_usrloc_pcscf`,
`ims_registrar_pcscf` and `ims_qos`.

## Why

Ubuntu 26.04 ships Kamailio 6.0.5 (January 2026). Its `ims_ipsec_pcscf`:

- re-offers the SPIs of the tunnel in use when it re-authenticates a UE, so
  the UE cannot install the new SA set and the REGISTER fails (on the reference lab:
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

## Also: no secrets in the log

The same build compiles Ubuntu's own `ims_auth` and `auth` with
`patches/0003` and `0004`: `ims_auth` logged the expected digest response and
HA1 at INFO on every REGISTER (for SIP-digest subscribers HA1 is the password
equivalent), and at DEBUG also XRES and CK; `auth` logged HA1 at DEBUG. The
patched modules log the outcome only. The S-CSCF's and P-CSCF's `mpath` list
EasyIMS's directory first.

## Also: cdp's peer socket race

The same build also compiles Ubuntu's own `cdp` with `patches/0005`,
upstream's fix 7cfedf9223 (master; 55b8ad8594 on the 6.0 branch, in no
release Ubuntu ships yet). The cdp timer process connects to a Diameter peer
and passes the socket to the peer's receiver process, which sends the CER.
6.0.5's timer then stored its own descriptor number in the shared peer too;
when the receiver had already stored its own, the CER went to
`getsockname()` with the timer's number ("I_Snd_CER(): Error on finding local
host address > Socket operation on non-socket"), was not sent, and the peer
was connected again. On the reference lab that happened on a few in 1000 CSCF starts,
towards the HSS and the PCRF. All three CSCFs load this `cdp`: their `mpath`
lists EasyIMS's directory first.

## Also: nghttp2, for the PCF's N5 notifications

With N5 on, the PCF sends the P-CSCF its notifications for an application
session: `POST {notifUri}/terminate` when the UE's PDU session ends, and
`POST {notifUri}/notify` for subscribed events (TS 29.514 5.5.1). The
P-CSCF answers them with Kamailio's `nghttp2` module, which Ubuntu does not
package. The same build compiles it from Ubuntu's 6.0.5 source with three
upstream fixes (master only, in no release Ubuntu ships yet):

| patch | commit | fix |
|---|---|---|
| 0006 | bcfe1d1538 | serve cleartext HTTP/2 with prior knowledge (h2c) when no TLS key is set: 6.0.5 only accepted TLS with ALPN, and SBI peers such as the Open5GS PCF use `http://` |
| 0007 | 2397e1eeb0 | no second (default 204) response after the script replied |
| 0008 | a081e8795e | `nghttp2_reply()` outside its event route, or twice, returns an error instead of crashing or corrupting the stream |

It links `libnghttp2` and `libevent`/`libevent_openssl`; the build script
installs those runtime libraries (`libnghttp2-14`, `libevent-2.1-7t64`,
`libevent-openssl-2.1-7t64`) as wanted packages, so the clean-up of the
build dependencies keeps them. Only a P-CSCF with N5 on loads the module.

## Also: the whole `ipsec_forward()` flags value

`patches/0009` (EasyIMS's own; upstream master has the same code): the
wrappers of `ipsec_create()` and `ipsec_forward()` read their flags
parameter, an unsigned int, through a char pointer, so the module got the
first byte sign-extended. The P-CSCF's `IPSEC_FORWARD_FLAGS` 897 arrived as
0xffffff81 (seen on the reference lab): the flags the module knows were right only
because 0x81 has its top bit set. With the patch the module gets 0x381, the
same flags as before.

## Also: the S-CSCF's reg-event Contact

`patches/0010` (EasyIMS's own) builds Ubuntu's `ims_registrar_scscf` so its
200 OK to a reg-event SUBSCRIBE carries the S-CSCF's own URI (`scscf_name`)
as Contact instead of the subscribed IMPU. TS 24.229 5.4.2.1.1 step 3 allows
it, and the module already used that URI for its NOTIFYs. With the IMPU as
remote target, the UE's and the P-CSCF's in-dialog SUBSCRIBEs (refresh,
un-SUBSCRIBE) were routed through the home domain to the I-CSCF, which has
no dialog state; once the IMPU was de-registered it relayed them to itself
until Max-Forwards ran out. It is built against Ubuntu's own
`ims_usrloc_scscf` sources, so it matches the installed `ims_usrloc_scscf`.

## Also: telling UEs to register again

`patches/0011` (EasyIMS's own) adds the RPC `regscscf.deactivate_impu` to
the same module. Like `regscscf.dereg_impu` it ends an IMPU's contacts, but
its reg-event NOTIFYs carry the contact event `deactivated` (TS 24.229
5.4.1.5) instead of `unregistered`: the P-CSCF removes the registration and
the UE starts an initial registration (TS 24.229 5.1.1.7).

6.0.5's `ims_usrloc_scscf` keeps the service profile it stored with a
registration when the UE registers again (it compares only the public
identities), so a changed default iFC reaches nobody who stays registered.
`scscf-profile-reset` handles it when the S-CSCF restarts after the HSS's
`default_ifc.xml` changed: at the stop it deactivates every registered IMPU
with this RPC, at the start it empties the stored registrations, and each
UE's new registration loads the new profile. Without the RPC (an S-CSCF
started before this patch) the start still empties them, and the UEs stay
unreachable until their next re-registration.

Before deactivating, it puts the stopping S-CSCF in shutdown mode
(`system.shutdownmode`: new requests get 503 with `Retry-After: 5`). A UE
that registered again with that process in the second before it exits had
its registration dropped by the start: it believed it was registered while
the S-CSCF did not know it, and calls to it failed until its next
re-registration. It now registers with the new process when it retries. The
I-CSCF and the P-CSCF pass that refusal on as 503 with the Retry-After
(relayed, a 503 becomes a 500, RFC 3261 16.7, and the UE then waited its own
back-off, 30 s or more). The I- and S-CSCF retry a
closed Diameter connection every 5 s (`Tc`, 30 before): pyHSS restarts with
the default iFC, and with 30 s the UEs' new registrations got 480 for up to
half a minute.

A Cx Push-Profile-Request would update the profiles without ending the
registrations. 6.0.5's S-CSCF does not handle it (only RTR); upstream master
added it in November and December 2026 (e7110c2979, 8eaccfb447, with
`ims_usrloc_scscf` changes in 098ddb4779 that change structures
`ims_isc` uses too), and pyHSS does not send PPRs.

## Also: the AS include-register flags in stored profiles

`patches/0012` (EasyIMS's own) builds Ubuntu's `ims_usrloc_scscf` so the
profile it stores with a registration (binary, in the `impu` table) keeps
each application server's `IncludeRegisterRequest` and
`IncludeRegisterResponse`. 6.0.5 (and master) drop them, so after an S-CSCF
restart every restored registration lost them: the third-party REGISTER no
longer carried the UE's REGISTER, and the MMTel TAS no longer learnt the
UE's address for Ut (seen on the reference lab). The flags ride in the default-handling
byte, so profiles stored before the patch still load (without the flags).
`scscf-profile-reset` includes a profile-storage version in its state, so
the first S-CSCF restart after the change treats the stored profiles as
changed: UEs are deactivated and register again with complete profiles.

## Also: the S-CSCF's RPCs write through

`patches/0013` (EasyIMS's own) gives `ims_usrloc_scscf` a database
connection in RPC processes, as Kamailio's `usrloc` has. With `db_mode` 1
every change of a registration or reg-event subscription is written
through, but only SIP workers, the timer and the main process were
connected. `regscscf.deactivate_impu` (and `dereg_impu`) run in the ctl
process: each NOTIFY they queue bumps the subscription's version, and the
write failed with three errors per subscription ("invalid connection
parameter", "Unable to use table [subscriber_scscf]", "db will be out of
sync"), leaving the stored subscription behind (seen on the reference lab). With the
connection the write succeeds and nothing is logged.

## Also: no leaked dialogs

`patches/0014` (EasyIMS's own) builds Ubuntu's `ims_dialog` (the P-CSCF's
and the S-CSCF's) so `dlg_get()` no longer keeps the reference it takes:
it stayed in the script context, which is cleared without releasing it (and
not at all after an event route), so every dialog `dlg_get()` found stayed
in memory, in state deleted. The P-CSCF calls it for each call the PCF ends
(route `N5_END_CALL`) and on its Rx error paths. Like the `dialog` module,
the context now keeps the dialog's id, and `$dlg(h_id)`, `$dlg(state)` and
`$dlg(ref)` look the dialog up for each read. `dlg_terminate()` releases
the reference it takes too, and so does the reply callback of a BYE that
`ims_dialog` sends itself (when it ends a call: `dlg2.end_dlg`,
`dlg_terminate()`, a timeout): the callback that deleted the dialog kept
its BYE's reference, which the `dialog` module releases (`unref + 1`).

## Also: a timed-out reg-event NOTIFY

`patches/0015` (EasyIMS's own) stops the S-CSCF's timer process crashing
when a reg-event NOTIFY gets no answer (the UE went away): tm completes it
with a local 408 and `FAKED_REPLY` as the reply, whose headers
`uac_request_cb()` read (SIGSEGV, seen on the reference lab). It now treats that as no
reply and drops the subscription with the dialog read from the NOTIFY.

## Also: no IMPU slot left locked

`patches/0016` (EasyIMS's own) fixes `update_contacts()`, which left an
IMPU's usrloc hash slot locked when a contact of the REGISTER was already
gone (a de-registration racing the usrloc timer, seen on the reference lab): the
usrloc timer and the cdp worker then waited on it for ever, and every later
REGISTER timed out (504) until the S-CSCF was restarted. A contact that is
gone is now skipped, and the implicit de-registration loop's error paths
release the slot they locked, once.

## Also: what an HSS de-registration tells the phone

`patches/0017` (EasyIMS's own) makes the S-CSCF's handling of a Cx
Registration-Termination-Request follow its Reason-Code (TS 29.228 6.1.3,
TS 24.229 5.4.1.5). 6.0.5 ignored it and queued the reg-event NOTIFYs
without the contact, so they were built once the contact was gone and did
not say which binding ended or how. Now `PERMANENT_TERMINATION` ends the
contact as `rejected` (the UE does not register again on its own) and
`SERVER_CHANGE` as `deactivated` (the UE registers again at once); the
others stay `unregistered`. As with `regscscf.deactivate_impu`, the contact
is passed to the notification as explicitly ended, so the NOTIFY lists it.
The subscriber page's **De-register** uses it through pyHSS (its patch 0006
takes the reason).

`patches/0021` (EasyIMS's own): the RTR ends the whole implicit
registration set, but 6.0.5 sent the NOTIFY only to the subscribers of the
IMPU the RTR names. pyHSS names the IMSI's; the P-CSCF and many phones
subscribe to the default IMPU (the first P-Associated-URI, the MSISDN's),
so after a De-register they were never told, and the P-CSCF kept the phone
registered until it expired. Now each other IMPU of the set is locked in
turn, as save.c's implicit de-registration does, and its subscribers get
the same NOTIFY.

## Also: two crashes from the reference lab's core dumps

`patches/0018` (EasyIMS's own): when the S-CSCF's start-up query for an
IMPU's contacts or subscribers failed, `preload_udomain()` freed a result
it never got (unset, or the previous IMPU's, already freed), and every
S-CSCF child crashed in `db_mysql_free_result()` at start. Seen when a
schema mismatch made the subscriber query fail. The IMPU is now skipped
with the error logged, and nothing is freed.

`patches/0019` (EasyIMS's own): at shutdown `ims_dialog` ends the dialogs
still open, and `ims_qos` sent an Rx STR for each after `cdp` had already
been destroyed (modules are destroyed in reverse load order): the P-CSCF
crashed in `cdp_get_session()` on stop or restart with Rx on and a call
up. No STR is sent in the shutdown phase now.

## Also: Rx signalling-path losses are counted

`patches/0020` (EasyIMS's own) adds the statistic
`ims_qos.signalling_lost`: Rx sessions of registrations (subscribed to the
signalling path status) that the PCRF reported lost, by a RAR with
INDICATION_OF_LOSS_OF_BEARER or INDICATION_OF_RELEASE_OF_BEARER, or ended
with an ASR. Each counts once. The Health page shows it as "Rx signalling
lost", next to N5's "N5 signalling lost", and the Overview counts it as an
error. An ASR on a registration's session is logged at INFO with its
Abort-Cause.

## Also: online charging (ims_charging)

The S-CSCF loads `ims_charging` (Ro, online charging) only when charging is
on (`WITH_RO`), and then EasyIMS's build of it:

- `patches/0022`: upstream fixes made after 6.0.5 (6.0 branch 128af38513,
  b8da6efa25; master 632b54f3ad, f7bd4bce8a, 610e5dec4d, d032c927bd): CCA
  AVP parsing, cdp session locking on error paths, every killed call
  counted, no crash when a BYE the module sent times out.
- `patches/0023`: `custom_user_avp` is the subscription identity of
  terminating CCRs too, and of the session's CCR-Updates and
  CCR-Termination; a value `imsi:<digits>` is sent as END_USER_IMSI.
- `patches/0024`: `Ro_CCR(route, "fwd", ...)`, an originating CCR for a
  forwarded leg with Role-Of-Node FORWARDING_ROLE, kept apart from the
  call's `orig` and `term` sessions (`Ro_CCR_Stop(..., "fwd", ...)` too).
- `patches/0025`: `ccfh_midcall` (0 terminate, 1 continue uncharged) and
  `ccfh_midcall_cap` (seconds, 3600): what a call does when a CCR-Update
  cannot be sent, gets no answer or gets a 3xxx Result-Code; counter
  `ccfh_midcall_continued`. Also fixes Ro sessions of ended calls staying
  in memory, and calls going on uncharged after an update that could not be
  sent.
- `patches/0026`: `outofcredit_warning` (seconds, 0 off) runs
  `event_route[ims_charging:outofcredit]` that long before the module ends
  a call, with `$avp(s:ro_callid)`, `$avp(s:ro_from_tag)`,
  `$avp(s:ro_to_tag)`, `$avp(s:ro_remaining)` and `$avp(s:ro_direction)`.
  (Kamailio's parser reads that name as `charging:outofcredit` and prints
  `ims_` once at startup; the module finds the route under either name.
  EasyIMS's S-CSCF script names it `event_route[charging:outofcredit]`.)

`patches/0027` gives `ims_dialog` `dlg_set_timeout(seconds)`, a hard limit
on how long the current message's call lasts; the S-CSCF uses it for a call
that goes on uncharged when the charging system cannot be reached at setup.

`patches/0028` makes every CCR the shape RFC 4006 and TS 32.299 give it:
a top-level Auth-Application-Id 4, and no Accounting-Record-Type/-Number or
Vendor-Specific-Application-Id (SigScale's OCS refused upstream's shape with
5001). `cdp` takes the record type of its credit-control state machine from
CC-Request-Type instead, and routes such a request to a peer that
advertised the Ro application under any vendor.

`patches/0032` ends a Ro session whose CCR-Initial got an error answer, or
none (RFC 4006 8.1: the client goes back to Idle and sends no CCR-T). The
module kept it: when the call was answered it started the session's timer
anyway, and its mid-call CCR-Update about 30 s later met the error again,
so a call the setup policy let go on uncharged was then charged, refused or
capped a second time by the mid-call policy. Now the setup failure policy
decides once: refuse the call, or let it go on uncharged with no further
CCR. The end is logged at INFO with the Result-Code.

`patches/0040` (EasyIMS's own) writes charging records: with
`record_file` set, one JSON line per Ro session when its charging is over
(after the CCR-Termination's answer, or when the session ends without
one): the parties, setup, answer and end times, seconds requested,
granted and used, the Result-Codes of the CCR-Initial, the last
CCR-Update and the CCR-Termination, the peer that answered, and how it
ended. `record_setup_policy` (continue or reject) names the script's setup
failure policy in them. EasyIMS collects the file for the Charging page's
list of charged calls.

Each patch's header has the details.

## Also: the access record follows the registration

`patches/0029` (EasyIMS's own) adds
`event_route[ims_usrloc_pcscf:contact-removed]` to `ims_usrloc_pcscf`; the
config writes it `event_route[pcscf:contact-removed]`, because Kamailio's
config parser takes no `_` before the `:` of an event route name (it reads
the long name as the short one), and the module looks up both. It
runs once for every contact that stops being registered, on every path:
deleted (a de-registration, a reg-event NOTIFY that terminated or rejected
it, IPsec clean-up), expired, or moved to a de-registered state and kept a
little longer (`pcscf_unregister`, the end of its Rx session, a
de-registration with `delete_delay`). `$xavp(ulpc)` carries the reason, the
contact, its received address, port and protocol, its state before, and how
many other contacts from that address are still registered or registering
(counted in memory in the contact's slot, which usrloc picks by the UE's
address: no database query, so the Diameter processes, which have no database
connection, work alike). The event runs after the database write (`db_mode`
1), in the process that removed the contact, with the contact's slot locked.
The P-CSCF script removes the UE's access record there unless another contact
is left (route `UE_ACCESS_FORGET`), so the
GUI's badges and counts drop the moment the registration ends. The usrloc
callbacks can't do this from the script, and `PCSCF_CONTACT_DELETE` doesn't
fire on the de-registered transitions.

`patches/0030` (EasyIMS's own) adds `event_route[ims_qos:access-change]`
(in the config `event_route[qos:access-change]`, for the same reason) to
`ims_qos`: a RAR from the PCRF with Specific-Action IP-CAN_CHANGE or
ACCESS_NETWORK_INFO_REPORT, or with any access AVP (IP-CAN-Type, RAT-Type,
AN-Trusted, AN-GW-Address, 3GPP-User-Location-Info; TS 29.214 4.4.6.4,
4.4.6.7), is logged at INFO and handed to the script in `$xavp(rxac)`,
after the RAA and outside the Rx session lock. The registration AAR already
subscribes to both actions upstream. The script takes it as a fact about the
UE's access that is newer than any header before it (route `UE_ACCESS_POLICY`).
Open5GS's PCRF sends no RAR, so with it the route never runs.

`patches/0031` (EasyIMS's own) fixes `ims_qos` de-registering the wrong
contact. When a registration's Rx session ends, `ims_qos` looks a contact up
for it and sets it to de-registered (`delete_contact_on_rx_failure`). The
lookup also matches the contact port, and with `recv_mode` 1 the session keeps
the Via port: the UE's protected server port, which stays the same when the UE
registers again with new IPsec SAs. So the STR that `ims_qos` sends when the
old contact is deleted found the new contact when the session ended, and
de-registered it. That happened on a Wi-Fi UE's first re-registration over the
ePDG, where Rx AARs succeed, and it took the UE's access record with it. Now
`ims_qos` marks a session it ends because its contact went, and that session's
end changes no contact (logged at INFO). The other half: after such a
re-registration the new contact holds no Rx session of its own (the REGISTER
found the old contact's), and the session the PCRF still has for the UE is the
one from its first, unprotected REGISTER, whose port matches no live contact.
So when the PCRF ended it (the UE's tunnel closed: ASR) nothing was
de-registered, and the UE kept its Wi-Fi access until its keepalives failed.
Now, when the packet core ends a registration session (ASR, or the signalling
bearer lost), every registered or registering contact received from the
session's UE address is de-registered too (`walk_pcontacts`): the UE's IP-CAN
session is gone, and its contacts with it.

`patches/0033` (EasyIMS's own) keeps one registration Rx session per
registered contact. The lookups of the registration AAR and its answer take
the newest matching contact, the REGISTER's own: after a re-registration with
new IPsec SAs the new contact gets its own session, and the old contact's
session ends with it, so the PCRF can still report the UE's access and end its
registration. A contact that goes while holding a session sends its STR in any
state: before, one whose REGISTER failed after the AAA (state pending AAR) left
its session open at the PCRF. The P-CSCF config sends the AAR only for the
REGISTER that answers the challenge (its `Authorization` carries a
`response`); the first, unauthenticated REGISTER of each registration opened a
session too, for a pending contact that never registered and that nothing
ended.

`patches/0034` (EasyIMS's own) makes `registered_contacts` and
`registered_impus` count what they say: the contacts in state registered and
their public identities. Before, `registered_contacts` counted every contact
record, so a UE de-registered after failed keepalives or a lost signalling
path counted as registered until its registration would have expired, and
`registered_impus` returned the expired-contacts counter. A new statistic,
`unregistered_contacts`, counts the other records (pending first
registrations, de-registered contacts kept until they expire). Health and the
Grafana dashboards read these.

`patches/0035` (EasyIMS's own) does the same for the S-CSCF's IMPUs.
`ims_usrloc_scscf`'s `active_impus` counts every IMPU record, and the S-CSCF
also keeps one for an identity that is not registered (state unregistered:
its profile is downloaded with a SAR `UNREGISTERED_USER` after a call or an
SMS to it), so Health said "2 registered IMPUs" with nobody registered. Two
new statistics walk the location domain: `registered_impus` (state
registered) and `unregistered_impus` (state unregistered). Health shows both.

## Also: re-registrations that race an RTR or an expiry

`patches/0041` (EasyIMS's own) is about `ims_registrar_scscf`'s
`update_contacts()`, in the answer to a Server-Assignment-Request. A
re-REGISTER whose IMPU is deleted between the SAR and its answer (an RTR
from the HSS, or the last contact expiring) found no IMPU record and was
answered 500 "SAR failed", which the I-CSCF relayed to the UE as "500 Server
error on UAR select next S-CSCF". A re-registration's SAR carries no user
data (`user_data_always` is 0), so the record cannot be recreated there: the
answer is now 503 with `Retry-After` (5 s unless the registrar's
`retry_after` is set), which the CSCFs already pass to the UE (see the
refused-REGISTER handling in the CSCF configs), and the UE registers afresh.
The same patch frees the list of explicitly de-registered contacts on the
error paths after it was allocated (a small shared-memory leak per failure).

`patches/0042` (EasyIMS's own) fixes contacts that stayed in the S-CSCF's
memory and in the `contact` table for ever, linked to no IMPU (about 1.5% of
the contacts of a stress test that registers with a 10 s expiry and
de-registers, re-registers and sends RTRs at random moments). When a
contact's time is up, the usrloc timer moves it to
`CONTACT_EXPIRE_PENDING_NOTIFY` and takes a reference on it; the reference
was given back only when the timer itself deleted the contact. A REGISTER,
an explicit de-registration or an RTR in between overwrote the state, the
timer never saw the contact in the expiry states again, and the reference
stayed. The contact now records that it holds the timer's reference, and the
timer gives it back as soon as the contact has left the expiry states. A
contact registered again while the timer is collecting it is no longer
deleted. Not seen in the logs of the stress test (no error is logged on that
path), so the cause is from reading the code and the pattern of the leaked
contacts, not from a log; the stress test run with the patch is the check
(no unlinked contacts remained after the soak with the patch; see docs/implementation/test-strategy.md).

## Also: dialogs of calls whose AAR failed

`patches/0043` (EasyIMS's own) fixes P-CSCF dialogs that stayed in memory for
good, in state Deleted with one reference, after the call ended. `w_rx_aar()`
takes a reference to the call's dialog for the AAR's answer; only a successful
answer gave it back. A rejected or timed-out AAR, or one never sent, kept it.
On the dev host every test-phone call (the PCRF rejects its AARs: the test
phone has no IP-CAN session) left both legs' dialogs: 204 after 102 calls,
until `dlg2.list` no longer fitted the jsonrpcs datagram and the Overview's
call count failed. The saved AAR data now gives back a reference it still
holds when it is freed.

`patches/0044`, `0045` and `0046` (EasyIMS's own) are the Cx side of the
additional home domains (IMS setup → Network identity): `ims_icscf`'s UAR and
LIR, `ims_auth`'s MAR and `ims_registrar_scscf`'s SAR took their
Destination-Realm from `cxdx_dest_realm`, one fixed realm. The new module
parameter `cxdx_home_realms` lists the additional home domains; a request
about a public identity whose host is one of them goes to that realm, any
other to `cxdx_dest_realm` as before. EasyIMS sets it only on a site with
additional home domains; unset, the modules behave as before. `ims_icscf` is
built for this patch (the I-CSCF's `mpath` already lists EasyIMS's
directory first).

## Build and install (on the target, at install time)

EasyIMS owns these components: users never upgrade them themselves, and
nothing compiled is shipped. `install.sh` (and `scripts/dev-deploy.sh`) runs
`build-pcscf-modules.sh` on the host, which:

1. adds a deb-src entry for this run and downloads Ubuntu's source package of
   the installed `kamailio` version (apt checks it against the signed Sources
   index);
2. installs the few build dependencies it needs, and removes again the ones
   it added once done;
3. replaces the four P-CSCF modules' `.c` and `.h` files with the vendored
   upstream ones in `upstream/` and applies `patches/` (master code 6.0.5's
   core does not offer yet: the Min-Requested-Bandwidth AVP codes and
   `get_body_str()`, copied from upstream; then `ims_auth`, `auth`, `cdp`,
   `nghttp2`, `ims_registrar_scscf`, `ims_usrloc_scscf`, `ims_dialog`,
   `ims_charging` and `ims_icscf`);
4. configures the tree the way Ubuntu's `debian/rules` does and builds the
   thirteen modules, so they get the core's exact version string and compile
   flags, which Kamailio checks at load time; the build stops if either
   differs from the installed core's;
5. installs them with upstream's `ims_usrloc_pcscf-create.sql` and
   `BUILD_INFO` to `/usr/lib/easyims/kamailio`, all together (the P-CSCF
   modules share structures), and holds the kamailio packages: an upgraded
   core would refuse them.

A rerun with the same kamailio version and inputs keeps the installed build.
Every CSCF's `mpath` lists that directory first; without it Ubuntu's modules
load. The agent's prerequisites list shows which build is loaded.

On the reference lab (Ubuntu 26.04, kamailio 6.0.5-1ubuntu1) the build takes about two
minutes. The real-radio baseline of 2026-12-13 (VoLTE and 4G↔5G calls on real
phones) ran on the build with patches
0001–0034 and 0040; patches 0035 and 0041–0046 came after it.

## Restarts

Upstream's `pcscf_location` is table version 10 (Ubuntu's is 7).
`pcscf-location-reset`, run before every P-CSCF start, gives the table the
layout of the modules that will load (recreating it on a mismatch: the UEs
register again). With EasyIMS's modules it keeps the stored contacts:
`ims_usrloc_pcscf` (db_mode 1) reloads them, `ims_ipsec_pcscf` takes their
IPsec tunnels over, and the P-CSCF config refills its in-memory IPsec client
list from the table (`event_route[core:worker-one-init]`). UEs stay registered
and reachable across a P-CSCF restart or configuration change. With Ubuntu's
modules, which flush every tunnel at start, the table starts empty.

## Updating

To take newer upstream fixes: `vendor-upstream.sh <commit>` refreshes
`upstream/`; check `patches/` still apply, deploy to the dev VM (the build
runs there), run the VoLTE tests (registration, re-authentication, two-way
calls, a P-CSCF restart between registration and calls, SA drain), release.
A new Ubuntu kamailio version needs the same tests; the installer builds for
whatever version it installs. Drop all of this once a Kamailio release that
Ubuntu ships contains the commits above.
