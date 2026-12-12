package conf

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"time"
)

// ConfInfoType is the conference event package's body (RFC 4575).
const ConfInfoType = "application/conference-info+xml"

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// conferenceInfo renders a full-state conference-info document. version
// counts the NOTIFYs of one subscription (RFC 4575 §4.6.1).
func conferenceInfo(in Info, version int, focusHost string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<conference-info xmlns="urn:ietf:params:xml:ns:conference-info" entity="%s" state="full" version="%d">`+"\n",
		esc(in.URI), version)
	b.WriteString(" <conference-description>\n  <subject>Conference</subject>\n")
	fmt.Fprintf(&b, "  <maximum-user-count>%d</maximum-user-count>\n", in.Max)
	b.WriteString(" </conference-description>\n <conference-state>\n")
	connected := 0
	for _, u := range in.Users {
		if u.State == StateConnected || u.State == StateOnHold {
			connected++
		}
	}
	fmt.Fprintf(&b, "  <user-count>%d</user-count>\n  <active>%t</active>\n  <locked>false</locked>\n", connected, in.Active)
	b.WriteString(" </conference-state>\n <users>\n")
	for _, u := range in.Users {
		entity := u.URI
		if entity == "" {
			entity = "sip:" + u.Channel + "@" + focusHost
		}
		fmt.Fprintf(&b, `  <user entity="%s" state="full">`+"\n", esc(entity))
		if u.Name != "" {
			fmt.Fprintf(&b, "   <display-text>%s</display-text>\n", esc(u.Name))
		}
		if u.Creator {
			b.WriteString("   <roles><entry>creator</entry></roles>\n")
		}
		fmt.Fprintf(&b, `   <endpoint entity="%s" state="full">`+"\n", esc(entity))
		fmt.Fprintf(&b, "    <status>%s</status>\n", esc(u.State))
		method := "dialed-in"
		if u.dialled {
			method = "dialed-out"
		}
		fmt.Fprintf(&b, "    <joining-method>%s</joining-method>\n", method)
		if !u.Joined.IsZero() {
			fmt.Fprintf(&b, "    <joining-info><when>%s</when></joining-info>\n", u.Joined.UTC().Format(time.RFC3339))
		}
		media := "sendrecv"
		switch u.State {
		case StateOnHold:
			media = "sendonly"
		case StateDialing, StateAlerting:
			media = "inactive"
		}
		fmt.Fprintf(&b, "    <media id=\"1\"><type>audio</type><status>%s</status></media>\n", media)
		b.WriteString("   </endpoint>\n  </user>\n")
	}
	b.WriteString(" </users>\n</conference-info>\n")
	return b.Bytes()
}
