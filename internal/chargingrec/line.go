// Package chargingrec is EasyIMS's record of charged calls and SMS
// (ADR-0031, amendment "Charging records"): the spool line the producers
// write, and the store, collector and query service easyims-api runs.
//
// Three producers each append one JSON line per finished charging session
// or event to a spool file of their own, which easyims-agent hands to
// easyims-api (Spools):
//
//   - the S-CSCF (EasyIMS's ims_charging build, patch 0040, and its
//     script): every call leg it charged or tried to charge, in both
//     charging modes; it is the node that applies the failure policy;
//   - the SMSC (EasyIMS's build, patch 0017): every MO SMS it charged or
//     tried to charge (IEC);
//   - easyims-chfgw (CHF mode): every Ro session and event it carried to
//     the CHF, with what only it knows (the CHF and its resource).
//
// The collector merges lines that describe the same Ro session (the
// S-CSCF's or the SMSC's and the gateway's) into one record.
package chargingrec

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Version is the spool line format.
const Version = 1

// Sources: who wrote a line.
const (
	SourceSCSCF = "scscf"
	SourceSMSC  = "smsc"
	SourceCHFGW = "chfgw"
)

// Kinds of record.
const (
	KindCall = "call"
	KindSMS  = "sms"
)

// Results: how the charging of a call or SMS ended.
const (
	// ResultCharged: the charging system granted, and the session or
	// event was charged to its end.
	ResultCharged = "charged"
	// ResultUnanswered: credit was reserved, but the call was never
	// answered (nothing used).
	ResultUnanswered = "unanswered"
	// ResultOutOfCredit: the credit ran out during the call (an update
	// refused, or a final grant used up); the call was ended or warned.
	ResultOutOfCredit = "out_of_credit"
	// ResultRefused: the charging system refused at setup (4xxx, 5xxx, or
	// a grant of nothing): the call or SMS did not go through.
	ResultRefused = "refused"
	// ResultUncharged: the charging system could not be reached at setup
	// (or could not be asked); the setup failure policy let it through
	// uncharged.
	ResultUncharged = "uncharged"
	// ResultRejected: as ResultUncharged, but the policy refused it.
	ResultRejected = "rejected"
	// ResultNotApplicable: the charging system answered 4011 (credit
	// control not applicable): it went through uncharged.
	ResultNotApplicable = "not_applicable"
	// ResultLostMidCall: a CCR-Update got no usable answer; the mid-call
	// failure policy decided the rest of the call.
	ResultLostMidCall = "lost_midcall"
	// ResultUnreachable: the gateway's view of a setup no CHF answered
	// (3002/3004); the S-CSCF's line says what its policy did.
	ResultUnreachable = "unreachable"
	// ResultExpired: easyims-chfgw dropped a session that had no request
	// for too long, and released it on the CHF.
	ResultExpired = "expired"
	// ResultReleased: easyims-chfgw found a session past its idle limit
	// when it started again, and released it on the CHF.
	ResultReleased = "released"
)

// Policies: the failure policy applied, if any.
const (
	PolicySetupContinue    = "setup_continue"
	PolicySetupReject      = "setup_reject"
	PolicyMidCallContinue  = "midcall_continue"
	PolicyMidCallTerminate = "midcall_terminate"
)

// NoAnswer is the result code of a request that got no answer (timed out,
// or could not be sent).
const NoAnswer = -1

// MaxLineBytes bounds one spool line.
const MaxLineBytes = 16 << 10

// Line is one spool line: one finished charging session (a call leg) or
// event (an SMS), as one producer saw it. Times are Unix milliseconds;
// zero means unknown or did not happen. Result codes are Diameter
// Result-Codes; 0: no such request; -1: no answer.
type Line struct {
	V    int    `json:"v"`
	Src  string `json:"src"`
	Kind string `json:"kind"`
	// Session is the Ro Session-Id; empty when no CCR was sent.
	Session string `json:"session,omitempty"`
	// CallID is the SIP Call-ID of the call, or the SMSC's message id.
	CallID string `json:"call_id,omitempty"`
	// Dir is orig, term or fwd (calls), mo (SMS).
	Dir string `json:"dir,omitempty"`
	// Sub is the charged identity as sent (tel:+…, imsi:…, a SIP URI).
	Sub string `json:"sub,omitempty"`
	// Other is the other party: the called party of orig and fwd legs,
	// the caller of term legs, the recipient of an SMS.
	Other string `json:"other,omitempty"`
	Setup int64  `json:"setup,omitempty"`
	// Answer is when the call was answered (calls only).
	Answer int64 `json:"answer,omitempty"`
	End    int64 `json:"end,omitempty"`
	// Units: seconds for calls, messages for SMS.
	Requested int64 `json:"requested,omitempty"`
	Granted   int64 `json:"granted,omitempty"`
	Used      int64 `json:"used,omitempty"`
	// Peer is the Diameter peer that answered (the OCS's Origin-Host, or
	// easyims-chfgw's in CHF mode).
	Peer string `json:"peer,omitempty"`
	// CHF is the CHF's apiRoot and Resource the charging data resource
	// (easyims-chfgw only).
	CHF      string `json:"chf,omitempty"`
	Resource string `json:"resource,omitempty"`
	// RCInitial is the CCR-Initial's (or the event's) result, RCUpdate the
	// last CCR-Update's, RCFinal the CCR-Termination's.
	RCInitial int `json:"rc_i,omitempty"`
	RCUpdate  int `json:"rc_u,omitempty"`
	RCFinal   int `json:"rc_t,omitempty"`
	// CCRs counts the credit-control requests of the session.
	CCRs   int    `json:"ccrs,omitempty"`
	Result string `json:"result"`
	Policy string `json:"policy,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Validate checks what the collector relies on.
func (l Line) Validate() error {
	switch {
	case l.V != Version:
		return fmt.Errorf("version %d (want %d)", l.V, Version)
	case l.Src != SourceSCSCF && l.Src != SourceSMSC && l.Src != SourceCHFGW:
		return fmt.Errorf("unknown source %q", l.Src)
	case l.Kind != KindCall && l.Kind != KindSMS:
		return fmt.Errorf("unknown kind %q", l.Kind)
	case l.Result == "":
		return errors.New("no result")
	case l.Session == "" && l.CallID == "":
		return errors.New("neither a session nor a Call-ID")
	case l.Setup <= 0 && l.End <= 0:
		return errors.New("no time")
	}
	return nil
}

// Millis is t as Unix milliseconds, 0 for the zero time.
func Millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// Spool appends lines to a producer's spool file. Each line is one write
// to a file opened for appending, so lines from concurrent writers (in
// this process or another) never interleave, and a spool renamed away by
// easyims-agent is never written to again once the open file is closed.
type Spool struct {
	Path string
	// Max bounds the spool (default MaxSpoolBytes): while easyims-agent
	// does not drain it, records beyond it are dropped (ErrSpoolFull)
	// rather than fill the disk.
	Max int64
	mu  sync.Mutex
}

// MaxSpoolBytes is the default bound of a spool: some 100 000 records.
const MaxSpoolBytes = 64 << 20

// ErrSpoolFull is a record dropped because the spool is full.
var ErrSpoolFull = errors.New("charging-record spool full (not drained)")

// Append writes one line.
func (s *Spool) Append(l Line) error {
	l.V = Version
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if len(b) >= MaxLineBytes {
		return fmt.Errorf("charging record of %d bytes is too long", len(b))
	}
	b = append(b, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.Path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return err
	}
	max := s.Max
	if max <= 0 {
		max = MaxSpoolBytes
	}
	if fi, serr := f.Stat(); serr == nil && fi.Size()+int64(len(b)) > max {
		_ = f.Close()
		return ErrSpoolFull
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
