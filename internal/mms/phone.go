package mms

import (
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"strings"
)

// PhoneSettings are what one phone needs to send and fetch MMS.
type PhoneSettings struct {
	MSISDN string `json:"msisdn"`
	// MMSCURL is the URL the phone posts to; in token mode it carries the
	// phone's token and is shown only when the token is issued.
	MMSCURL string `json:"mmsc_url" doc:"The MMSC URL to enter on the phone"`
	// URLComplete is false when the URL lacks the token (token mode,
	// outside the moment it is issued).
	URLComplete bool   `json:"url_complete" doc:"The URL is complete; false in token mode when it is not being issued (issue a new link to see it)"`
	APN         string `json:"apn" doc:"The APN (data network) carrying MMS"`
	APNType     string `json:"apn_type" doc:"Android's APN type field"`
	MMSProxy    string `json:"mms_proxy" doc:"MMS proxy: none"`
	MMSPort     string `json:"mms_port" doc:"MMS proxy port: none"`
	MCC         string `json:"mcc"`
	MNC         string `json:"mnc"`
	MaxBytes    int    `json:"max_message_bytes" doc:"MMS max message size for the phone's settings"`
	// MobileConfig is an iPhone configuration profile with the APN and MMS
	// settings (only with a complete URL).
	MobileConfig string `json:"mobileconfig,omitempty" required:"false" doc:"iPhone configuration profile (.mobileconfig) with these settings; only with a complete URL"`
}

// PhoneInput is what the settings are made from.
type PhoneInput struct {
	MSISDN, URL, APN, MCC, MNC, Domain string
	Complete                           bool
	MaxBytes                           int
}

// Settings makes a phone's settings.
func Settings(in PhoneInput) PhoneSettings {
	ps := PhoneSettings{MSISDN: in.MSISDN, MMSCURL: in.URL, URLComplete: in.Complete, APN: in.APN, APNType: "default,supl,mms",
		MCC: in.MCC, MNC: in.MNC, MaxBytes: in.MaxBytes}
	if in.Complete {
		ps.MobileConfig = MobileConfig(in)
	}
	return ps
}

// uuidOf is a stable UUID-shaped identifier: a phone's profile replaces
// its earlier one when installed again.
func uuidOf(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	h[6] = h[6]&0x0f | 0x50
	h[8] = h[8]&0x3f | 0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16]))
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// MobileConfig is an iPhone configuration profile: a Cellular payload
// whose APN carries the MMS keys. Apple's published schema has no MMS
// keys; these are the ones known to work on real iPhones (ADR-0030), and
// entering the settings by hand is the fallback.
func MobileConfig(in PhoneInput) string {
	id := "org.easyims.mms." + in.Domain
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w(`<?xml version="1.0" encoding="UTF-8"?>`)
	w(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`)
	w(`<plist version="1.0">`)
	w(`<dict>`)
	w(`	<key>PayloadContent</key>`)
	w(`	<array>`)
	w(`		<dict>`)
	w(`			<key>APNs</key>`)
	w(`			<array>`)
	w(`				<dict>`)
	w(`					<key>Name</key>`)
	w(`					<string>%s</string>`, esc(in.APN))
	w(`					<key>MMSCURL</key>`)
	w(`					<string>%s</string>`, esc(in.URL))
	w(`					<key>MMSMaxMessageSize</key>`)
	w(`					<integer>%d</integer>`, in.MaxBytes)
	w(`				</dict>`)
	w(`			</array>`)
	w(`			<key>PayloadDisplayName</key>`)
	w(`			<string>Cellular data and MMS</string>`)
	w(`			<key>PayloadIdentifier</key>`)
	w(`			<string>%s.cellular</string>`, esc(id))
	w(`			<key>PayloadType</key>`)
	w(`			<string>com.apple.cellular</string>`)
	w(`			<key>PayloadUUID</key>`)
	w(`			<string>%s</string>`, uuidOf(id, "cellular", in.MSISDN))
	w(`			<key>PayloadVersion</key>`)
	w(`			<integer>1</integer>`)
	w(`		</dict>`)
	w(`	</array>`)
	w(`	<key>PayloadDescription</key>`)
	w(`	<string>MMS settings for %s: the data APN %s and the MMSC.</string>`, esc(in.MSISDN), esc(in.APN))
	w(`	<key>PayloadDisplayName</key>`)
	w(`	<string>MMS (%s)</string>`, esc(in.Domain))
	w(`	<key>PayloadIdentifier</key>`)
	w(`	<string>%s</string>`, esc(id))
	w(`	<key>PayloadRemovalDisallowed</key>`)
	w(`	<false/>`)
	w(`	<key>PayloadType</key>`)
	w(`	<string>Configuration</string>`)
	w(`	<key>PayloadUUID</key>`)
	w(`	<string>%s</string>`, uuidOf(id, "profile", in.MSISDN))
	w(`	<key>PayloadVersion</key>`)
	w(`	<integer>1</integer>`)
	w(`</dict>`)
	w(`</plist>`)
	return b.String()
}
