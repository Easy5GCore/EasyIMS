# Third-party notices

Material by others that EasyIMS uses at run time but does not ship itself. Licences of code
EasyIMS vendors or builds from source are recorded with that code:

- the Kamailio module sources in `packaging/kamailio/upstream/` (pin and licence in its `UPSTREAM`
  file; each file carries its SPDX header), built at install time with `packaging/kamailio/patches/`
  ([packaging/kamailio/README.md](packaging/kamailio/README.md));
- VectorCore SMSC in `packaging/vectorcore-smsc/upstream/` (pin in `UPSTREAM`, licence in its
  `LICENSE`), built into the release with `packaging/vectorcore-smsc/patches/`;
- VectorCore MMSC in `packaging/vectorcore-mmsc/upstream/` (Apache-2.0; pin in `UPSTREAM`, licence
  in its `LICENSE`), built into the release with `packaging/vectorcore-mmsc/patches/`. Patches 0002
  to 0005 are ported from Beamlink's fork, `https://github.com/Beamlink/vectorcore-mmsc` (Apache-2.0,
  commits `fe669ac`, `870acac`, `ce17a8c` and `7da6091`). Patch 0009 builds it with
  `modernc.org/sqlite` v1.29.0 (BSD-3-Clause, Copyright The Sqlite Authors) and the `modernc.org`
  libraries it brings (BSD-3-Clause), pinned in the patched `go.mod` and `go.sum`;
- pyHSS, fetched at install time at a pinned release from `https://github.com/Easy5GCore/pyhss` (an
  untouched mirror of `https://github.com/pyhss/pyhss`) and patched with `packaging/pyhss/patches/` (`packaging/pyhss/install-pyhss.sh`);
- the Kamailio routing scripts and other template material: `internal/ims/templates/NOTICE.md`.

## Software the installer adds

`packaging/install.sh` installs these from the Ubuntu archive; each package's licence is in
`/usr/share/doc/<package>/copyright` on the host: MariaDB (`mariadb-server`), Redis
(`redis-server`), chrony, nftables, Kamailio (`kamailio` and its `-ims-`, `-mysql-`, `-tls-`,
`-xml-`, `-json-`, `-presence-`, `-utils-`, `-extra-` and `-sctp-modules`), rtpengine
(`rtpengine-daemon`, `rtpengine-utils`), BIND (`bind9`, `bind9-utils`), Asterisk (`asterisk`,
`asterisk-modules`, `asterisk-core-sounds-en-wav`), FRR (`frr`, `frr-pythontools`,
`prometheus-frr-exporter`), `systemd-coredump`, and the tools `iproute2`, `ca-certificates`, `curl` and
`tcpdump`. With monitoring on (the default),
`packaging/observability/install-observability.sh` adds Prometheus, promtool and the node, MariaDB
and Redis exporters from Ubuntu, and Grafana OSS from Grafana Labs' APT repository.

## Libraries compiled in

The Go modules EasyIMS is built from are pinned in `go.mod` and `go.sum`; each carries its licence
in its module source. Backups are encrypted with [age](https://age-encryption.org)
(`filippo.io/age` v1.4.0, BSD-3-Clause, Copyright 2019 The age Authors, Google LLC and Filippo
Valsorda), which brings `filippo.io/hpke` (BSD-3-Clause, Copyright The Go Authors). The backup
files are standard age files: the `age` command-line tool decrypts them.

S3-compatible backup targets use the MinIO Go client, `minio-go/v7` v7.4.1 (Apache-2.0,
Copyright MinIO, Inc.), and its dependencies `minio/crc64nvme` and `minio/md5-simd` (Apache-2.0),
`klauspost/cpuid` and `rs/xid` (MIT), `klauspost/crc32` (BSD-3-Clause), `zeebo/xxh3` (BSD-2-Clause),
`cespare/xxhash`, `dustin/go-humanize` and `go.yaml.in/yaml` (MIT) and `gopkg.in/ini.v1`
(Apache-2.0). EasyIMS uses them unmodified.

## Audio

### Asterisk core sounds, English (Allison Smith)

- **What:** Asterisk's stock English voice prompts, recorded by Allison Smith
  (http://www.theivrvoice.com), with financial contributions by Digium, Inc.
- **Where it comes from:** the Ubuntu package `asterisk-core-sounds-en-wav`, installed by
  `packaging/install.sh` with Asterisk; files under `/usr/share/asterisk/sounds/en`.
  EasyIMS ships none of these files; it names them in its settings.
- **Licence:** Creative Commons Attribution-ShareAlike 3.0 Unported (CC BY-SA 3.0),
  https://creativecommons.org/licenses/by-sa/3.0/. Copyright 2003–2010 Allison Smith
  (see `/usr/share/doc/asterisk-core-sounds-en/copyright` on the host).
- **Used for:**
  - the spoken confirmations of dialled MMTel feature codes (MMTel page, Dialled codes →
    Recordings): `call-fwd-unconditional`, `call-fwd-on-busy`, `call-fwd-no-ans`,
    `do-not-disturb`, `activated`, `de-activated`, `telephone-number`, `digits/0`–`digits/9`,
    `letters/plus`, `feature-not-avail-line`, `privacy-incorrect`, `check-number-dial-again`,
    `cannot-complete-as-dialed`, `im-sorry`, `please-try-call-later`;
  - the online-charging out-of-credit announcement and low-credit beep (Charging page).
- **Changes:** none. The recordings are played as installed. Operators replace them by
  recording their own files under other names and naming those in the settings.
