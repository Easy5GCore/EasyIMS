# ADR-0015: Secrets: a systemd-creds KEK, envelope encryption, redaction by design

- **Status:** Accepted. Built: a systemd-creds key-encryption key (written by the installer) and per-record envelope encryption (`internal/secrets`, `internal/secretstore`)
- **Date:** 2026-12-10
- **Research:** [10-supporting-services.md](../research/10-supporting-services.md) §B4
- **Architecture:** [13-security.md](../architecture/13-security.md)

## Context

Subscriber K/OPc, carrier passwords and service credentials must be encrypted at rest and must never appear in logs, the audit log or API responses. The host is bare metal, which may or may not have a TPM2.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **systemd-creds KEK (TPM2 or host key) + AES-256-GCM envelope encryption** | Native to the OS. No extra service. `LoadCredentialEncrypted=` keeps the KEK out of readable files | Bound to the host or TPM, so a recovery key is needed |
| OpenBao or Vault | Rich key management | Not packaged in Ubuntu. Another service to run and unseal |
| age file key | Simple | Key sits in a file on disk |

## Decision

- **KEK:** a 256-bit key sealed with systemd-creds (TPM2 when present, otherwise the host key) and delivered to `easyims-api` via `LoadCredentialEncrypted=`. A recovery key is shown once at setup.
- **Per-record encryption:** each record gets a data key and AES-256-GCM, with the record identity as associated data.
- **API fields:** secrets are write-only. Export needs a separate permission and is encrypted to an age recipient.
- **Audit:** an HMAC fingerprint of each secret instead of its value.
- **Logs:** typed secret fields are dropped by the logger, and stream redaction covers SIP and Diameter auth material.

## Consequences

- Backups can be restored on new hardware only with the recovery key.
- pyHSS still stores keys in plaintext. They are contained by isolation and encrypted backups ([13 §3](../architecture/13-security.md)).
- Deleting a subscriber destroys its data key (crypto-shredding).
