package chfgw

import (
	"strings"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// subscriber is the charged identity in Nchf form.
type subscriber struct {
	ID   string // subscriberIdentifier: "msisdn-<digits>" or "imsi-<digits>"
	GPSI string // "msisdn-<digits>" when an MSISDN is known
	IMSI string // "imsi-<digits>" when an IMSI is known
}

// masked shows the identity with only its last four digits, for logs.
func (s subscriber) masked() string { return maskID(s.ID) }

func maskID(id string) string {
	prefix, digits, ok := strings.Cut(id, "-")
	if !ok {
		prefix, digits = "", id
	} else {
		prefix += "-"
	}
	if len(digits) <= 4 {
		return prefix + "…" + digits
	}
	return prefix + "…" + digits[len(digits)-4:]
}

// pickSubscriber turns the CCR's Subscription-Ids into the Nchf identity.
// END_USER_E164 becomes msisdn-<digits> and is preferred (ADR-0031 C5),
// END_USER_IMSI becomes imsi-<digits>. A SIP URI or tel: URI is used only
// when it is plainly a global number (tel:+…, or sip:+…@… / sip:…;user=phone
// with digits); any other identity is refused (DIAMETER_USER_UNKNOWN).
func pickSubscriber(subs []subscription) (subscriber, bool) {
	var s subscriber
	for _, x := range subs {
		switch x.Type {
		case dia.SubscriptionE164:
			if d, ok := e164Digits(x.Data, true); ok && s.GPSI == "" {
				s.GPSI = "msisdn-" + d
			}
		case dia.SubscriptionIMSI:
			if d := strings.TrimSpace(x.Data); isDigits(d, 5, 15) && s.IMSI == "" {
				s.IMSI = "imsi-" + d
			}
		case dia.SubscriptionSIPURI:
			if d, ok := uriNumber(x.Data); ok && s.GPSI == "" {
				s.GPSI = "msisdn-" + d
			}
		}
	}
	switch {
	case s.GPSI != "":
		s.ID = s.GPSI
	case s.IMSI != "":
		s.ID = s.IMSI
	default:
		return s, false
	}
	return s, true
}

func isDigits(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// e164Digits strips "tel:", a leading "+" and visual separators
// (RFC 3966) and checks what is left is 5 to 15 digits. With plusOptional
// false the number must have carried its "+".
func e164Digits(s string, plusOptional bool) (string, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "tel:"), "TEL:")
	if i := strings.IndexByte(s, ';'); i >= 0 {
		s = s[:i]
	}
	hadPlus := strings.HasPrefix(s, "+")
	if !hadPlus && !plusOptional {
		return "", false
	}
	s = strings.TrimPrefix(s, "+")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '-', '.', '(', ')', ' ':
			return -1
		}
		return r
	}, s)
	return s, isDigits(s, 5, 15)
}

// uriNumber reads a global number from a tel: or sip:/sips: URI.
func uriNumber(uri string) (string, bool) {
	u := strings.TrimSpace(uri)
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "tel:"):
		return e164Digits(u, false)
	case strings.HasPrefix(lower, "sip:"), strings.HasPrefix(lower, "sips:"):
		_, rest, _ := strings.Cut(u, ":")
		user, host, ok := strings.Cut(rest, "@")
		if !ok {
			return "", false
		}
		if i := strings.IndexByte(user, ';'); i >= 0 {
			user = user[:i]
		}
		userPhone := strings.Contains(strings.ToLower(host), ";user=phone")
		return e164Digits(user, userPhone)
	}
	return "", false
}

// dateTime formats a TS 29.571 DateTime (RFC 3339, UTC, milliseconds).
func dateTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

// Reporting-Reason (TS 32.299 §7.2.175) to TriggerType (TS 32.291
// §6.1.6.3.6).
var reportingReasons = map[uint32]string{
	0: "QUOTA_THRESHOLD", 1: "QHT", 2: "FINAL", 3: "QUOTA_EXHAUSTED", 4: "VALIDITY_TIME",
	5: "OTHER_QUOTA_TYPE", 7: "FORCED_REAUTHORISATION", 8: "QUOTA_EXHAUSTED",
}

// isSMSContext reports whether a Service-Context-Id is SMS charging
// (TS 32.274: "32274@3gpp.org", optionally with the
// "<ext>.<MNC>.<MCC>.<release>." prefix of TS 32.299 §7.1.12).
func isSMSContext(id string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(id)), "32274@3gpp.org")
}

// consumerIdentification is nfConsumerIdentification for a request:
// nf.sms_node_functionality for SMS charging, nf.node_functionality
// otherwise. SigScale CHF picks the rating context from this value
// (IMS_Node: 32260, SMSF: 32274).
func consumerIdentification(cfg *Config, serviceContextID string) NFIdentification {
	id := NFIdentification{
		NodeFunctionality: cfg.NF.NodeFunctionality,
		NFName:            cfg.NF.InstanceID,
		NFIPv4Address:     cfg.NF.IPv4Address,
		NFFqdn:            cfg.NF.Name,
	}
	if isSMSContext(serviceContextID) {
		id.NodeFunctionality = cfg.NF.SMSNodeFunctionality
	}
	if cfg.NF.PLMN.MCC != "" {
		id.NFPLMNID = &PlmnID{MCC: cfg.NF.PLMN.MCC, MNC: cfg.NF.PLMN.MNC}
	}
	return id
}

// requestOptions are the per-request inputs that do not come from the CCR.
type requestOptions struct {
	Seq       uint32    // invocationSequenceNumber
	LocalSeq  *uint32   // the session's used-unit counter, advanced per container
	Reauth    bool      // the CHF asked for re-authorisation since the last update
	NotifyURI string    // "" when notifications are off or not applicable
	Now       time.Time // invocation time
	// ZeroUsage adds a usage container reporting nothing to each rating
	// group that asks for units and reports none: free5GC's CHF rates a
	// multipleUnitUsage only when it has an ONLINE_CHARGING container
	// (chf.grant_by_update's Update).
	ZeroUsage bool
}

// buildChargingRequest maps a CCR to a ChargingDataRequest (TS 32.291
// §6.1.6.2.1.1; IMS fields TS 32.260 §6.4.2.3, SMS fields TS 32.274
// §6.5.3).
func buildChargingRequest(cfg *Config, cr *creditRequest, sub subscriber, o requestOptions) *ChargingDataRequest {
	r := &ChargingDataRequest{
		SubscriberIdentifier:     sub.ID,
		NFConsumerIdentification: consumerIdentification(cfg, cr.ServiceContextID),
		InvocationTimeStamp:      dateTime(o.Now),
		InvocationSequenceNumber: o.Seq,
		RetransmissionIndicator:  cr.Retransmitted,
		NotifyURI:                o.NotifyURI,
		// The Service-Context-Id names the middle-tier TS and release the
		// request follows (TS 32.299 §7.1.12).
		ServiceSpecificationInfo: cr.ServiceContextID,
	}
	if cr.RequestType == dia.CCEvent {
		r.OneTimeEvent = true
		r.OneTimeEventType = "IEC"
	}
	nextLocal := func() uint32 {
		if o.LocalSeq == nil {
			return 1
		}
		*o.LocalSeq++
		return *o.LocalSeq
	}
	defaultTrigger := ""
	switch cr.RequestType {
	case dia.CCUpdate:
		defaultTrigger = "QUOTA_THRESHOLD"
		if o.Reauth {
			defaultTrigger = "FORCED_REAUTHORISATION"
		}
	case dia.CCTermination:
		defaultTrigger = "FINAL"
	}
	for _, m := range cr.MSCC {
		mu := MultipleUnitUsage{RatingGroup: cfg.CHF.DefaultRatingGroup}
		if m.RatingGroup != nil {
			mu.RatingGroup = *m.RatingGroup
		}
		used := m.USU
		switch {
		case cr.RequestType == dia.CCEvent:
			// TS 32.274 Table 6.5.3.1: an event reports its units as used
			// (no requestedUnit). The SMS node's RSU is the debit it asks for.
			if len(used) == 0 && m.RSU != nil && !m.RSU.empty() {
				used = []units{*m.RSU}
			}
			// chf.event_units requested: the same units as requestedUnit,
			// and no usedUnitContainer (SigScale CHF).
			if cfg.CHF.EventUnits == "requested" && len(used) > 0 {
				mu.RequestedUnit = toUnits(asVolume(cfg, used[0]), cfg.CHF.LegacyUnitNames)
				used = nil
			}
		case cr.RequestType != dia.CCTermination && m.RSU != nil:
			mu.RequestedUnit = toUnits(asVolume(cfg, *m.RSU), cfg.CHF.LegacyUnitNames)
		}
		if o.ZeroUsage && len(used) == 0 && mu.RequestedUnit != nil {
			var none uint64
			used = []units{{Total: &none}}
		}
		for _, u := range used {
			u = asVolume(cfg, u)
			c := UsedUnitContainer{
				ServiceID:                m.ServiceIdentifier,
				QuotaManagementIndicator: "ONLINE_CHARGING",
				LocalSequenceNumber:      nextLocal(),
			}
			if cfg.CHF.OmitUsedServiceID {
				c.ServiceID = nil
			}
			trigger := defaultTrigger
			if m.ReportingReason != nil {
				if t, ok := reportingReasons[*m.ReportingReason]; ok {
					trigger = t
				}
			}
			if trigger != "" {
				c.Triggers = []Trigger{{TriggerType: trigger, TriggerCategory: "IMMEDIATE_REPORT"}}
				c.TriggerTimestamp = dateTime(o.Now)
			}
			c.Time = u.Time
			c.TotalVolume = u.Total
			c.UplinkVolume = u.Input
			c.DownlinkVolume = u.Output
			c.ServiceSpecificUnits = u.Service
			if cfg.CHF.LegacyUnitNames {
				c.ServiceSpecificUnit = u.Service
			}
			mu.UsedUnitContainer = append(mu.UsedUnitContainer, c)
		}
		if cfg.CHF.RequestedUnitAlways && mu.RequestedUnit == nil && len(mu.UsedUnitContainer) > 0 {
			// free5GC's CHF refuses usage without a requestedUnit.
			mu.RequestedUnit = &Units{}
		}
		r.MultipleUnitUsage = append(r.MultipleUnitUsage, mu)
	}
	if cr.RequestType == dia.CCTermination {
		t := "FINAL"
		if cr.TerminationCause != nil && *cr.TerminationCause != 1 { // 1: DIAMETER_LOGOUT
			t = "ABNORMAL_RELEASE"
		}
		r.Triggers = []Trigger{{TriggerType: t, TriggerCategory: "IMMEDIATE_REPORT"}}
	}
	if cr.IMS != nil {
		r.IMSChargingInformation = imsCharging(cfg, cr.IMS, sub)
	}
	if cr.SMS != nil {
		r.SMSChargingInformation = smsCharging(cr.SMS, sub)
	}
	return r
}

// asVolume is u as totalVolume (chf.units_as_volume): seconds and
// service-specific units count one each, added to any volume. Without the
// setting, u as it is.
func asVolume(cfg *Config, u units) units {
	if !cfg.CHF.UnitsAsVolume || (u.Time == nil && u.Service == nil) {
		return u
	}
	var v uint64
	if u.Total != nil {
		v = *u.Total
	}
	if u.Time != nil {
		v += uint64(*u.Time)
	}
	if u.Service != nil {
		v += *u.Service
	}
	return units{Total: &v, Input: u.Input, Output: u.Output}
}

func toUnits(u units, legacy bool) *Units {
	out := &Units{Time: u.Time, TotalVolume: u.Total, UplinkVolume: u.Input, DownlinkVolume: u.Output,
		ServiceSpecificUnits: u.Service}
	if legacy {
		out.ServiceSpecificUnit = u.Service
	}
	return out
}

var rolesOfNode = map[uint32]string{0: "ORIGINATING", 1: "TERMINATING", 2: "FORWARDING"}

func imsCharging(cfg *Config, in *imsInfo, sub subscriber) *IMSChargingInformation {
	out := &IMSChargingInformation{
		IMSNodeFunctionality:     cfg.NF.IMSNodeFunctionality,
		RoleOfNode:               "ORIGINATING",
		UserInformation:          UserInformation{ServedGPSI: sub.GPSI},
		UserSessionID:            in.UserSessionID,
		CallingPartyAddresses:    in.Calling,
		CalledPartyAddress:       in.Called,
		RequestedPartyAddress:    in.Requested,
		CalledAssertedIdentities: in.CalledAsserted,
		InterOperatorIdentifier:  in.IOIs,
		IMSChargingIdentifier:    in.ICID,
		IMSServiceID:             in.ServiceID,
		AccessNetworkInformation: in.AccessNetwork,
	}
	if in.RoleOfNode != nil {
		if r, ok := rolesOfNode[*in.RoleOfNode]; ok {
			out.RoleOfNode = r
		}
	}
	if in.SIPMethod != "" || in.EventHeader != "" || in.Expires != nil {
		out.EventType = &SIPEventType{SIPMethod: in.SIPMethod, EventHeader: in.EventHeader, ExpiresHeader: in.Expires}
	}
	if !in.RequestTime.IsZero() {
		out.TimeStamps = dateTime(in.RequestTime)
	}
	out.ApplicationServerInformation = append(append([]string{}, in.AppServers...), in.AppProvided...)
	if len(out.ApplicationServerInformation) == 0 {
		out.ApplicationServerInformation = nil
	}
	if in.TrunkIn != "" || in.TrunkOut != "" {
		out.TrunkGroupID = &TrunkGroupID{IncomingTrunkGroupID: in.TrunkIn, OutgoingTrunkGroupID: in.TrunkOut}
	}
	if in.CauseCode != nil && *in.CauseCode >= 0 {
		v := uint32(*in.CauseCode)
		out.CauseCode = &v
	}
	if len(in.Calling) > 0 {
		out.FromAddress = in.Calling[0]
	}
	return out
}

var smMessageTypes = map[uint32]string{0: "SUBMISSION", 1: "DELIVERY_REPORT", 2: "SM_SERVICE_REQUEST"}

func smsCharging(in *smsInfo, sub subscriber) *SMSChargingInformation {
	out := &SMSChargingInformation{
		OriginatorInfo: &OriginatorInfo{
			OriginatorGPSI:            sub.GPSI,
			OriginatorSUPI:            sub.IMSI,
			OriginatorReceivedAddress: in.OriginatorReceived,
			OriginatorSCCPAddress:     in.OriginatorSCCP,
			SMOriginatorInterface:     in.OriginatorIface,
		},
		SMSCAddress:          in.SMSCAddress,
		SMDataCodingScheme:   in.DataCodingScheme,
		NumberOfMessagesSent: in.NumberOfMessages,
		SMSequenceNumber:     in.SequenceNumber,
	}
	if in.MessageType != nil {
		out.SMMessageType = smMessageTypes[*in.MessageType]
	}
	if in.ReplyPath != nil {
		out.SMReplyPathRequested = map[uint32]string{0: "NO_REPLY_PATH_SET", 1: "REPLY_PATH_SET"}[*in.ReplyPath]
	}
	if len(in.UserDataHeader) > 0 {
		out.SMUserDataHeader = hexOf(in.UserDataHeader)
	}
	if len(in.Status) > 0 {
		out.SMStatus = hexOf(in.Status)
	}
	if !in.DischargeTime.IsZero() {
		out.SMDischargeTime = dateTime(in.DischargeTime)
	}
	for _, rc := range in.Recipients {
		ri := RecipientInfo{
			RecipientReceivedAddress: rc.Received,
			RecipientSCCPAddress:     rc.SCCP,
			SMDestinationInterface:   rc.Interface,
		}
		if len(rc.PID) > 0 {
			ri.SMRecipientProtocolID = hexOf(rc.PID)
		}
		for i, a := range rc.Addresses {
			a := a
			ri.RecipientOtherAddresses = append(ri.RecipientOtherAddresses,
				RecipientAddress{RecipientAddressInfo: &a, SMAddresseeType: rc.Addressee[i]})
			switch a.SMAddressType {
			case "MSISDN":
				if d, ok := e164Digits(a.SMAddressData, true); ok && ri.RecipientGPSI == "" {
					ri.RecipientGPSI = "msisdn-" + d
				}
			case "IMSI":
				if isDigits(a.SMAddressData, 5, 15) && ri.RecipientSUPI == "" {
					ri.RecipientSUPI = "imsi-" + a.SMAddressData
				}
			}
		}
		out.RecipientInfo = append(out.RecipientInfo, ri)
	}
	return out
}
