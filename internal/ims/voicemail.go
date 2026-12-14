package ims

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/mmtel/daemon"
	"github.com/paulmataruso/easyims/internal/network"
)

// Voicemail (ADR-0033): a third Asterisk instance runs app_voicemail; the
// TAS sends it the calls a subscriber does not take (easyims-mmtel's
// decision fills the busy, no-reply and not-reachable targets with the
// subscriber's mailbox) and the calls to the voicemail number. Mailboxes,
// PINs and the message-waiting indication are easyims-mmtel's: Asterisk
// finds mailboxes over HTTP (res_config_curl realtime) and reports counts
// and checks PINs through "easyims-mmtel -vm-hook".
type Voicemail struct {
	Enabled bool `json:"enabled" doc:"Voicemail: calls a subscriber does not take are recorded, and phones show that messages are waiting"`
	// IP and Port are the voicemail instance's SIP address (loopback).
	IP   string `json:"ip" doc:"Voicemail SIP address (loopback)"`
	Port int    `json:"port"`
	// MWIPort is easyims-mmtel's SIP port on the same address, where the
	// TAS hands it phones' message-waiting subscriptions.
	MWIPort int `json:"mwi_port" doc:"easyims-mmtel's SIP port on the voicemail address, for message-waiting subscriptions"`
	RTPMin  int `json:"rtp_port_min" doc:"Voicemail RTP ports; must not overlap other media ports"`
	RTPMax  int `json:"rtp_port_max"`
	// Pilot is the number subscribers dial to listen to their messages.
	Pilot string `json:"pilot" doc:"The voicemail number subscribers dial to hear their messages: digits (a star code works too, but some phones keep star codes to themselves)"`
	// OwnNumber: calling your own number from your own phone reaches your
	// mailbox too.
	OwnNumber bool `json:"own_number" doc:"Calling your own number from your own phone also reaches your mailbox"`
	// DeclineIsBusy treats a declined call (603) as busy, so it reaches
	// voicemail when the mailbox takes busy calls.
	DeclineIsBusy bool `json:"decline_is_busy" doc:"A call the subscriber declines goes to voicemail like a busy one"`
	// MWISIP and MWISMS are the two ways phones learn of waiting messages.
	MWISIP bool `json:"mwi_sip" doc:"Message waiting by SIP: phones that subscribe to message-summary get a NOTIFY at every change"`
	MWISMS bool `json:"mwi_sms" doc:"Message waiting by SMS: a special message indication (TS 23.040) through the built-in SMSC whenever the number of new messages changes; needs the built-in SMSC"`
	// SMSOnlyUnsubscribed sends the SMS indication only to phones with no
	// SIP subscription.
	SMSOnlyUnsubscribed bool `json:"sms_only_unsubscribed" doc:"Send the SMS indication only to phones without a SIP subscription"`
	MaxMessageSecs      int  `json:"max_message_secs" doc:"Longest message, in seconds"`
	MinMessageSecs      int  `json:"min_message_secs" doc:"Messages shorter than this many seconds are discarded"`
	MaxMessages         int  `json:"max_messages" doc:"Most messages a mailbox keeps, new and heard; callers then hear that the mailbox is full"`
	// RetentionDays deletes heard messages after so many days (0 keeps
	// them).
	RetentionDays int `json:"retention_days" doc:"Heard messages are deleted after this many days; 0 keeps them"`
	PINMin        int `json:"pin_min" doc:"Shortest PIN, in digits"`
	// SayCallerID and Envelope: what is said before each message.
	SayCallerID bool `json:"say_caller_id" doc:"Say the caller's number before each message"`
	Envelope    bool `json:"envelope" doc:"Say when each message was left before playing it"`

	// present is set when a saved site has a voicemail section, so a site
	// from before voicemail gets the defaults.
	present bool
}

const (
	// VoicemailComponent is the voicemail instance's configuration component.
	VoicemailComponent = "voicemail"
	voicemailDir       = "/etc/asterisk-voicemail/"
	// VoicemailUnit is its systemd unit.
	VoicemailUnit = "asterisk-voicemail.service"
	// VoicemailSpool is where messages and greetings are kept, one
	// directory per mailbox (app_voicemail's file storage).
	VoicemailSpool = "/var/lib/asterisk-voicemail/spool/voicemail/" + VoicemailContext
	// VoicemailContext is app_voicemail's mailbox context.
	VoicemailContext = "easyims"
	// VoicemailSMPPSystemID is easyims-mmtel's SMPP account on the SMSC.
	VoicemailSMPPSystemID = "easyims-vm"
	voicemailHookConf     = voicemailDir + "easyims-hook.conf"
	voicemailEndpoint     = "tas"
	vmPINMax              = 10
)

// DefaultVoicemail returns the voicemail defaults (off).
func DefaultVoicemail() Voicemail {
	return Voicemail{IP: "127.0.1.9", Port: 5060, MWIPort: 5062, RTPMin: 36000, RTPMax: 36999, Pilot: "1234",
		OwnNumber: true, DeclineIsBusy: true, MWISIP: true, MWISMS: true, MaxMessageSecs: 180, MinMessageSecs: 2,
		MaxMessages: 100, RetentionDays: 30, PINMin: 4, Envelope: true}
}

// VoicemailHookSecret is the secret-store name of the hook token in the
// voicemail instance's easyims-hook.conf (easyims-mmtel's copy is
// mmtelHookSecret).
func VoicemailHookSecret() string {
	return configengine.SecretName(VoicemailComponent, voicemailHookConf, "token")
}

// MMTelHookSecret is the hook token in mmtel.yaml: easyims-api uses it to
// report counts after the GUI deletes messages.
func MMTelHookSecret() string {
	return configengine.SecretName(MMTelComponent, mmtelConfig, "hook_token")
}

func mmtelSMPPSecret() string {
	return configengine.SecretName(MMTelComponent, mmtelConfig, "smpp_password")
}

// VoicemailOn says whether voicemail runs.
func VoicemailOn(s Site) bool { return s.MMTel.Enabled && s.MMTel.Voicemail.Enabled }

// vmHost is the voicemail domain the TAS sends deposits to. It is not in
// DNS: only the TAS's own decisions reach it.
func vmHost(s Site) string { return "vm." + s.Domain }

// vmSMS says whether the SMS indication is sent (it needs the built-in
// SMSC).
func vmSMS(s Site) bool { return s.MMTel.Voicemail.MWISMS && s.SMSC.Builtin() }

// UnmarshalJSON records that the voicemail section was there.
func (v *Voicemail) UnmarshalJSON(b []byte) error {
	type plain Voicemail
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*v = Voicemail(p)
	v.present = true
	return nil
}

func (v *Voicemail) normalize() {
	d := DefaultVoicemail()
	// A site saved before voicemail existed gets the defaults (its switches
	// would otherwise all read off).
	if !v.present && *v == (Voicemail{}) {
		*v = d
	}
	v.IP = strings.TrimSpace(v.IP)
	if v.IP == "" {
		v.IP = d.IP
	}
	v.Pilot = strings.ReplaceAll(strings.TrimSpace(v.Pilot), " ", "")
	if v.Pilot == "" {
		v.Pilot = d.Pilot
	}
	for _, p := range []struct {
		v *int
		d int
	}{{&v.Port, d.Port}, {&v.MWIPort, d.MWIPort}, {&v.RTPMin, d.RTPMin},
		{&v.RTPMax, d.RTPMax}, {&v.MaxMessageSecs, d.MaxMessageSecs}, {&v.MaxMessages, d.MaxMessages}, {&v.PINMin, d.PINMin}} {
		if *p.v == 0 {
			*p.v = p.d
		}
	}
}

var vmPilotRe = regexp.MustCompile(`^[*#]?[0-9]{2,15}$`)

func (v Voicemail) validate(s Site, bad func(string, ...any)) {
	m := s.MMTel
	if a, err := netip.ParseAddr(v.IP); err != nil || !a.IsLoopback() {
		bad("the voicemail address %q must be a loopback address", v.IP)
	}
	for _, p := range []struct {
		what string
		port int
	}{{"voicemail", v.Port}, {"voicemail MWI", v.MWIPort}} {
		if p.port < 1 || p.port > 65535 {
			bad("%s port %d is out of range", p.what, p.port)
		}
	}
	if v.MWIPort == v.Port {
		bad("the voicemail MWI port must differ from its SIP port %d", v.Port)
	}
	if v.IP == m.IP && (v.Port == m.Port || v.MWIPort == m.Port) {
		bad("voicemail and the TAS share %s: give them different ports or addresses", v.IP)
	}
	if c := m.Conference; focusOn(s) && v.IP == c.IP {
		for _, p := range []int{v.Port, v.MWIPort} {
			if p == c.Port || (c.Enabled && p == c.EventsPort) {
				bad("voicemail and the conference focus share %s:%d", v.IP, p)
			}
		}
	}
	if v.RTPMin < 1024 || v.RTPMax > 65535 || v.RTPMin >= v.RTPMax {
		bad("voicemail RTP ports %d–%d are invalid", v.RTPMin, v.RTPMax)
	} else {
		overlap := func(lo, hi int) bool { return v.RTPMin <= hi && lo <= v.RTPMax }
		if overlap(s.Media.PortMin, s.Media.PortMax) {
			bad("voicemail RTP ports overlap the media ports %d–%d", s.Media.PortMin, s.Media.PortMax)
		}
		if s.PSTN.Enabled && overlap(s.PSTN.RTPMin, s.PSTN.RTPMax) {
			bad("voicemail RTP ports overlap the PSTN gateway's %d–%d", s.PSTN.RTPMin, s.PSTN.RTPMax)
		}
		if focusOn(s) && overlap(m.Conference.RTPMin, m.Conference.RTPMax) {
			bad("voicemail RTP ports overlap the conference focus's %d–%d", m.Conference.RTPMin, m.Conference.RTPMax)
		}
		if v.RTPMax-v.RTPMin+1 < 20 {
			bad("voicemail RTP ports %d–%d are too few (at least 20)", v.RTPMin, v.RTPMax)
		}
	}
	if !vmPilotRe.MatchString(v.Pilot) {
		bad("the voicemail number %q must be 2–15 digits, optionally after * or #", v.Pilot)
	} else {
		clash := func(code string) bool {
			return code != "" && (strings.HasPrefix(v.Pilot, code) || strings.HasPrefix(code, v.Pilot))
		}
		for _, n := range s.PSTN.Emergency.Numbers {
			if clash(n) {
				bad("the voicemail number %s clashes with the emergency number %s", v.Pilot, n)
			}
		}
		if m.FeatureCodes.Enabled {
			for _, c := range m.FeatureCodes.Codes() {
				if clash(c) {
					bad("the voicemail number %s clashes with the feature code %s", v.Pilot, c)
				}
			}
		}
		if s.PSTN.Enabled {
			for _, sc := range s.PSTN.ShortCodes {
				if sc.Enabled && clash(sc.Code) {
					bad("the voicemail number %s clashes with the PSTN gateway's short code %s (%s)", v.Pilot, sc.Code, sc.Name)
				}
			}
		}
	}
	if v.MaxMessageSecs < 10 || v.MaxMessageSecs > 3600 {
		bad("the longest voicemail message must be 10–3600 seconds")
	}
	if v.MinMessageSecs < 0 || v.MinMessageSecs > 10 {
		bad("the shortest voicemail message must be 0–10 seconds")
	}
	if v.MaxMessages < 1 || v.MaxMessages > 9999 {
		bad("a mailbox must hold 1–9999 messages")
	}
	if v.RetentionDays < 0 || v.RetentionDays > 3650 {
		bad("voicemail retention must be 0–3650 days")
	}
	if v.PINMin < 4 || v.PINMin > vmPINMax {
		bad("the shortest voicemail PIN must be 4–%d digits", vmPINMax)
	}
}

// voicemailEndpoint is the voicemail instance's SIP listener, when it runs.
func voicemailSIP(s Site) string {
	if !VoicemailOn(s) {
		return ""
	}
	return fmt.Sprintf("%s:%d", s.MMTel.Voicemail.IP, s.MMTel.Voicemail.Port)
}

// voicemailSlots are voicemail's service-address slots.
func voicemailSlots(s Site) []BindingSlot {
	if !VoicemailOn(s) {
		return nil
	}
	v := s.MMTel.Voicemail
	out := []BindingSlot{{ID: "vm", Component: "Voicemail (Asterisk)", Purpose: "SIP from the TAS", Face: FaceInternal,
		Address: v.IP, Port: v.Port, Ports: strconv.Itoa(v.Port), Proto: "udp+tcp", Active: true},
		{ID: "vm.media", Component: "Voicemail (Asterisk)", Purpose: "Media towards rtpengine", Face: FaceInternal,
			Address: s.Media.IP, Inherited: true, Inherit: "media", Ports: portRange(v.RTPMin, v.RTPMax), Proto: "udp", Active: true}}
	if v.MWISIP {
		out = append(out, BindingSlot{ID: "vm.mwi", Component: "Message waiting (easyims-mmtel)", Purpose: "Message-waiting subscriptions from the TAS", Face: FaceInternal,
			Address: v.IP, Port: v.MWIPort, Ports: strconv.Itoa(v.MWIPort), Proto: "udp", Active: true})
	}
	return out
}

// voicemailFirewall are the openings voicemail needs.
func voicemailFirewall(s Site) []network.Binding {
	if !VoicemailOn(s) {
		return nil
	}
	v := s.MMTel.Voicemail
	out := []network.Binding{
		{Address: v.IP, UsedBy: "Voicemail", Proto: "tcp+udp", Ports: strconv.Itoa(v.Port), From: network.FromLocal},
		{Address: s.Media.IP, UsedBy: "Voicemail (media)", Proto: "udp", Ports: portRange(v.RTPMin, v.RTPMax), From: network.FromLocal}}
	if v.MWISIP {
		out = append(out, network.Binding{Address: v.IP, UsedBy: "Message waiting (easyims-mmtel)", Proto: "udp", Ports: strconv.Itoa(v.MWIPort), From: network.FromLocal})
	}
	return out
}

// voicemailDaemon is easyims-mmtel's voicemail section.
func voicemailDaemon(s Site) daemon.Voicemail {
	if !VoicemailOn(s) {
		return daemon.Voicemail{}
	}
	v := s.MMTel.Voicemail
	d := daemon.Voicemail{Enabled: true, Host: vmHost(s), Pilot: v.Pilot, OwnNumber: v.OwnNumber, Context: VoicemailContext,
		HookToken: "«secret:" + MMTelHookSecret() + "»", PINMin: v.PINMin, PINMax: vmPINMax, LockAfter: 5, LockMinutes: 15}
	d.MWI.SIP = v.MWISIP
	if v.MWISIP {
		d.MWI.Listen = netJoin(v.IP, v.MWIPort)
		d.MWI.Account = "sip:" + strings.TrimLeft(v.Pilot, "*#") + "@" + s.Domain
		if v.Pilot[0] == '*' || v.Pilot[0] == '#' {
			d.MWI.Account = "sip:" + strings.ReplaceAll(strings.ReplaceAll(v.Pilot, "*", "%2A"), "#", "%23") + "@" + s.Domain
		}
	}
	if vmSMS(s) {
		d.MWI.SMS = true
		d.MWI.SMSOnlyUnsubscribed = v.SMSOnlyUnsubscribed
		d.MWI.SMPP = netJoin(SMSCAPIAddr, s.SMSC.SMPPPort)
		d.MWI.SMPPSystemID = VoicemailSMPPSystemID
		d.MWI.SMPPPassword = "«secret:" + mmtelSMPPSecret() + "»"
		d.MWI.SMSCAPIPort = s.SMSC.APIPort
	}
	return d
}

// voicemailFiles renders the voicemail instance's files; none while it is
// off.
func voicemailFiles(s Site) []File {
	if !VoicemailOn(s) {
		return nil
	}
	f := func(name, content string) File {
		return File{Path: voicemailDir + name, Component: VoicemailComponent, Content: content, Mode: 0o640, Owner: "root", Group: "asterisk"}
	}
	return []File{
		f("asterisk.conf", vmAsteriskConf),
		f("modules.conf", vmModules),
		f("pjsip.conf", vmPJSIP(s)),
		f("extensions.conf", vmDialplan),
		f("voicemail.conf", vmConf(s)),
		f("extconfig.conf", vmExtconfig(s)),
		f("res_curl.conf", vmGenerated+"\n[globals]\nuseragent=EasyIMS-Voicemail\n"),
		f("easyims-hook.conf", vmGenerated+"\n; easyims-mmtel's control port and the hook token (the hook runs as asterisk).\nurl=http://127.0.0.1:"+
			strconv.Itoa(s.MMTel.ControlPort)+"\ntoken=«secret:"+VoicemailHookSecret()+"»\n"),
		f("rtp.conf", vmRTP(s)),
		f("logger.conf", vmLogger),
		f("cdr.conf", vmGenerated+"\n[general]\nenable=no\n"),
		f("cel.conf", vmGenerated+"\n[general]\nenable=no\n"),
		f("manager.conf", vmGenerated+"\n[general]\nenabled=no\n"),
		f("http.conf", vmGenerated+"\n[general]\nenabled=no\n"),
		f("acl.conf", vmGenerated),
		f("udptl.conf", vmGenerated+"\n[general]\n"),
		f("features.conf", vmGenerated+"\n[general]\n"),
		f("ccss.conf", vmGenerated+"\n[general]\n"),
		f("pjproject.conf", vmGenerated),
		f("stasis.conf", vmGenerated),
		f("adsi.conf", vmGenerated+"\n[intro]\n"),
		f("smdi.conf", vmGenerated+"\n[interfaces]\n"),
		f("indications.conf", conferenceIndications),
		{Path: "/etc/systemd/system/" + VoicemailUnit, Component: VoicemailComponent, Content: vmUnit, Mode: 0o644, Owner: "root", Group: "root", Unit: true},
	}
}

const vmGenerated = "; Generated by EasyIMS (voicemail). Edit in MMTel services → Voicemail, or here in\n; Advanced mode: EasyIMS keeps your edits when it can merge them.\n"

const vmAsteriskConf = vmGenerated + `
[directories]
astetcdir => /etc/asterisk-voicemail
astmoddir => /usr/lib/x86_64-linux-gnu/asterisk/modules
astvarlibdir => /var/lib/asterisk-voicemail
astdbdir => /var/lib/asterisk-voicemail
astkeydir => /var/lib/asterisk-voicemail
astdatadir => /usr/share/asterisk
astagidir => /usr/share/asterisk/agi-bin
; Messages and greetings: spool/voicemail/easyims/<mailbox>/.
astspooldir => /var/lib/asterisk-voicemail/spool
astrundir => /run/asterisk-voicemail
astlogdir => /var/log/asterisk-voicemail
astsbindir => /usr/sbin

[options]
documentation_language = en_US
defaultlanguage = en
nocolor = yes

[files]
astctlpermissions = 0660
astctlowner = asterisk
astctlgroup = asterisk
astctl = asterisk.ctl
`

const vmModules = vmGenerated + `
[modules]
; Only what voicemail uses is loaded.
autoload=no

; Configuration, timing and media.
load => pbx_config.so
load => res_sorcery_config.so
load => res_sorcery_memory.so
load => res_sorcery_astdb.so
load => res_timing_timerfd.so
load => res_rtp_asterisk.so

; SIP (PJSIP): calls come from the TAS only.
load => res_pjproject.so
load => res_pjsip.so
load => res_pjsip_session.so
load => res_pjsip_authenticator_digest.so
load => res_pjsip_pubsub.so
load => chan_pjsip.so
load => res_pjsip_endpoint_identifier_ip.so
load => res_pjsip_caller_id.so
load => res_pjsip_sdp_rtp.so
load => res_pjsip_header_funcs.so
load => res_pjsip_dtmf_info.so
load => res_pjsip_rfc3326.so
load => res_pjsip_dlg_options.so
load => res_pjsip_logger.so

; Codecs: AMR and AMR-WB (IMS phones), G.722 and G.711; messages are kept
; as 16 kHz WAV (wav16).
load => codec_amr.so
load => res_format_attr_amr.so
load => codec_g722.so
load => codec_ulaw.so
load => codec_alaw.so
load => codec_a_mu.so
load => codec_resample.so
load => format_wav.so
load => format_pcm.so
load => format_sln.so

; Voicemail: app_voicemail (it needs res_adsi and res_smdi, both idle
; here), mailboxes found over HTTP (res_config_curl realtime).
load => res_adsi.so
load => res_smdi.so
load => app_voicemail.so
load => res_curl.so
load => func_curl.so
load => res_config_curl.so

; Dialplan: the login asks for a mailbox and PIN (Read) and checks them
; through the hook (SHELL).
load => app_playback.so
load => app_read.so
load => func_shell.so
load => func_strings.so
load => func_logic.so
load => func_channel.so
load => func_callerid.so
`

func vmPJSIP(s Site) string {
	v := s.MMTel.Voicemail
	return vmGenerated + fmt.Sprintf(`
[global]
type=global
user_agent=EasyIMS-Voicemail
endpoint_identifier_order=ip

[system]
type=system
disable_tcp_switch=yes

; Signalling only with the TAS (loopback); media on %[1]s towards rtpengine.
[t-udp]
type=transport
protocol=udp
bind=%[2]s:%[3]d
external_media_address=%[1]s

[t-tcp]
type=transport
protocol=tcp
bind=%[2]s:%[3]d
external_media_address=%[1]s

; The TAS: every call comes from it. Calls from anywhere else match no
; endpoint and are refused.
[%[4]s]
type=endpoint
transport=t-udp
context=voicemail
aors=%[4]s
disallow=all
allow=amrwb,amr,g722,ulaw,alaw
incoming_call_offer_pref=remote_first
direct_media=no
rtp_symmetric=yes
force_rport=yes
rewrite_contact=no
dtmf_mode=rfc4733
100rel=peer_supported
timers=yes
trust_id_inbound=yes
send_pai=no
send_rpid=no
send_connected_line=no
allow_transfer=no
; A caller whose media stopped (gone without a BYE) is dropped.
rtp_timeout=60
language=en

[%[4]s]
type=aor
contact=sip:%[5]s:%[6]d

[%[4]s]
type=identify
endpoint=%[4]s
match=%[5]s
`, firstNonEmpty(s.Media.IP, v.IP), v.IP, v.Port, voicemailEndpoint, s.MMTel.IP, s.MMTel.Port)
}

// vmDialplan: the TAS sends every call to the extension "vm" with
// X-EasyIMS-VM saying what to do (deposit, main or login), and for a
// deposit or main X-EasyIMS-VM-Box (the mailbox) and, for a deposit,
// X-EasyIMS-VM-Why (busy or unavail). The TAS sets them from easyims-
// mmtel's decision and removes any a caller sent; nothing else reaches
// this instance. A login asks for a mailbox number and PIN (Asterisk's
// stock prompts) and checks them with easyims-mmtel (the hook prints ok,
// wrong, locked or error); the mailbox then opens without Asterisk's own
// password prompt (s). Three tries; a locked mailbox ends the call.
const vmDialplan = vmGenerated + `
[general]
static=yes
writeprotect=yes
clearglobalvars=no

[globals]
HOOK=/usr/bin/easyims-mmtel -vm-hook /etc/asterisk-voicemail/easyims-hook.conf

[voicemail]
exten => vm,1,Set(MODE=${PJSIP_HEADER(read,X-EasyIMS-VM)})
 same => n,Set(BOX=${FILTER(0123456789,${PJSIP_HEADER(read,X-EasyIMS-VM-Box)})})
 same => n,GotoIf($["${MODE}" = "deposit" & "${BOX}" != ""]?vm-deposit,s,1)
 same => n,GotoIf($["${MODE}" = "main" & "${BOX}" != ""]?vm-main,s,1)
 same => n,GotoIf($["${MODE}" = "login"]?vm-login,s,1)
 same => n,Hangup(21)

; The pause lets the phone's media start (a VoLTE phone sets up its voice
; bearer on the answer).
[vm-deposit]
exten => s,1,Set(WHY=${IF($["${PJSIP_HEADER(read,X-EasyIMS-VM-Why)}" = "busy"]?b:u)})
 same => n,Answer()
 same => n,Wait(1)
 same => n,VoiceMail(${BOX}@easyims,${WHY})
 same => n,Hangup()

[vm-main]
exten => s,1,Answer()
 same => n,Wait(1)
 same => n,VoiceMailMain(${BOX}@easyims,s)
 same => n,Hangup()

[vm-login]
exten => s,1,Answer()
 same => n,Wait(1)
 same => n,Set(TRIES=0)
 same => n,Set(ASK=vm-login)
 same => n(again),Set(TRIES=$[${TRIES} + 1])
 same => n,GotoIf($[${TRIES} > 3]?bye)
 same => n,Read(LBOX,${ASK},20,,1,8)
 same => n,Set(LBOX=${FILTER(0123456789,${LBOX})})
 same => n,Read(LPIN,vm-password,10,,1,8)
 same => n,Set(LPIN=${FILTER(0123456789,${LPIN})})
 same => n,Set(ASK=vm-incorrect-mailbox)
 same => n,GotoIf($["${LBOX}" = "" | "${LPIN}" = ""]?again)
 same => n,Set(R=${SHELL(${HOOK} pin-check ${LBOX} ${LPIN})})
 same => n,Set(LPIN=)
 same => n,GotoIf($["${R}" = "ok"]?open)
 same => n,GotoIf($["${R}" = "wrong"]?again)
 same => n,Playback(vm-incorrect&vm-goodbye)
 same => n,Hangup()
 same => n(open),VoiceMailMain(${LBOX}@easyims,s)
 same => n,Hangup()
 same => n(bye),Playback(vm-goodbye)
 same => n,Hangup()
`

func vmConf(s Site) string {
	v := s.MMTel.Voicemail
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	hook := "/usr/bin/easyims-mmtel -vm-hook " + voicemailHookConf
	return vmGenerated + fmt.Sprintf(`
; Mailboxes are not listed here: Asterisk finds them in easyims-mmtel's
; database (extconfig.conf, res_config_curl), which also checks and keeps
; the PINs (hashed); a mailbox here has no password of its own.
[general]
format=wav16
attach=no
maxmsg=%[1]d
maxsecs=%[2]d
minsecs=%[3]d
maxsilence=10
silencethreshold=128
maxlogins=3
review=no
operator=no
envelope=%[4]s
saycid=%[5]s
sayduration=yes
saydurationm=1
nextaftercmd=yes
forcename=no
forcegreetings=no
searchcontexts=no
minpassword=%[6]d
; Counts to easyims-mmtel after every deposit and listening session (the
; message-waiting indication); a new PIN chosen in the mailbox menu is
; checked and stored by easyims-mmtel.
externnotify=%[7]s notify
externpasscheck=%[7]s pin-valid
externpass=%[7]s pin-set
`, v.MaxMessages, v.MaxMessageSecs, v.MinMessageSecs, yn(v.Envelope), yn(v.SayCallerID), v.PINMin, hook)
}

func vmExtconfig(s Site) string {
	return vmGenerated + fmt.Sprintf(`
; Mailboxes (read only, no PINs) from easyims-mmtel on loopback.
[settings]
voicemail => curl,http://127.0.0.1:%d/v1/vm/rt
`, s.MMTel.ControlPort)
}

func vmRTP(s Site) string {
	v := s.MMTel.Voicemail
	return vmGenerated + fmt.Sprintf(`
[general]
; Must not overlap rtpengine's (%d–%d), the PSTN gateway's or the
; conference focus's ports.
rtpstart=%d
rtpend=%d
strictrtp=yes
icesupport=no
`, s.Media.PortMin, s.Media.PortMax, v.RTPMin, v.RTPMax)
}

const vmLogger = vmGenerated + `
[general]
dateformat=%F %T.%3q

[logfiles]
syslog.local0 => notice,warning,error
`

const vmUnit = `# Generated by EasyIMS (voicemail). Voicemail: a third Asterisk instance
# with its own configuration (/etc/asterisk-voicemail) and spool
# (/var/lib/asterisk-voicemail); mailboxes and PINs are easyims-mmtel's.
[Unit]
Description=EasyIMS voicemail (Asterisk)
Documentation=man:asterisk(8)
After=network-online.target kamailio-tas.service easyims-mmtel.service
Wants=network-online.target

[Service]
Type=notify
User=asterisk
Group=asterisk
RuntimeDirectory=asterisk-voicemail
StateDirectory=asterisk-voicemail
StateDirectoryMode=0750
LogsDirectory=asterisk-voicemail
WorkingDirectory=/var/lib/asterisk-voicemail
ExecStart=/usr/sbin/asterisk -g -f -C /etc/asterisk-voicemail/asterisk.conf
ExecReload=/usr/sbin/asterisk -C /etc/asterisk-voicemail/asterisk.conf -rx 'core reload'
Restart=on-failure
RestartSec=2
StandardOutput=null
LimitNOFILE=65536
NoNewPrivileges=yes
ProtectSystem=full
ProtectHome=yes
PrivateTmp=yes
UMask=0027

[Install]
WantedBy=multi-user.target
`
