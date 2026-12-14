# Third-party notices

Material by others that EasyIMS uses at run time but does not ship itself. Licences of code
EasyIMS builds from source are listed with that code (`packaging/*/README.md`,
`internal/ims/templates/NOTICE.md`).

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
