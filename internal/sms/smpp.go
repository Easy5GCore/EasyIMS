package sms

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"
)

// A minimal SMPP 3.4 ESME: bind as a transmitter, submit_sm, unbind. It
// is how EasyIMS hands the SMSC a test message, as an application would.

const (
	cmdGenericNack      = 0x80000000
	cmdBindTransmitter  = 0x00000002
	cmdBindTransmitterR = 0x80000002
	cmdSubmitSM         = 0x00000004
	cmdSubmitSMResp     = 0x80000004
	cmdUnbind           = 0x00000006
	cmdUnbindResp       = 0x80000006
	cmdEnquireLink      = 0x00000015
	cmdEnquireLinkResp  = 0x80000015
)

// smppStatusNames are the SMPP 3.4 command_status values (5.1.3) an SMSC
// returns most often.
var smppStatusNames = map[uint32]string{
	0x01: "message length is invalid", 0x02: "command length is invalid", 0x03: "invalid command ID",
	0x04: "incorrect bind status", 0x05: "already bound", 0x08: "system error", 0x0A: "invalid source address",
	0x0B: "invalid destination address", 0x0D: "bind failed", 0x0E: "invalid password", 0x0F: "invalid system ID",
	0x14: "message queue full", 0x45: "submit failed", 0x58: "throttled",
}

// SMPPError is a non-zero command_status.
type SMPPError struct {
	Command string
	Status  uint32
}

func (e *SMPPError) Error() string {
	n := smppStatusNames[e.Status]
	if n == "" {
		n = "error"
	}
	return fmt.Sprintf("%s: SMPP status %#x (%s)", e.Command, e.Status, n)
}

type pdu struct {
	cmd, status, seq uint32
	body             []byte
}

type cstr struct{ b *bytes.Buffer }

func (c cstr) s(v string) { c.b.WriteString(v); c.b.WriteByte(0) }
func (c cstr) u8(v byte)  { c.b.WriteByte(v) }

// Submission is a test message to hand to the SMSC.
type Submission struct {
	From string // international digits, or blank for the SC address
	To   string // as a subscriber would dial it; "+" for international
	Text string
}

// Part is one submit_sm and the message id the SMSC gave it.
type Part struct {
	MessageID string `json:"message_id"`
}

// Encode chooses the encoding: GSM 7-bit (unpacked, data_coding 0) for
// up to 160 characters, else UCS-2 (data_coding 8), split into parts of
// 67 characters with a concatenation header when it is longer than 70.
// It returns the data coding and the short_message of each part.
func Encode(text string, ref byte) (dataCoding byte, parts [][]byte, udhi bool) {
	if sept, ok := GSM7Septets(text); ok && len(sept) <= 160 {
		return 0x00, [][]byte{sept}, false
	}
	u := utf16.Encode([]rune(text))
	if len(u) <= 70 {
		return 0x08, [][]byte{UCS2(text)}, false
	}
	var chunks [][]uint16
	for len(u) > 0 {
		n := 67
		if n > len(u) {
			n = len(u)
		}
		// Don't split a surrogate pair.
		if n < len(u) && utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xDC00 {
			n--
		}
		chunks = append(chunks, u[:n])
		u = u[n:]
	}
	for i, c := range chunks {
		p := []byte{0x05, 0x00, 0x03, ref, byte(len(chunks)), byte(i + 1)}
		for _, x := range c {
			p = append(p, byte(x>>8), byte(x))
		}
		parts = append(parts, p)
	}
	return 0x08, parts, true
}

// address gives an SMPP address's TON, NPI and digits: "+" and digits is
// international, other digits are left for the SMSC's numbering plan.
func address(v string) (ton, npi byte, addr string, err error) {
	v = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(strings.TrimSpace(v))
	intl := strings.HasPrefix(v, "+")
	v = strings.TrimPrefix(v, "+")
	if v == "" || len(v) > 20 {
		return 0, 0, "", fmt.Errorf("a number needs 1 to 20 digits")
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, 0, "", fmt.Errorf("%q is not a number", v)
		}
	}
	if intl {
		return 1, 1, v, nil
	}
	return 0, 1, v, nil
}

var smppRef atomic.Uint32

// SendSMPP binds to the SMSC's SMPP server at addr, submits s and
// unbinds. It returns the SMSC's message id for each part.
func SendSMPP(ctx context.Context, addr, systemID, password string, s Submission) ([]Part, error) {
	sTon, sNpi, src, err := address(s.From)
	if err != nil {
		return nil, fmt.Errorf("sender: %w", err)
	}
	dTon, dNpi, dst, err := address(s.To)
	if err != nil {
		return nil, fmt.Errorf("recipient: %w", err)
	}
	if strings.TrimSpace(s.Text) == "" {
		return nil, errors.New("the message is empty")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("the SMSC's SMPP server is not answering: %w", err)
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
	w.u8(0x34) // interface_version 3.4
	w.u8(0)
	w.u8(0)
	w.s("")
	if _, err := c.call("bind_transmitter", cmdBindTransmitter, cmdBindTransmitterR, b.Bytes()); err != nil {
		return nil, err
	}
	dc, parts, udhi := Encode(s.Text, byte(smppRef.Add(1)))
	var out []Part
	for _, sm := range parts {
		b.Reset()
		w.s("") // service_type
		w.u8(sTon)
		w.u8(sNpi)
		w.s(src)
		w.u8(dTon)
		w.u8(dNpi)
		w.s(dst)
		esm := byte(0)
		if udhi {
			esm = 0x40
		}
		w.u8(esm)
		w.u8(0)  // protocol_id
		w.u8(0)  // priority_flag
		w.s("")  // schedule_delivery_time
		w.s("")  // validity_period
		w.u8(0)  // registered_delivery: the SMS page follows the message itself
		w.u8(0)  // replace_if_present_flag
		w.u8(dc) // data_coding
		w.u8(0)  // sm_default_msg_id
		w.u8(byte(len(sm)))
		b.Write(sm)
		resp, err := c.call("submit_sm", cmdSubmitSM, cmdSubmitSMResp, b.Bytes())
		if err != nil {
			return out, err
		}
		id, _, _ := bytes.Cut(resp.body, []byte{0})
		out = append(out, Part{MessageID: string(id)})
	}
	_, _ = c.call("unbind", cmdUnbind, cmdUnbindResp, nil)
	return out, nil
}

type smppConn struct {
	rw  *bufio.ReadWriter
	seq uint32
}

func (c *smppConn) write(p pdu) error {
	hdr := make([]byte, 16)
	binary.BigEndian.PutUint32(hdr[0:], uint32(16+len(p.body)))
	binary.BigEndian.PutUint32(hdr[4:], p.cmd)
	binary.BigEndian.PutUint32(hdr[8:], p.status)
	binary.BigEndian.PutUint32(hdr[12:], p.seq)
	if _, err := c.rw.Write(append(hdr, p.body...)); err != nil {
		return err
	}
	return c.rw.Flush()
}

func (c *smppConn) read() (pdu, error) {
	hdr := make([]byte, 16)
	if _, err := io.ReadFull(c.rw, hdr); err != nil {
		return pdu{}, err
	}
	n := binary.BigEndian.Uint32(hdr[0:])
	if n < 16 || n > 64*1024 {
		return pdu{}, fmt.Errorf("SMPP PDU length %d is invalid", n)
	}
	p := pdu{cmd: binary.BigEndian.Uint32(hdr[4:]), status: binary.BigEndian.Uint32(hdr[8:]), seq: binary.BigEndian.Uint32(hdr[12:])}
	p.body = make([]byte, n-16)
	if _, err := io.ReadFull(c.rw, p.body); err != nil {
		return pdu{}, err
	}
	return p, nil
}

// call sends a request and waits for its response, answering the SMSC's
// enquire_link meanwhile.
func (c *smppConn) call(name string, cmd, respCmd uint32, body []byte) (pdu, error) {
	c.seq++
	seq := c.seq
	if err := c.write(pdu{cmd: cmd, seq: seq, body: body}); err != nil {
		return pdu{}, fmt.Errorf("%s: %w", name, err)
	}
	for {
		p, err := c.read()
		if err != nil {
			return pdu{}, fmt.Errorf("%s: %w", name, err)
		}
		switch {
		case p.cmd == cmdEnquireLink:
			if err := c.write(pdu{cmd: cmdEnquireLinkResp, seq: p.seq}); err != nil {
				return pdu{}, err
			}
			continue
		case p.seq != seq:
			continue
		case p.cmd == cmdGenericNack || (p.cmd == respCmd && p.status != 0):
			return p, &SMPPError{Command: name, Status: p.status}
		case p.cmd == respCmd:
			return p, nil
		}
		return p, fmt.Errorf("%s: unexpected SMPP command %#x", name, p.cmd)
	}
}
