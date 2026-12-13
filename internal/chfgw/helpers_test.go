package chfgw

import (
	"io"
	"log/slog"
	"testing"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// Test helpers: CCRs shaped like the ones Kamailio 6.0 ims_charging
// (ccr.c, ims_ro.c) and an SMSC send, and a CCA reader that sees what
// ims_charging's Ro_parse_CCA_avps sees.

const (
	testSCSCF   = "scscf.ims.mnc001.mcc001.3gppnetwork.org"
	testRealm   = "ims.mnc001.mcc001.3gppnetwork.org"
	testSMSC    = "smsc.ims.mnc001.mcc001.3gppnetwork.org"
	testContext = "ext.01.001.8.32260@3gpp.org"
	smsContext  = "32274@3gpp.org"
	testMSISDN  = "15551234567"
)

func u32p(v uint32) *uint32 { return &v }
func u64p(v uint64) *uint64 { return &v }

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ccrSpec describes a CCR to build.
type ccrSpec struct {
	session   string
	typ, num  uint32
	subType   uint32
	subData   string
	rsuTime   *uint32 // Requested-Service-Unit CC-Time
	usuTime   *uint32 // Used-Service-Unit CC-Time
	rg        *uint32 // Rating-Group (ims_charging omits it when -1)
	si        *uint32 // Service-Identifier
	reason    *uint32 // Reporting-Reason in the USU
	termCause *uint32
	noIMS     bool
	extra     []dia.AVP
}

// imsCCR builds a CCR as ims_charging sends it.
func imsCCR(s ccrSpec) *dia.Message {
	if s.subData == "" {
		s.subType, s.subData = dia.SubscriptionE164, testMSISDN
	}
	sub := dia.Group(dia.CodeSubscriptionID,
		dia.Enumerated(dia.CodeSubscriptionIDType, int32(s.subType)),
		dia.UTF8String(dia.CodeSubscriptionIDData, s.subData))
	m := dia.NewRequest(dia.CmdCreditControl, dia.AppCreditControl, true,
		dia.UTF8String(dia.CodeSessionID, s.session),
		dia.UTF8String(dia.CodeOriginHost, testSCSCF),
		dia.UTF8String(dia.CodeOriginRealm, testRealm),
		dia.UTF8String(dia.CodeDestinationRealm, testRealm),
		dia.Group(dia.CodeVendorSpecificApplicationID,
			dia.Unsigned32(dia.CodeVendorID, dia.Vendor3GPP),
			dia.Unsigned32(dia.CodeAuthApplicationID, dia.AppCreditControl)),
		dia.UTF8String(dia.CodeServiceContextID, testContext),
		dia.Enumerated(dia.CodeCCRequestType, int32(s.typ)),
		dia.Unsigned32(dia.CodeCCRequestNumber, s.num),
		dia.Time(dia.CodeEventTimestamp, time.Now()),
		sub,
		dia.Enumerated(dia.CodeMultipleServicesIndicator, 1),
	)
	var msccKids []dia.AVP
	if s.rsuTime != nil {
		msccKids = append(msccKids, dia.Group(dia.CodeRequestedServiceUnit, dia.Unsigned32(dia.CodeCCTime, *s.rsuTime)))
	}
	if s.si != nil {
		msccKids = append(msccKids, dia.Unsigned32(dia.CodeServiceIdentifier, *s.si))
	}
	if s.rg != nil {
		msccKids = append(msccKids, dia.Unsigned32(dia.CodeRatingGroup, *s.rg))
	}
	if s.usuTime != nil {
		usu := []dia.AVP{dia.Unsigned32(dia.CodeCCTime, *s.usuTime)}
		if s.reason != nil {
			usu = append(usu, dia.Enumerated(dia.CodeReportingReason, int32(*s.reason)).V(dia.Vendor3GPP))
		}
		msccKids = append(msccKids, dia.Group(dia.CodeUsedServiceUnit, usu...))
	}
	if len(msccKids) > 0 {
		m.AVPs = append(m.AVPs, dia.Group(dia.CodeMultipleServicesCreditCtrl, msccKids...))
	}
	if s.termCause != nil {
		m.AVPs = append(m.AVPs, dia.Enumerated(dia.CodeTerminationCause, int32(*s.termCause)))
	}
	if !s.noIMS {
		ims := dia.Group(dia.CodeIMSInformation,
			dia.Group(dia.CodeEventType, dia.UTF8String(dia.CodeSIPMethod, "INVITE").V(dia.Vendor3GPP)).V(dia.Vendor3GPP),
			dia.Enumerated(dia.CodeRoleOfNode, 0).V(dia.Vendor3GPP),
			dia.Enumerated(dia.CodeNodeFunctionality, 0).V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeUserSessionID, "a84b4c76e66710@pc33").V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeCallingPartyAddress, "tel:+"+testMSISDN).V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeCalledPartyAddress, "tel:+15557654321").V(dia.Vendor3GPP),
			dia.Group(dia.CodeTimeStamps,
				dia.Time(dia.CodeSIPRequestTimestamp, time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)).V(dia.Vendor3GPP)).V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeIMSChargingIdentifier, "icid-0001").V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeAccessNetworkInformation, "3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010019B01").V(dia.Vendor3GPP),
			dia.Group(dia.CodeInterOperatorIdentifier,
				dia.UTF8String(dia.CodeOriginatingIOI, "ims.mnc001.mcc001.3gppnetwork.org").V(dia.Vendor3GPP)).V(dia.Vendor3GPP),
		).V(dia.Vendor3GPP)
		m.AVPs = append(m.AVPs, dia.Group(dia.CodeServiceInformation, sub, ims).V(dia.Vendor3GPP))
	}
	m.AVPs = append(m.AVPs, s.extra...)
	return m
}

// smsCCR builds an IEC as an SMSC sends it (TS 32.274 §6.4.2): EVENT_REQUEST,
// DIRECT_DEBITING, one service-specific unit.
func smsCCR(session string, num uint32, msisdn string, units uint64) *dia.Message {
	sub := dia.Group(dia.CodeSubscriptionID,
		dia.Enumerated(dia.CodeSubscriptionIDType, int32(dia.SubscriptionE164)),
		dia.UTF8String(dia.CodeSubscriptionIDData, msisdn))
	recip := dia.Group(dia.CodeRecipientInfo,
		dia.Group(dia.CodeRecipientAddress,
			dia.Enumerated(dia.CodeAddressType, 1).V(dia.Vendor3GPP),
			dia.UTF8String(dia.CodeAddressData, "15557654321").V(dia.Vendor3GPP),
			dia.Enumerated(dia.CodeAddresseeType, 0).V(dia.Vendor3GPP)).V(dia.Vendor3GPP),
	).V(dia.Vendor3GPP)
	sms := dia.Group(dia.CodeSMSInformation,
		dia.Enumerated(dia.CodeSMSNode, 0).V(dia.Vendor3GPP),
		dia.AddressE164Value(dia.CodeSMSCAddress, "15550000000").V(dia.Vendor3GPP),
		dia.Integer32(dia.CodeDataCodingScheme, 0).V(dia.Vendor3GPP),
		dia.Enumerated(dia.CodeSMMessageType, 0).V(dia.Vendor3GPP),
		dia.OctetString(dia.CodeSMUserDataHeader, []byte{0x05, 0x00, 0x03}).V(dia.Vendor3GPP),
		recip,
	).V(dia.Vendor3GPP)
	return dia.NewRequest(dia.CmdCreditControl, dia.AppCreditControl, true,
		dia.UTF8String(dia.CodeSessionID, session),
		dia.UTF8String(dia.CodeOriginHost, testSMSC),
		dia.UTF8String(dia.CodeOriginRealm, testRealm),
		dia.UTF8String(dia.CodeDestinationRealm, testRealm),
		dia.Unsigned32(dia.CodeAuthApplicationID, dia.AppCreditControl),
		dia.UTF8String(dia.CodeServiceContextID, smsContext),
		dia.Enumerated(dia.CodeCCRequestType, int32(dia.CCEvent)),
		dia.Unsigned32(dia.CodeCCRequestNumber, num),
		dia.Enumerated(dia.CodeRequestedAction, int32(dia.ActionDirectDebiting)),
		sub,
		dia.Group(dia.CodeMultipleServicesCreditCtrl,
			dia.Group(dia.CodeRequestedServiceUnit, dia.Unsigned64(dia.CodeCCServiceSpecificUnits, units)),
			dia.Unsigned32(dia.CodeServiceIdentifier, 4),
			dia.Unsigned32(dia.CodeRatingGroup, 2)),
		dia.Group(dia.CodeServiceInformation, sub, sms).V(dia.Vendor3GPP),
	)
}

// roCCA is a CCA as ims_charging's parser sees it.
type roCCA struct {
	ErrorBit   bool
	ResultCode uint32
	OriginHost string
	ReqType    uint32
	ReqNum     uint32
	MSCC       []roMSCC
	CCFH       *uint32
	DDFH       *uint32
}

type roMSCC struct {
	CCTime      int64 // -1: none
	CCUnits     int64 // -1: none (the SMSC reads this)
	GSUOther    []string
	Validity    uint32
	TQT         uint32
	ResultCode  uint32
	FUIAction   int64 // -1: none
	Redirect    bool
	RatingGroup *uint32
	ServiceID   *uint32
}

func readCCA(t *testing.T, m *dia.Message) roCCA {
	t.Helper()
	if m.IsRequest() || m.Code != dia.CmdCreditControl || m.AppID != dia.AppCreditControl {
		t.Fatalf("not a CCA: %v", m)
	}
	if len(m.AVPs) == 0 || m.AVPs[0].Code != dia.CodeSessionID {
		t.Fatalf("Session-Id is not the first AVP: %v", m)
	}
	c := roCCA{ErrorBit: m.Flags&dia.FlagError != 0}
	for _, a := range m.AVPs {
		if a.VendorID != 0 {
			continue
		}
		switch a.Code {
		case dia.CodeResultCode:
			c.ResultCode, _ = a.Unsigned32()
		case dia.CodeOriginHost:
			c.OriginHost = a.String()
		case dia.CodeCCRequestType:
			c.ReqType, _ = a.Unsigned32()
		case dia.CodeCCRequestNumber:
			c.ReqNum, _ = a.Unsigned32()
		case dia.CodeCreditControlFailureHandling:
			v, _ := a.Unsigned32()
			c.CCFH = &v
		case dia.CodeDirectDebitingFailureHandling:
			v, _ := a.Unsigned32()
			c.DDFH = &v
		case dia.CodeMultipleServicesCreditCtrl:
			kids, err := a.Grouped()
			if err != nil {
				t.Fatal(err)
			}
			ms := roMSCC{CCTime: -1, CCUnits: -1, FUIAction: -1}
			for _, k := range kids {
				switch {
				case k.Is(dia.CodeGrantedServiceUnit, 0):
					g, _ := k.Grouped()
					for _, x := range g {
						switch {
						case x.Is(dia.CodeCCTime, 0):
							v, _ := x.Unsigned32()
							ms.CCTime = int64(v)
						case x.Is(dia.CodeCCServiceSpecificUnits, 0):
							v, _ := x.Unsigned64()
							ms.CCUnits = int64(v)
						default:
							ms.GSUOther = append(ms.GSUOther, x.Name())
						}
					}
				case k.Is(dia.CodeValidityTime, 0):
					ms.Validity, _ = k.Unsigned32()
				case k.Is(dia.CodeTimeQuotaThreshold, dia.Vendor3GPP):
					ms.TQT, _ = k.Unsigned32()
				case k.Is(dia.CodeResultCode, 0):
					ms.ResultCode, _ = k.Unsigned32()
				case k.Is(dia.CodeFinalUnitIndication, 0):
					f, _ := k.Grouped()
					for _, x := range f {
						switch {
						case x.Is(dia.CodeFinalUnitAction, 0):
							v, _ := x.Unsigned32()
							ms.FUIAction = int64(v)
						case x.Is(dia.CodeRedirectServer, 0):
							ms.Redirect = true
						}
					}
				case k.Is(dia.CodeRatingGroup, 0):
					v, _ := k.Unsigned32()
					ms.RatingGroup = &v
				case k.Is(dia.CodeServiceIdentifier, 0):
					v, _ := k.Unsigned32()
					ms.ServiceID = &v
				}
			}
			c.MSCC = append(c.MSCC, ms)
		}
	}
	return c
}
