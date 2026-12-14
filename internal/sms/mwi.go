package sms

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Voicemail message-waiting indication by SMS (ADR-0033): the special SMS
// message indication of TS 23.040 §9.2.3.24.2 in the user data header,
// with the message-waiting coding group of TS 23.038 §4 in TP-DCS for
// phones that read only that. The SMSC passes both through to the
// SMS-DELIVER unchanged.

// MWI is one indication: the number of new voice messages (0 clears it).
type MWI struct {
	From  string // the voicemail number (digits; "+" for international)
	To    string // the subscriber
	Count int
}

// MWIUDH is the user data header: IEI 0x01, length 2, octet 1 0x00 (voice
// message waiting, profile 1, discard the message after updating the
// indication), octet 2 the count (0–255).
func MWIUDH(count int) []byte {
	return []byte{0x04, 0x01, 0x02, 0x00, byte(min(max(count, 0), 255))}
}

// MWIDCS is TP-DCS 1100 0x00 (message waiting indication group, discard
// message): bit 3 sets or clears the indication, bits 1–0 = 00 voicemail.
func MWIDCS(count int) byte {
	if count > 0 {
		return 0xC8
	}
	return 0xC0
}

// SendMWI binds to the SMSC's SMPP server at addr and submits the
// indication: esm_class with UDHI, the coding group as data_coding and a
// short_message that is only the header (no text).
func SendMWI(ctx context.Context, addr, systemID, password string, m MWI) (Part, error) {
	sTon, sNpi, src, err := address(m.From)
	if err != nil {
		return Part{}, fmt.Errorf("sender: %w", err)
	}
	dTon, dNpi, dst, err := address(m.To)
	if err != nil {
		return Part{}, fmt.Errorf("recipient: %w", err)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Part{}, fmt.Errorf("the SMSC's SMPP server is not answering: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	c := &smppConn{rw: bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))}
	var b bytes.Buffer
	w := cstr{&b}
	w.s(systemID)
	w.s(password)
	w.s("EASYIMS")
	w.u8(0x34)
	w.u8(0)
	w.u8(0)
	w.s("")
	if _, err := c.call("bind_transmitter", cmdBindTransmitter, cmdBindTransmitterR, b.Bytes()); err != nil {
		return Part{}, err
	}
	b.Reset()
	sm := MWIUDH(m.Count)
	w.s("") // service_type
	w.u8(sTon)
	w.u8(sNpi)
	w.s(src)
	w.u8(dTon)
	w.u8(dNpi)
	w.s(dst)
	w.u8(0x40) // esm_class: UDHI
	w.u8(0)    // protocol_id
	w.u8(0)    // priority_flag
	w.s("")    // schedule_delivery_time
	w.s("")    // validity_period
	w.u8(0)    // registered_delivery
	w.u8(1)    // replace_if_present_flag: a newer indication replaces a waiting one
	w.u8(MWIDCS(m.Count))
	w.u8(0) // sm_default_msg_id
	w.u8(byte(len(sm)))
	b.Write(sm)
	resp, err := c.call("submit_sm", cmdSubmitSM, cmdSubmitSMResp, b.Bytes())
	if err != nil {
		return Part{}, err
	}
	id, _, _ := bytes.Cut(resp.body, []byte{0})
	_, _ = c.call("unbind", cmdUnbind, cmdUnbindResp, nil)
	return Part{MessageID: string(id)}, nil
}

// SendMWIEnsured sends an indication as systemID; when the SMSC does not
// know the account or its password, the account (named name) is set first
// and the bind retried while the SMSC reloads its accounts.
func (c *Client) SendMWIEnsured(ctx context.Context, smppAddr, name, systemID, password string, m MWI) (Part, error) {
	p, err := SendMWI(ctx, smppAddr, systemID, password, m)
	if !bindRefused(err) {
		return p, err
	}
	if err := c.EnsureAccountNamed(ctx, name, systemID, password); err != nil {
		return Part{}, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return Part{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		p, err = SendMWI(ctx, smppAddr, systemID, password, m)
		if !bindRefused(err) || time.Now().After(deadline) {
			return p, err
		}
	}
}

// EnsureAccountNamed creates or updates an SMPP server account (a
// transmitter allowed from 127.0.0.1) with this password.
func (c *Client) EnsureAccountNamed(ctx context.Context, name, systemID, password string) error {
	if systemID == "" || password == "" {
		return errors.New("an SMPP account needs a system id and a password")
	}
	var accs []smppAccount
	if err := c.do(ctx, http.MethodGet, "/api/v1/smpp/server/accounts", nil, &accs); err != nil {
		return err
	}
	want := smppAccount{Name: name, SystemID: systemID, Password: password, AllowedIP: "127.0.0.1",
		BindType: "transmitter", ThroughputLimit: 20, Enabled: true}
	for _, a := range accs {
		if a.SystemID == systemID {
			return c.do(ctx, http.MethodPut, "/api/v1/smpp/server/accounts/"+url.PathEscape(a.ID), want, nil)
		}
	}
	return c.do(ctx, http.MethodPost, "/api/v1/smpp/server/accounts", want, nil)
}
