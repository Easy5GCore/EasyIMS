package tracing

import (
	"context"
	"log/slog"
	"testing"
)

func sipReq(lines ...string) *msgRow {
	b := ""
	for _, l := range lines {
		b += l + "\r\n"
	}
	return &msgRow{Proto: "sip", IsRequest: true, Payload: []byte(b + "Content-Length: 0\r\n\r\n")}
}

func TestAnnotateCall(t *testing.T) {
	parts := []Participant{{Key: "UE 10.0.0.1", Role: RoleUE}, {Key: "P-CSCF", Role: RolePCSCF}, {Key: "S-CSCF", Role: RoleSCSCF},
		{Key: "UE 10.0.0.2", Role: RoleUE}, {Key: "PSTN GW", Role: RolePSTN}}
	msgs := []*msgRow{
		sipReq("REGISTER sip:ims.example SIP/2.0", "From: <sip:001010000009901@ims.example>;tag=1", "To: <sip:001010000009901@ims.example>",
			`Authorization: Digest username="001010000009901@ims.example", realm="ims.example"`, "CSeq: 1 REGISTER"),
		sipReq("INVITE sip:15550009902@ims.example SIP/2.0", "From: <sip:15550009901@ims.example>;tag=1", "To: <sip:15550009902@ims.example>",
			"P-Preferred-Identity: <sip:15550009901@ims.example>", "CSeq: 1 INVITE"),
		sipReq("INVITE sip:15550009902@ims.example SIP/2.0", "From: <sip:15550009901@ims.example>;tag=1", "To: <sip:15550009902@ims.example>",
			"P-Asserted-Identity: <sip:15550009901@ims.example>, <tel:+15550009901>", "CSeq: 1 INVITE"),
		sipReq("INVITE sip:001010000009902@10.0.0.2:5060 SIP/2.0", "From: <sip:15550009901@ims.example>;tag=1", "To: <sip:15550009902@ims.example>",
			"P-Called-Party-ID: <sip:15550009902@ims.example>", "CSeq: 1 INVITE"),
		sipReq("BYE sip:001010000009902@10.0.0.2:5060 SIP/2.0", "From: <sip:15550009901@ims.example>;tag=1", "To: <sip:15550009902@ims.example>;tag=9", "CSeq: 2 BYE"),
	}
	cols := [][2]int{{0, 1}, {0, 1}, {1, 2}, {1, 3}, {0, 1}}
	hss := map[string][2]string{"15550009901": {"001010000009901", "15550009901"}, "15550009902": {"001010000009902", "15550009902"}}
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	s.SetSubscriberFinder(func(_ context.Context, id string) (string, string, bool) {
		r, ok := hss[id]
		return r[0], r[1], ok
	})
	s.annotate(context.Background(), parts, msgs, func(i int) (int, int) { return cols[i][0], cols[i][1] })
	if parts[0].Direction != "MO" || parts[3].Direction != "MT" || parts[1].Direction != "" || parts[4].Direction != "" {
		t.Errorf("directions: %q %q %q %q", parts[0].Direction, parts[1].Direction, parts[3].Direction, parts[4].Direction)
	}
	if r := parts[0].Subscriber; r == nil || !r.Known || r.IMSI != "001010000009901" || r.MSISDN != "15550009901" || r.IMPU != "sip:15550009901@ims.example" {
		t.Errorf("UE1: %+v", r)
	}
	if r := parts[3].Subscriber; r == nil || !r.Known || r.IMSI != "001010000009902" || r.IMPU != "sip:15550009902@ims.example" {
		t.Errorf("UE2: %+v", r)
	}
}

func TestAnnotateInboundPSTN(t *testing.T) {
	parts := []Participant{{Key: "PSTN GW", Role: RolePSTN}, {Key: "I-CSCF", Role: RoleICSCF}, {Key: "UE 10.0.0.2", Role: RoleUE}}
	msgs := []*msgRow{
		sipReq("INVITE sip:15550009902@ims.example SIP/2.0", `From: "sipp" <sip:sipp@ims.example>;tag=1`, "To: <sip:15550009902@ims.example>", "CSeq: 1 INVITE"),
		sipReq("INVITE sip:001010000009902@10.0.0.2:5060 SIP/2.0", `From: "sipp" <sip:sipp@ims.example>;tag=1`, "To: <sip:15550009902@ims.example>", "CSeq: 1 INVITE"),
	}
	cols := [][2]int{{0, 1}, {1, 2}}
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler)) // no HSS: what the messages say
	s.annotate(context.Background(), parts, msgs, func(i int) (int, int) { return cols[i][0], cols[i][1] })
	if parts[0].Direction != "MO" || parts[2].Direction != "MT" {
		t.Errorf("directions: %q %q", parts[0].Direction, parts[2].Direction)
	}
	if r := parts[2].Subscriber; r == nil || r.Known || r.MSISDN != "15550009902" || r.IMSI != "001010000009902" {
		t.Errorf("UE: %+v", r)
	}
}
