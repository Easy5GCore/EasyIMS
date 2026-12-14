package testphone

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SMS over IMS (3GPP TS 24.341, 24.011, 23.040): a MESSAGE carries an RP-DATA
// with an SMS-SUBMIT to the SMSC; the SMSC returns a submit report and
// delivers the text to the other line as an RP-DATA with an SMS-DELIVER, which
// that line acknowledges with a delivery report.

func bcd(digits string) []byte {
	if len(digits)%2 == 1 {
		digits += "F"
	}
	out := make([]byte, len(digits)/2)
	for i := range out {
		lo, hi := digits[i*2]-'0', digits[i*2+1]-'0'
		if digits[i*2+1] == 'F' {
			hi = 0xf
		}
		out[i] = hi<<4 | lo
	}
	return out
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// gsm7 packs text of the characters whose GSM 03.38 code equals ASCII
// (letters, digits, space and a few marks) into septets.
func gsm7(text string) (udl int, packed []byte, err error) {
	for _, r := range text {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" .,:-", r)) {
			return 0, nil, fmt.Errorf("character %q is not in the test text set", r)
		}
	}
	n := len(text)
	packed = make([]byte, (n*7+7)/8)
	for i := 0; i < n; i++ {
		for k := 0; k < 7; k++ {
			if text[i]>>uint(k)&1 == 1 {
				bit := i*7 + k
				packed[bit/8] |= 1 << uint(bit%8)
			}
		}
	}
	return n, packed, nil
}

// smsSubmit builds an SMS-SUBMIT TPDU (TS 23.040 9.2.2.2) to the number.
func smsSubmit(mr byte, dest, text string) ([]byte, error) {
	udl, ud, err := gsm7(text)
	if err != nil {
		return nil, err
	}
	d := digitsOnly(dest)
	out := []byte{0x01, mr, byte(len(d)), 0x91}
	out = append(out, bcd(d)...)
	out = append(out, 0x00, 0x00, byte(udl))
	return append(out, ud...), nil
}

// rpData builds an RP-DATA, mobile to network (TS 24.011 7.3.1.2): no
// originator address, the SMSC as destination.
func rpData(mr byte, smsc string, tpdu []byte) []byte {
	d := bcd(digitsOnly(smsc))
	out := []byte{0x00, mr, 0x00, byte(len(d) + 1), 0x91}
	out = append(out, d...)
	out = append(out, byte(len(tpdu)))
	return append(out, tpdu...)
}

// smsStep sends an SMS from A to B and waits until B has it, returning A's
// Call-ID for the trace.
func smsStep(ctx context.Context, a, b *UA, smscNumber string, timeout time.Duration) (string, error) {
	if digitsOnly(smscNumber) == "" {
		return "", errors.New("no SMSC number is set in the SMS settings")
	}
	text := "EasyIMS test " + token(3)
	tpdu, err := smsSubmit(0x11, b.MSISDN, text)
	if err != nil {
		return "", err
	}
	body := rpData(0x11, smscNumber, tpdu)
	callID := token(8) + "@" + a.ip

	// B: the delivery.
	type got struct{ err error }
	bCh := make(chan got, 1)
	go func() {
		deadline := time.After(timeout)
		for {
			select {
			case m := <-b.inbox:
				if m.Method != "MESSAGE" {
					continue
				}
				b.reply(m, 200, "OK", token(3), nil)
				mr := byte(0)
				if len(m.Body) >= 2 {
					mr = m.Body[1]
				}
				// The delivery report (RP-ACK with an SMS-DELIVER-REPORT).
				sc := URIOf(m.Get("From"))
				rep := b.request("MESSAGE", sc)
				for _, r := range b.serviceRoute {
					rep.Add("Route", r)
				}
				rep.Add("From", fmt.Sprintf("<%s>;tag=%s", b.pubURI(), token(3)))
				rep.Add("To", "<"+sc+">")
				rep.Add("Call-ID", token(8)+"@"+b.ip)
				rep.Add("CSeq", "1 MESSAGE")
				rep.Add("In-Reply-To", m.Get("Call-ID"))
				rep.Add("P-Preferred-Identity", "<"+b.pubURI()+">")
				rep.Add("P-Access-Network-Info", PANI)
				rep.Add("Content-Type", "application/vnd.3gpp.sms")
				rep.Body = []byte{0x02, mr, 0x41, 0x02, 0x00, 0x00}
				_, _ = b.transact(ctx, rep, 5*time.Second, nil)
				bCh <- got{}
				return
			case <-deadline:
				bCh <- got{errors.New("the SMS never arrived at line B: the SMSC did not deliver it")}
				return
			case <-ctx.Done():
				bCh <- got{ctx.Err()}
				return
			}
		}
	}()
	// A: the submit report is answered whenever it comes.
	go func() {
		deadline := time.After(timeout)
		for {
			select {
			case m := <-a.inbox:
				if m.Method == "MESSAGE" {
					a.reply(m, 200, "OK", token(3), nil)
					return
				}
			case <-deadline:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	m := a.request("MESSAGE", "tel:+"+digitsOnly(smscNumber))
	for _, r := range a.serviceRoute {
		m.Add("Route", r)
	}
	m.Add("From", fmt.Sprintf("<%s>;tag=%s", a.pubURI(), token(3)))
	m.Add("To", "<tel:+"+digitsOnly(smscNumber)+">")
	m.Add("Call-ID", callID)
	m.Add("CSeq", "1 MESSAGE")
	m.Add("P-Preferred-Identity", "<"+a.pubURI()+">")
	m.Add("P-Access-Network-Info", PANI)
	m.Add("Request-Disposition", "no-fork")
	m.Add("Accept-Contact", "*;+g.3gpp.smsip")
	m.Add("Content-Type", "application/vnd.3gpp.sms")
	m.Body = body
	resp, err := a.transact(ctx, m, timeout, nil)
	if err != nil {
		return callID, fmt.Errorf("MESSAGE to the SMSC: %w", err)
	}
	if resp.Status != 202 && resp.Status != 200 {
		return callID, fmt.Errorf("the SMS was refused: %d %s", resp.Status, resp.Reason)
	}
	g := <-bCh
	return callID, g.err
}
