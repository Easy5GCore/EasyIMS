# Security architecture

- **Amended by:** [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md) (the PSTN edge is the Asterisk gateway, not an SBC) and [ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md) (secrets are never stored in a version history).
- **Status:** Phase 0 design, updated for two-factor sign-in. Built: local accounts and roles, passkeys and TOTP, the hash-chained audit log, the envelope-encrypted secret store, the patched Kamailio and pyHSS builds that keep digest values and keys out of their logs, and the nftables firewall. Not built: the recovery key, ACME, `SECURITY.md`, and §9's CI steps other than `govulncheck`. The security review and fuzz tests are part of Phase 8
- **Date:** 2026-12-10
- **Evidence:** research notes 10-supporting-services.md, 02-hss-pyhss.md and 01-kamailio-ims.md (local, not published)
- **Decisions:** [ADR-0015](../decisions/0015-secrets-and-encryption.md), [ADR-0016](../decisions/0016-firewall-nftables.md)

## 1. Threat model (summary)

| Asset | Threats | Primary controls |
|---|---|---|
| SIM keys (K, OPc/OP) | DB theft, log leakage, API leakage, backup leakage | Envelope encryption in EasyIMS. pyHSS DB isolation (pyHSS stores keys in plaintext). Redaction everywhere. Write-only API fields. Encrypted backups. *As built: EasyIMS never stores SIM keys itself; they go straight to pyHSS, and the API never returns them* |
| Management plane | Credential stuffing, CSRF, session theft, privilege escalation | argon2id, rate limits, MFA (passkeys, TOTP fallback), secure cookies, CSRF tokens, RBAC, unprivileged API process plus a narrow agent |
| Host network | Admin-caused outage, exposure of internal NFs | Transaction engine with rollback; loopback-first bindings; the nftables anti-leak and default-deny firewall |
| IMS signalling | SIP scanning and floods, toll fraud, spoofed identities | P-CSCF IPsec; `pike`/`secfilter`; SBC permissions; trust domains (PAI stripped at untrusted edges); per-carrier CPS limits; OCB defaults on restricted profiles. *As built (ADR-0025), the PSTN edge is the Asterisk gateway:*<br>*• each trunk port is open only to the `@carriers` set (empty means nobody);*<br>*• per-carrier channel limits (Asterisk has no CPS limiter);*<br>*• routes never match an emergency number or a short code, need 7 digits without a prefix, and never catch all;*<br>*• carrier contexts reach subscribers only;*<br>*• identity is passed to a carrier only where `trust_id_outbound` is set.* |
| Internal APIs | Local abuse of the pyHSS API, ng control, RPC sockets | Loopback or Unix sockets only; systemd `IPAddressAllow=`/`IPAddressDeny=`; socket file permissions; separate service users |
| Supply chain | Tampered packages | Signed EasyIMS APT repo; pinned and mirrored upstream packages with recorded checksums; reproducible builds where possible; SBOM per release |

## 2. Identity and access

- **Local admin accounts.** Passwords are hashed with argon2id. Sessions are server-side with an idle timeout and absolute lifetime, and are revoked on password change.
- **Two-factor sign-in.** Passkeys (WebAuthn) are the preferred second factor; an authenticator app (TOTP) is the fallback.
  - After the password, a user with a second factor gets a short-lived ticket (5 minutes, 5 attempts) instead of a session. Tickets and WebAuthn ceremony state are kept in memory only.
  - A passkey is bound to the host name it was registered on. EasyIMS accepts the GUI certificate's DNS names that have a dot (or `localhost`); IP addresses can't carry passkeys.
  - Passkeys store only public data. A sign-counter regression is refused as a possible clone.
  - Signing in with a passkey alone is allowed by default and needs user verification (PIN or biometrics). The sign-in policy can turn it off.
  - The policy can require two-factor sign-in for everyone. A session without one is then limited to enrolment and sign-out. An administrator needs a second factor before turning this on, and nobody can remove their last method while it is on.
  - Lost device: an administrator resets the user's second factors (Users & access), or `easyimsctl user disable-mfa USER` on the host.
- **Roles:**
  - Viewer (read-only, no subscriber keys)
  - Operator (subscribers, diagnostics, service restarts)
  - Network Admin (network, bindings, firewall)
  - Administrator (everything, including users, certificates, upgrades and key export)
  - Auditor (audit log, read-only)

  *As built: three built-in roles, `admin` (everything, including users and Advanced mode), `operator` (services, settings, subscribers, network, SMS) and `viewer` (read-only), and custom roles made from the permission list.*

  Permissions are checked per API operation. The UI hides what a role cannot do, but the server enforces it.
- **API tokens.** Scoped to a role, hashed at rest, expiring, and audited.
- **Future (post-v1):** OIDC/LDAP login, which fits the owner's other products.

## 3. Secrets

- **Key-encryption key (KEK).** 256-bit, created at install and sealed with **systemd-creds**: TPM2 when present, otherwise the host key. It is delivered to `easyims-api` with `LoadCredentialEncrypted=`, so it never sits in a readable file.
- **Recovery key.** Shown once at setup and required to restore backups on different hardware, because credentials sealed to a TPM or host key die with the host. *(Not built, like backups.)*
- **Envelope encryption** for subscriber keys and carrier passwords:
  - each record gets a random data key;
  - the payload is encrypted with AES-256-GCM, with the IMSI or record ID as associated data, so a ciphertext can't be moved to another row;
  - the data key is wrapped by the KEK.

  Rotating the KEK rewraps the data keys. Deleting a subscriber destroys its data key (crypto-shredding).

  *As built: the secret store holds named secrets (component database passwords, API keys, carrier passwords, routing keys) this way. Subscriber keys are not in it: EasyIMS doesn't keep them.*
- **Generated service secrets** (DB passwords, pyHSS API credentials, Valkey ACL passwords) are created at install. They are stored as systemd credentials for the consuming unit wherever the service supports reading from a file. Otherwise they go in root-owned, mode-0640 config readable only by that service's user.
- **pyHSS stores keys in plaintext,** and EasyIMS cannot change that. Controls:
  - separate PostgreSQL database and role for pyHSS;
  - Unix-socket peer authentication only;
  - no TCP listener on PostgreSQL;
  - encrypted backups;
  - full-disk encryption recommended in the install guide.

  *As built: pyHSS uses its own MariaDB database and account, reached over loopback (ADR-0022), and its REST API listens on `127.0.0.1` with `lock_provisioning` on.*

## 4. Redaction rules ("secrets never appear in ordinary logs or audit records")

- **Write-only fields:** K, OP, OPc and passwords are write-only in the API and are never returned after creation. Export needs a separate permission and is encrypted to an age recipient.
- **Audit before/after images** replace secret fields with `«redacted»`, plus a fingerprint (HMAC-SHA256 with a per-install key). That shows a key *changed* without revealing it.
- **Logs and traces:**
  - the log streamer and the HEP/pcap viewers redact known secret patterns: Authorization and WWW-Authenticate `nonce`/`response`/`auts`, Diameter SIP-Auth-Data-Item contents, RES/XRES/CK/IK;
  - Kamailio's `ims_auth` is pinned to NOTICE so it can't log HA1 or the expected response (*as built: EasyIMS builds `ims_auth` and `auth` with patches that log only the outcome, and pyHSS with a patch that keeps SQL parameters out of its log*);
  - a Phase 8 test injects canary keys and greps every log sink for them.
- **The EasyIMS logger:** typed fields marked `secret` are dropped at the logger level; this is a lint rule.

## 5. Audit log

- **Append-only table:**
  - the application database role can only `INSERT` and `SELECT`; `UPDATE`, `DELETE` and `TRUNCATE` are revoked and enforced by a trigger;
  - each record carries the hash of the previous one (a hash chain), which gives tamper evidence;
  - the head hash is exported daily into the backup and, optionally, to remote syslog.
- **Recorded fields:** actor, role, source IP, timestamp, action, target type and ID, before and after images (redacted), result, error, and correlation ID (the job or transaction).
- **Coverage:** subscribers, profiles, network transactions, bindings, configuration generations, service actions, carriers, users, roles and tokens, certificates, firewall, backups and restores, upgrades, key exports, and login events (success and failure).
- **No editing:** the UI offers no way to edit or delete audit records. Retention is configurable, and pruning archives the expired records with their chain hash.

## 6. Network exposure

- **Default-deny firewall** in appliance mode ([ADR-0016](../decisions/0016-firewall-nftables.md)). Allow rules are generated from the bindings, each scoped to its source set: UE pools, carriers, core peers, management sources.
- **The management UI** binds only to the address chosen during setup. The admin can restrict management source networks, and SSH is kept reachable from them.
- **Internal NFs** listen only on loopback or `ims0`. The anti-leak rule drops non-`lo` ingress to internal addresses. The exposure audit (diagnostics) flags any unexpected listener.

## 7. Transport security

| Path | Protection |
|---|---|
| Browser ↔ easyims-api | TLS 1.2 and 1.3 only. An internal CA issues the UI certificate (IP and hostname SANs); optional ACME (HTTP-01/DNS-01) or uploaded certificates; HSTS. *As built: a self-signed certificate for the host's names at first start; on the System page the admin replaces it with one issued by the appliance's own CA (whose certificate can be downloaded and trusted) or uploads one. No ACME* |
| UE ↔ P-CSCF | IPsec sec-agree (integrity mandatory, encryption optional), per TS 33.203 |
| UE ↔ Ut gateway | HTTPS with the internal CA or an ACME certificate. Whether UEs trust a private CA is a device-matrix item. *As built: `easyims-mmtel` serves Ut over HTTP by default, with HTTPS optional (ADR-0029)* |
| P-CSCF ↔ PCRF (Rx) | Plain TCP by default. Open5GS's peer entry uses `No_TLS`, and cdp supports TLS from 5.8 if both sides want it |
| SBC ↔ carriers | UDP/TCP or TLS per carrier. SRTP toward the carrier is optional (rtpengine). *As built (ADR-0025), PSTN gateway ↔ carriers: UDP, TCP or TLS per carrier, with the server certificate verified. SDES-SRTP only with TLS. Carrier passwords are write-only in the API and rendered into a file only `root:asterisk` can read.* |
| Internal (loopback) | Plain text, host-local, protected by binding and the firewall |

## 8. Least privilege per service

| Unit | User | Capabilities | Key hardening |
|---|---|---|---|
| easyims-api | easyims | none | `ProtectSystem=strict`, `PrivateTmp`, `NoNewPrivileges`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`, `LoadCredentialEncrypted=` |
| easyims-agent | root | bounded: `CAP_NET_ADMIN`, `CAP_DAC_OVERRIDE`, `CAP_CHOWN`, `CAP_FOWNER`, `CAP_SYS_ADMIN` only if D-Bus calls need it (to verify) | Allow-listed RPC; `ReadWritePaths=` restricted to the managed paths |
| kamailio@pcscf | kamailio-pcscf | `CAP_NET_ADMIN`, `CAP_NET_RAW` (IPsec xfrm) | `AmbientCapabilities` only for this instance |
| other kamailio@* | per-role user | none | `IPAddressAllow=` per role |
| rtpengine@* | rtpengine | `CAP_NET_ADMIN` (+ `CAP_SYS_NICE` if realtime) | — |
| pyhss-* | pyhss | none | Drop-ins overriding the upstream root units; `IPAddressAllow=localhost` |

Phase 8 tests each hardening setting against real workloads, because some can break Python services or Kamailio modules (R-20).

## 9. Security process

- `SECURITY.md` with a disclosure process.
- **CI:** `govulncheck`, `gosec`, `npm audit`/osv-scanner, secret scanning, SBOM generation (CycloneDX), and signed release artifacts.
- **Phase 8 review:** a fuzz test of malformed SIP and Diameter against the internal surfaces, plus an authenticated-API security review.
