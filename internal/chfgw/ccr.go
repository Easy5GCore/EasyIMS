package chfgw

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// creditRequest is what the gateway reads from a CCR (RFC 4006 §3.1,
// TS 32.299 §6.4.2), as ims_charging (ccr.c, ims_ro.c) and an SMS node
// send it.
type creditRequest struct {
	SessionID        string
	OriginHost       string
	OriginRealm      string
	RequestType      uint32
	RequestNumber    uint32
	ServiceContextID string
	RequestedAction  *uint32
	TerminationCause *uint32
	Retransmitted    bool
	Subscriptions    []subscription
	MSCC             []mscc
	IMS              *imsInfo
	SMS              *smsInfo
}

type subscription struct {
	Type uint32
	Data string
}

// mscc is one Multiple-Services-Credit-Control (or the single-service
// RSU/USU at the top level).
type mscc struct {
	RatingGroup       *uint32
	ServiceIdentifier *uint32
	RSU               *units // nil: no Requested-Service-Unit
	USU               []units
	ReportingReason   *uint32
}

type units struct {
	Time    *uint32
	Total   *uint64
	Input   *uint64
	Output  *uint64
	Service *uint64
}

func (u units) empty() bool {
	return u.Time == nil && u.Total == nil && u.Input == nil && u.Output == nil && u.Service == nil
}

type imsInfo struct {
	SIPMethod         string
	EventHeader       string
	Expires           *uint32
	RoleOfNode        *uint32
	NodeFunctionality *uint32
	UserSessionID     string
	Calling           []string
	Called            string
	Requested         []string
	CalledAsserted    []string
	RequestTime       time.Time
	IOIs              []InterOperatorIdentifier
	ICID              string
	AccessNetwork     []string
	CauseCode         *int32
	AppServers        []string
	AppProvided       []string
	TrunkIn, TrunkOut string
	ServiceID         string
}

type smsInfo struct {
	SMSNode            *uint32
	SMSCAddress        string
	DataCodingScheme   *int32
	MessageType        *uint32
	ReplyPath          *uint32
	Status             []byte
	UserDataHeader     []byte
	NumberOfMessages   *uint32
	SequenceNumber     *uint32
	DischargeTime      time.Time
	OriginatorIface    *SMInterface
	OriginatorReceived *SMAddressInfo
	OriginatorSCCP     string
	Recipients         []smsRecipient
}

type smsRecipient struct {
	Interface *SMInterface
	Addresses []SMAddressInfo
	Addressee []string
	Received  *SMAddressInfo
	SCCP      string
	PID       []byte
}

// ccrError is a CCR the gateway cannot use: the answer's result code and
// the offending AVP (for Failed-AVP).
type ccrError struct {
	Code   uint32
	AVP    dia.AVP
	Reason string
}

func (e *ccrError) Error() string { return e.Reason }

func u32(a dia.AVP) *uint32 {
	v, err := a.Unsigned32()
	if err != nil {
		return nil
	}
	return &v
}

func i32(a dia.AVP) *int32 {
	v, err := a.Integer32()
	if err != nil {
		return nil
	}
	return &v
}

func u64(a dia.AVP) *uint64 {
	v, err := a.Unsigned64()
	if err != nil {
		return nil
	}
	return &v
}

func grouped(a dia.AVP) []dia.AVP {
	kids, _ := a.Grouped()
	return kids
}

// parseCCR reads a CCR; a *ccrError says how to refuse it.
func parseCCR(m *dia.Message) (*creditRequest, error) {
	cr := &creditRequest{Retransmitted: m.Flags&dia.FlagRetransmitted != 0}
	var haveType, haveNumber bool
	var topRSU *units
	var topUSU []units
	var topSI *uint32
	for _, a := range m.AVPs {
		if a.VendorID != 0 {
			if a.Is(dia.CodeServiceInformation, dia.Vendor3GPP) {
				parseServiceInformation(cr, grouped(a))
			}
			continue
		}
		switch a.Code {
		case dia.CodeSessionID:
			cr.SessionID = a.String()
		case dia.CodeOriginHost:
			cr.OriginHost = a.String()
		case dia.CodeOriginRealm:
			cr.OriginRealm = a.String()
		case dia.CodeCCRequestType:
			v := u32(a)
			if v == nil || *v < dia.CCInitial || *v > dia.CCEvent {
				return cr, &ccrError{dia.ResultInvalidAVPValue, a, "CC-Request-Type out of range"}
			}
			cr.RequestType, haveType = *v, true
		case dia.CodeCCRequestNumber:
			v := u32(a)
			if v == nil {
				return cr, &ccrError{dia.ResultInvalidAVPLength, a, "CC-Request-Number is not Unsigned32"}
			}
			cr.RequestNumber, haveNumber = *v, true
		case dia.CodeServiceContextID:
			cr.ServiceContextID = a.String()
		case dia.CodeRequestedAction:
			cr.RequestedAction = u32(a)
		case dia.CodeTerminationCause:
			cr.TerminationCause = u32(a)
		case dia.CodeSubscriptionID:
			if s, ok := parseSubscription(grouped(a)); ok {
				cr.Subscriptions = append(cr.Subscriptions, s)
			}
		case dia.CodeMultipleServicesCreditCtrl:
			cr.MSCC = append(cr.MSCC, parseMSCC(grouped(a)))
		case dia.CodeRequestedServiceUnit:
			u := parseUnits(grouped(a))
			topRSU = &u
		case dia.CodeUsedServiceUnit:
			topUSU = append(topUSU, parseUnits(grouped(a)))
		case dia.CodeServiceIdentifier:
			topSI = u32(a)
		}
	}
	switch {
	case cr.SessionID == "":
		return cr, &ccrError{dia.ResultMissingAVP, dia.UTF8String(dia.CodeSessionID, ""), "no Session-Id"}
	case !haveType:
		return cr, &ccrError{dia.ResultMissingAVP, dia.Unsigned32(dia.CodeCCRequestType, 0), "no CC-Request-Type"}
	case !haveNumber:
		return cr, &ccrError{dia.ResultMissingAVP, dia.Unsigned32(dia.CodeCCRequestNumber, 0), "no CC-Request-Number"}
	case cr.ServiceContextID == "":
		return cr, &ccrError{dia.ResultMissingAVP, dia.UTF8String(dia.CodeServiceContextID, ""), "no Service-Context-Id"}
	}
	// A single-service request (no MSCC) carries its units at the top level.
	if len(cr.MSCC) == 0 && (topRSU != nil || len(topUSU) > 0) {
		cr.MSCC = []mscc{{ServiceIdentifier: topSI, RSU: topRSU, USU: topUSU}}
	}
	return cr, nil
}

func parseSubscription(kids []dia.AVP) (subscription, bool) {
	t, okT := dia.Find(kids, dia.CodeSubscriptionIDType, 0)
	d, okD := dia.Find(kids, dia.CodeSubscriptionIDData, 0)
	if !okT || !okD {
		return subscription{}, false
	}
	v := u32(t)
	if v == nil {
		return subscription{}, false
	}
	return subscription{Type: *v, Data: d.String()}, true
}

func parseUnits(kids []dia.AVP) units {
	var u units
	for _, a := range kids {
		if a.VendorID != 0 {
			continue
		}
		switch a.Code {
		case dia.CodeCCTime:
			u.Time = u32(a)
		case dia.CodeCCTotalOctets:
			u.Total = u64(a)
		case dia.CodeCCInputOctets:
			u.Input = u64(a)
		case dia.CodeCCOutputOctets:
			u.Output = u64(a)
		case dia.CodeCCServiceSpecificUnits:
			u.Service = u64(a)
		}
	}
	return u
}

func parseMSCC(kids []dia.AVP) mscc {
	var m mscc
	for _, a := range kids {
		switch {
		case a.Is(dia.CodeRatingGroup, 0):
			m.RatingGroup = u32(a)
		case a.Is(dia.CodeServiceIdentifier, 0) && m.ServiceIdentifier == nil:
			m.ServiceIdentifier = u32(a)
		case a.Is(dia.CodeRequestedServiceUnit, 0):
			u := parseUnits(grouped(a))
			m.RSU = &u
		case a.Is(dia.CodeUsedServiceUnit, 0):
			usu := grouped(a)
			m.USU = append(m.USU, parseUnits(usu))
			if r, ok := dia.Find(usu, dia.CodeReportingReason, dia.Vendor3GPP); ok {
				m.ReportingReason = u32(r)
			}
		case a.Is(dia.CodeReportingReason, dia.Vendor3GPP):
			m.ReportingReason = u32(a)
		}
	}
	return m
}

func parseServiceInformation(cr *creditRequest, kids []dia.AVP) {
	for _, a := range kids {
		switch {
		case a.Is(dia.CodeSubscriptionID, 0):
			// TS 32.299 puts Subscription-Id inside Service-Information too;
			// ims_charging sends it in both places.
			if s, ok := parseSubscription(grouped(a)); ok && !hasSubscription(cr.Subscriptions, s) {
				cr.Subscriptions = append(cr.Subscriptions, s)
			}
		case a.Is(dia.CodeIMSInformation, dia.Vendor3GPP):
			cr.IMS = parseIMS(grouped(a))
		case a.Is(dia.CodeSMSInformation, dia.Vendor3GPP):
			cr.SMS = parseSMS(grouped(a))
		}
	}
}

func hasSubscription(list []subscription, s subscription) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func parseIMS(kids []dia.AVP) *imsInfo {
	in := &imsInfo{}
	for _, a := range kids {
		if a.VendorID != dia.Vendor3GPP {
			continue
		}
		switch a.Code {
		case dia.CodeEventType:
			for _, e := range grouped(a) {
				switch {
				case e.Is(dia.CodeSIPMethod, dia.Vendor3GPP):
					in.SIPMethod = e.String()
				case e.Is(dia.CodeEvent, dia.Vendor3GPP):
					in.EventHeader = e.String()
				case e.Is(dia.CodeExpires, dia.Vendor3GPP):
					in.Expires = u32(e)
				}
			}
		case dia.CodeRoleOfNode:
			in.RoleOfNode = u32(a)
		case dia.CodeNodeFunctionality:
			in.NodeFunctionality = u32(a)
		case dia.CodeUserSessionID:
			in.UserSessionID = a.String()
		case dia.CodeCallingPartyAddress:
			in.Calling = append(in.Calling, a.String())
		case dia.CodeCalledPartyAddress:
			in.Called = a.String()
		case dia.CodeRequestedPartyAddress:
			in.Requested = append(in.Requested, a.String())
		case dia.CodeCalledAssertedIdentity:
			in.CalledAsserted = append(in.CalledAsserted, a.String())
		case dia.CodeTimeStamps:
			for _, t := range grouped(a) {
				if t.Is(dia.CodeSIPRequestTimestamp, dia.Vendor3GPP) {
					if v, err := t.Time(); err == nil {
						in.RequestTime = v
					}
				}
			}
		case dia.CodeInterOperatorIdentifier:
			var ioi InterOperatorIdentifier
			for _, x := range grouped(a) {
				switch {
				case x.Is(dia.CodeOriginatingIOI, dia.Vendor3GPP):
					ioi.OriginatingIOI = x.String()
				case x.Is(dia.CodeTerminatingIOI, dia.Vendor3GPP):
					ioi.TerminatingIOI = x.String()
				}
			}
			in.IOIs = append(in.IOIs, ioi)
		case dia.CodeIMSChargingIdentifier:
			in.ICID = a.String()
		case dia.CodeAccessNetworkInformation:
			in.AccessNetwork = append(in.AccessNetwork, a.String())
		case dia.CodeCauseCode:
			in.CauseCode = i32(a)
		case dia.CodeServiceID:
			in.ServiceID = a.String()
		case dia.CodeApplicationServerInformation:
			for _, x := range grouped(a) {
				switch {
				case x.Is(dia.CodeApplicationServer, dia.Vendor3GPP):
					in.AppServers = append(in.AppServers, x.String())
				case x.Is(dia.CodeApplicationProvidedCalledParty, dia.Vendor3GPP):
					in.AppProvided = append(in.AppProvided, x.String())
				}
			}
		case dia.CodeTrunkGroupID:
			for _, x := range grouped(a) {
				switch {
				case x.Is(dia.CodeIncomingTrunkGroupID, dia.Vendor3GPP):
					in.TrunkIn = x.String()
				case x.Is(dia.CodeOutgoingTrunkGroupID, dia.Vendor3GPP):
					in.TrunkOut = x.String()
				}
			}
		}
	}
	return in
}

func parseSMS(kids []dia.AVP) *smsInfo {
	s := &smsInfo{}
	for _, a := range kids {
		if a.VendorID != dia.Vendor3GPP {
			continue
		}
		switch a.Code {
		case dia.CodeSMSNode:
			s.SMSNode = u32(a)
		case dia.CodeSMSCAddress:
			s.SMSCAddress = a.AddressString()
		case dia.CodeDataCodingScheme:
			s.DataCodingScheme = i32(a)
		case dia.CodeSMMessageType:
			s.MessageType = u32(a)
		case dia.CodeReplyPathRequested:
			s.ReplyPath = u32(a)
		case dia.CodeSMStatus:
			s.Status = a.Data
		case dia.CodeSMUserDataHeader:
			s.UserDataHeader = a.Data
		case dia.CodeNumberOfMessagesSent:
			s.NumberOfMessages = u32(a)
		case dia.CodeSMSequenceNumber:
			s.SequenceNumber = u32(a)
		case dia.CodeSMDischargeTime:
			if v, err := a.Time(); err == nil {
				s.DischargeTime = v
			}
		case dia.CodeOriginatorInterface:
			s.OriginatorIface = parseInterface(grouped(a))
		case dia.CodeOriginatorReceivedAddress:
			addr := parseSMAddress(grouped(a))
			s.OriginatorReceived = &addr
		case dia.CodeOriginatorSCCPAddress:
			s.OriginatorSCCP = a.AddressString()
		case dia.CodeRecipientInfo:
			s.Recipients = append(s.Recipients, parseRecipient(grouped(a)))
		}
	}
	return s
}

func parseRecipient(kids []dia.AVP) smsRecipient {
	var r smsRecipient
	for _, a := range kids {
		if a.VendorID != dia.Vendor3GPP {
			continue
		}
		switch a.Code {
		case dia.CodeDestinationInterface:
			r.Interface = parseInterface(grouped(a))
		case dia.CodeRecipientAddress:
			g := grouped(a)
			r.Addresses = append(r.Addresses, parseSMAddress(g))
			who := ""
			if t, ok := dia.Find(g, dia.CodeAddresseeType, dia.Vendor3GPP); ok {
				if v := u32(t); v != nil && *v <= 2 {
					who = [...]string{"TO", "CC", "BCC"}[*v]
				}
			}
			r.Addressee = append(r.Addressee, who)
		case dia.CodeRecipientReceivedAddress:
			addr := parseSMAddress(grouped(a))
			r.Received = &addr
		case dia.CodeRecipientSCCPAddress:
			r.SCCP = a.AddressString()
		case dia.CodeSMProtocolID:
			r.PID = a.Data
		}
	}
	return r
}

// smAddressTypes maps Address-Type (TS 32.299 §7.2.9) to SMAddressType
// (TS 32.291 §6.1.6.3.23).
var smAddressTypes = []string{"EMAIL_ADDRESS", "MSISDN", "IPV4_ADDRESS", "IPV6_ADDRESS",
	"NUMERIC_SHORTCODE", "ALPHANUMERIC_SHORTCODE", "OTHER", "IMSI"}

func parseSMAddress(kids []dia.AVP) SMAddressInfo {
	var s SMAddressInfo
	for _, a := range kids {
		switch {
		case a.Is(dia.CodeAddressType, dia.Vendor3GPP):
			if v := u32(a); v != nil && int(*v) < len(smAddressTypes) {
				s.SMAddressType = smAddressTypes[*v]
			}
		case a.Is(dia.CodeAddressData, dia.Vendor3GPP):
			s.SMAddressData = a.String()
		case a.Is(dia.CodeAddressDomain, dia.Vendor3GPP):
			var d SMAddressDomain
			for _, x := range grouped(a) {
				switch {
				case x.Is(dia.CodeDomainName, dia.Vendor3GPP):
					d.DomainName = x.String()
				case x.Is(dia.Code3GPPIMSIMCCMNC, dia.Vendor3GPP):
					d.IMSIMCCMNC3GPP = x.String()
				}
			}
			if d != (SMAddressDomain{}) {
				s.SMAddressDomain = &d
			}
		}
	}
	return s
}

// interfaceTypes maps Interface-Type (TS 32.299 §7.2.74) to InterfaceType
// (TS 32.291 §6.1.6.3.21).
var interfaceTypes = []string{"UNKNOWN", "MOBILE_ORIGINATING", "MOBILE_TERMINATING",
	"APPLICATION_ORIGINATING", "APPLICATION_TERMINATION"}

func parseInterface(kids []dia.AVP) *SMInterface {
	var s SMInterface
	for _, a := range kids {
		switch {
		case a.Is(dia.CodeInterfaceID, dia.Vendor3GPP):
			s.InterfaceID = a.String()
		case a.Is(dia.CodeInterfaceText, dia.Vendor3GPP):
			s.InterfaceText = a.String()
		case a.Is(dia.CodeInterfacePort, dia.Vendor3GPP):
			s.InterfacePort = a.String()
		case a.Is(dia.CodeInterfaceType, dia.Vendor3GPP):
			if v := u32(a); v != nil && int(*v) < len(interfaceTypes) {
				s.InterfaceType = interfaceTypes[*v]
			}
		}
	}
	if s == (SMInterface{}) {
		return nil
	}
	return &s
}

// hexOf renders octets in the hex form TS 32.291 uses for SM-Status and
// SM-User-Data-Header.
func hexOf(b []byte) string { return strings.ToUpper(hex.EncodeToString(b)) }

// requestTypeName is the CC-Request-Type as a word for logs and metrics.
func requestTypeName(t uint32) string {
	switch t {
	case dia.CCInitial:
		return "initial"
	case dia.CCUpdate:
		return "update"
	case dia.CCTermination:
		return "termination"
	case dia.CCEvent:
		return "event"
	}
	return fmt.Sprint(t)
}
