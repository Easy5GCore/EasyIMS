package chfgw

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// Result mapping: what the CHF said, and the Diameter result the S-CSCF's
// ims_charging and the SMSC then act on, chosen so they behave as with a
// Diameter OCS (RFC 4006 §9, TS 32.299 §5.5.3; Nchf causes TS 32.291
// §6.1.6.3.14 and §6.1.7.3).
//
//	CHF answer                                          Diameter Result-Code
//	--------------------------------------------------  ----------------------------------------------
//	2xx, rating group SUCCESS (or no resultCode)        2001 DIAMETER_SUCCESS (MSCC with GSU)
//	2xx, rating group QUOTA_MANAGEMENT (suspended)      2001 (the requested units are granted)
//	resultCode or cause QUOTA_LIMIT_REACHED,
//	  or an out-of-credit variant                       4012 DIAMETER_CREDIT_LIMIT_REACHED
//	END_USER_SERVICE_DENIED, END_USER_SERVICE_REJECTED,
//	  END_USER_REQUEST_DENIED, END_USER_REQUEST_REJECTED 4010 DIAMETER_END_USER_SERVICE_DENIED
//	QUOTA_MANAGEMENT_NOT_APPLICABLE,
//	  CHARGING_NOT_APPLICABLE                           4011 DIAMETER_CREDIT_CONTROL_NOT_APPLICABLE
//	RATING_FAILED, 400 CHARGING_FAILED                  5031 DIAMETER_RATING_FAILED
//	USER_UNKNOWN, 404 on Create/IEC                     5030 DIAMETER_USER_UNKNOWN
//	404 on Update/Release (resource gone), 410          5002 DIAMETER_UNKNOWN_SESSION_ID
//	403 with another or no cause                        5003 DIAMETER_AUTHORIZATION_REJECTED
//	other 4xx (bad request, unsupported media, ...)     5012 DIAMETER_UNABLE_TO_COMPLY
//	2xx without a grant for a requested rating group    5012 DIAMETER_UNABLE_TO_COMPLY
//	no answer in time, connection or TLS failure, 401
//	  after a token refresh, 3xx, 408, 5xx (after the
//	  backup)                                           3002 DIAMETER_UNABLE_TO_DELIVER (E bit)
//	429 or 503 as the last answer                       3004 DIAMETER_TOO_BUSY (E bit)
//
// The S-CSCF reads only the top-level Result-Code to accept or refuse a
// call, so a refusal is always put there too. 3xxx answers are the "OCS
// unreachable" case: the S-CSCF and the SMSC apply the operator's failure
// policy.
var causeResults = map[string]uint32{
	"SUCCESS":                         dia.ResultSuccess,
	"QUOTA_MANAGEMENT":                dia.ResultSuccess,
	"QUOTA_LIMIT_REACHED":             dia.ResultCreditLimitReached,
	"OUT_OF_CREDIT":                   dia.ResultCreditLimitReached,
	"INSUFFICIENT_BALANCE":            dia.ResultCreditLimitReached,
	"CREDIT_LIMIT_REACHED":            dia.ResultCreditLimitReached,
	"END_USER_SERVICE_DENIED":         dia.ResultEndUserServiceDenied,
	"END_USER_SERVICE_REJECTED":       dia.ResultEndUserServiceDenied,
	"END_USER_REQUEST_DENIED":         dia.ResultEndUserServiceDenied,
	"END_USER_REQUEST_REJECTED":       dia.ResultEndUserServiceDenied,
	"QUOTA_MANAGEMENT_NOT_APPLICABLE": dia.ResultCreditControlNotApplicable,
	"CHARGING_NOT_APPLICABLE":         dia.ResultCreditControlNotApplicable,
	"RATING_FAILED":                   dia.ResultRatingFailed,
	"CHARGING_FAILED":                 dia.ResultRatingFailed,
	"USER_UNKNOWN":                    dia.ResultUserUnknown,
	"RE_AUTHORIZATION_FAILED":         dia.ResultUnableToComply,
}

// perRatingGroup are results that belong in an MSCC as well as at the top.
func perRatingGroup(code uint32) bool {
	switch code {
	case dia.ResultCreditLimitReached, dia.ResultEndUserServiceDenied,
		dia.ResultCreditControlNotApplicable, dia.ResultRatingFailed:
		return true
	}
	return false
}

// retryable reports whether an HTTP status means "try the other CHF, then
// treat the CHF as unreachable".
func retryable(status int) bool {
	switch {
	case status == 0, status == http.StatusRequestTimeout, status == http.StatusTooManyRequests:
		return true
	case status >= 300 && status < 400, status >= 500:
		return true
	}
	return false
}

// chfResult is one Nchf exchange as the mapping sees it.
type chfResult struct {
	Op         string // create, update, release
	APIRoot    string // the CHF that answered (or was tried last)
	Status     int    // HTTP status; 0 when no answer came
	Body       []byte
	Location   string // resolved resource URI from a 201
	Err        error  // why no usable answer came (transport, timeout, token)
	Busy       bool   // the last failure was 429 or 503
	Failovers  int    // how many times the backup was tried
	LatencyMS  float64
	TokenError bool
}

// answer is the CCA content the mapping produces.
type answer struct {
	ResultCode uint32
	MSCC       []dia.AVP
	CCFH       *uint32
	Failover   bool   // the CHF allows moving the session to another CHF
	Reason     string // short text for the log line
}

var failureHandling = map[string]uint32{"TERMINATE": 0, "CONTINUE": 1, "RETRY_AND_TERMINATE": 2}

// mapOptions are the CHF quirks the answer mapping follows (chf.*).
type mapOptions struct {
	unitsAsVolume bool // chf.units_as_volume: a granted totalVolume is the unit asked for
	refuseEmpty   bool // chf.empty_grant refused: an empty grant is out of credit
}

func mapOptionsOf(cfg *Config) mapOptions {
	return mapOptions{unitsAsVolume: cfg.CHF.UnitsAsVolume, refuseEmpty: cfg.CHF.EmptyGrant == "refused"}
}

// mapResult turns a CHF exchange into the CCA content for cr, for a CHF
// that follows TS 32.291.
func mapResult(cr *creditRequest, res chfResult) answer {
	return mapResultWith(cr, res, mapOptions{})
}

// mapResultWith is mapResult with the CHF's quirks.
func mapResultWith(cr *creditRequest, res chfResult, o mapOptions) answer {
	if res.Status == 0 || retryable(res.Status) || res.Status == http.StatusUnauthorized {
		a := answer{ResultCode: dia.ResultUnableToDeliver, Reason: "CHF unreachable"}
		if res.Busy {
			a.ResultCode = dia.ResultTooBusy
		}
		if res.Err != nil {
			a.Reason = res.Err.Error()
		} else if res.Status != 0 {
			a.Reason = fmt.Sprintf("CHF answered %d", res.Status)
		}
		return a
	}
	var body errorBody
	if len(res.Body) > 0 && res.Status != http.StatusNoContent {
		if err := json.Unmarshal(res.Body, &body); err != nil && res.Status < 300 {
			return answer{ResultCode: dia.ResultUnableToComply, Reason: "unreadable CHF answer: " + err.Error()}
		}
	}
	var a answer
	if ir := body.InvocationResult; ir != nil {
		if v, ok := failureHandling[ir.FailureHandling]; ok {
			a.CCFH = &v
		}
	}
	a.Failover = body.SessionFailover == "FAILOVER_SUPPORTED"

	// Release: 204 (or 200) closes the resource; nothing to grant.
	if res.Op == "release" && res.Status < 300 {
		a.ResultCode = dia.ResultSuccess
		return a
	}

	cause := body.Cause
	if cause == "" && body.InvocationResult != nil && body.InvocationResult.Error != nil {
		cause = body.InvocationResult.Error.Cause
	}
	if res.Status >= 400 || cause != "" {
		code := causeCode(res.Status, cause, res.Op)
		a.Reason = fmt.Sprintf("CHF %d %s", res.Status, cause)
		// A ChargingDataResponse embedded in the error can say more per
		// rating group; a definite per-group refusal there wins.
		if len(body.MultipleUnitInformation) > 0 {
			if mscc, top, ok := msccFromInformation(cr, body.MultipleUnitInformation, o); ok && top != dia.ResultSuccess {
				a.ResultCode, a.MSCC = top, mscc
				return a
			}
		}
		a.ResultCode = code
		if perRatingGroup(code) {
			a.MSCC = refusalMSCC(cr, code)
		}
		return a
	}

	mscc, top, ok := msccFromInformation(cr, body.MultipleUnitInformation, o)
	if !ok {
		top = dia.ResultSuccess
	}
	a.ResultCode, a.MSCC = top, mscc
	if top != dia.ResultSuccess {
		a.Reason = "refused by rating group"
	}
	return a
}

// causeCode maps an HTTP status and Nchf cause to a Diameter result.
func causeCode(status int, cause, op string) uint32 {
	cause = strings.ToUpper(strings.TrimSpace(cause))
	if code, ok := causeResults[cause]; ok && code != dia.ResultSuccess {
		return code
	}
	switch status {
	case http.StatusNotFound:
		if op == "create" {
			return dia.ResultUserUnknown
		}
		return dia.ResultUnknownSessionID
	case http.StatusGone:
		return dia.ResultUnknownSessionID
	case http.StatusForbidden:
		return dia.ResultAuthorizationRejected
	}
	return dia.ResultUnableToComply
}

// msccFromInformation builds one answer MSCC per request MSCC from the
// CHF's MultipleUnitInformation. top is the top-level result: 2001 when
// any group succeeded, else the first group's refusal. ok is false when
// the request had no MSCC.
func msccFromInformation(cr *creditRequest, mui []MultipleUnitInformation, o mapOptions) (out []dia.AVP, top uint32, ok bool) {
	if len(cr.MSCC) == 0 {
		return nil, dia.ResultSuccess, false
	}
	byRG := map[uint32]MultipleUnitInformation{}
	for _, m := range mui {
		if _, seen := byRG[m.RatingGroup]; !seen {
			byRG[m.RatingGroup] = m
		}
	}
	top = 0
	for _, m := range cr.MSCC {
		var rg uint32
		if m.RatingGroup != nil {
			rg = *m.RatingGroup
		}
		info, found := byRG[rg]
		if !found && m.RatingGroup == nil && len(mui) == 1 {
			// The request had no Rating-Group (the default was sent).
			info, found = mui[0], true
		}
		var code uint32
		var kids []dia.AVP
		switch {
		case found:
			code = dia.ResultSuccess
			if info.ResultCode != "" {
				if c, known := causeResults[strings.ToUpper(info.ResultCode)]; known {
					code = c
				} else {
					code = dia.ResultUnableToComply
				}
			}
			if code == dia.ResultSuccess && o.refuseEmpty && m.RSU != nil && cr.RequestType != dia.CCTermination &&
				info.GrantedUnit.empty() {
				// chf.empty_grant refused: nothing granted is no credit left.
				code = dia.ResultCreditLimitReached
			}
			kids = grantAVPs(cr, m, info, code, o)
		case cr.RequestType == dia.CCEvent:
			// TS 32.274 Table 6.5.3.2: an event answer has no granted unit;
			// success means the units were debited.
			code = dia.ResultSuccess
			kids = grantAVPs(cr, m, MultipleUnitInformation{}, code, o)
		case m.RSU != nil && cr.RequestType != dia.CCTermination:
			code = dia.ResultUnableToComply
		default:
			// Usage only (no quota asked for): nothing to answer for this group.
			continue
		}
		kids = append(kids, dia.Unsigned32(dia.CodeResultCode, code))
		out = append(out, msccAVP(m, kids))
		if code == dia.ResultSuccess {
			top = dia.ResultSuccess
		} else if top == 0 {
			top = code
		}
	}
	if top == 0 {
		top = dia.ResultSuccess
	}
	return out, top, true
}

// grantAVPs are the MSCC children for a granted (or refused) group. The
// order and content suit ims_charging's CCA parser (ccr.c
// Ro_parse_CCA_avps): its Granted-Service-Unit reader knows only CC-Time,
// and Redirect-Server is never sent (its parser frees the list while
// walking it).
func grantAVPs(cr *creditRequest, m mscc, info MultipleUnitInformation, code uint32, o mapOptions) []dia.AVP {
	var kids []dia.AVP
	if code == dia.ResultSuccess {
		g := info.GrantedUnit
		if o.unitsAsVolume {
			g = volumeBack(g, m)
		}
		if g.empty() {
			// No grant given: an event's debit, or a session's request, is
			// granted as asked (CHF suspended or skipped quota management).
			g = grantFromRequest(cr, m)
		}
		if gsu := gsuAVP(restrictTo(g, m.RSU)); gsu != nil {
			kids = append(kids, *gsu)
		}
	}
	if info.ValidityTime != nil {
		kids = append(kids, dia.Unsigned32(dia.CodeValidityTime, *info.ValidityTime))
	}
	if info.TimeQuotaThreshold != nil {
		kids = append(kids, dia.Unsigned32(dia.CodeTimeQuotaThreshold, *info.TimeQuotaThreshold).V(dia.Vendor3GPP))
	}
	if info.VolumeQuotaThreshold != nil {
		kids = append(kids, dia.Unsigned32(dia.CodeVolumeQuotaThreshold, uint32(min(*info.VolumeQuotaThreshold, 0xffffffff))).V(dia.Vendor3GPP))
	}
	if info.UnitQuotaThreshold != nil {
		kids = append(kids, dia.Unsigned32(dia.CodeUnitQuotaThreshold, *info.UnitQuotaThreshold).V(dia.Vendor3GPP))
	}
	if info.QuotaHoldingTime != nil {
		kids = append(kids, dia.Unsigned32(dia.CodeQuotaHoldingTime, *info.QuotaHoldingTime).V(dia.Vendor3GPP))
	}
	// A Final-Unit-Indication without its (mandatory) action says nothing:
	// free5GC's CHF sends an empty one with every grant.
	if fui := info.FinalUnitIndication; fui != nil && strings.TrimSpace(fui.FinalUnitAction) != "" {
		action := dia.FinalUnitTerminate
		switch strings.ToUpper(fui.FinalUnitAction) {
		case "REDIRECT":
			action = dia.FinalUnitRedirect
		case "RESTRICT_ACCESS":
			action = dia.FinalUnitRestrictAccess
		}
		kids = append(kids, dia.Group(dia.CodeFinalUnitIndication, dia.Unsigned32(dia.CodeFinalUnitAction, action)))
	}
	return kids
}

// volumeBack reads a grant given as totalVolume (chf.units_as_volume) as
// the unit the request asked for: seconds (CC-Time) or service-specific
// units. Any other grant is kept.
func volumeBack(g *Units, m mscc) *Units {
	if g == nil || g.TotalVolume == nil || g.Time != nil || g.serviceUnits() != nil {
		return g
	}
	asked := m.RSU
	if asked == nil && len(m.USU) > 0 {
		asked = &m.USU[0]
	}
	if asked == nil {
		return g
	}
	v := *g.TotalVolume
	switch {
	case asked.Time != nil:
		t := uint32(min(v, 0xffffffff))
		return &Units{Time: &t}
	case asked.Service != nil:
		return &Units{ServiceSpecificUnits: &v}
	}
	return g
}

// grantFromRequest is the grant used when the CHF gave none: for an event
// the units debited, for a session the units requested.
func grantFromRequest(cr *creditRequest, m mscc) *Units {
	var u *units
	switch {
	case cr.RequestType == dia.CCEvent && len(m.USU) > 0:
		u = &m.USU[0]
	case m.RSU != nil:
		u = m.RSU
	}
	if u == nil {
		return nil
	}
	return toUnits(*u, false)
}

// restrictTo keeps only the unit types the Requested-Service-Unit asked
// for (ims_charging asks for CC-Time and logs an error for anything else
// in the grant). When the request named none, or the CHF granted none of
// them, the grant is kept whole.
func restrictTo(g *Units, rsu *units) *Units {
	if g.empty() || rsu == nil || rsu.empty() {
		return g
	}
	out := &Units{}
	if rsu.Time != nil {
		out.Time = g.Time
	}
	if rsu.Total != nil {
		out.TotalVolume = g.TotalVolume
	}
	if rsu.Input != nil {
		out.UplinkVolume = g.UplinkVolume
	}
	if rsu.Output != nil {
		out.DownlinkVolume = g.DownlinkVolume
	}
	if rsu.Service != nil {
		out.ServiceSpecificUnits = g.serviceUnits()
	}
	if out.empty() {
		return g
	}
	return out
}

// gsuAVP builds a Granted-Service-Unit; nil when there is nothing in it.
func gsuAVP(g *Units) *dia.AVP {
	if g.empty() {
		return nil
	}
	var kids []dia.AVP
	if g.Time != nil {
		kids = append(kids, dia.Unsigned32(dia.CodeCCTime, *g.Time))
	}
	if g.TotalVolume != nil {
		kids = append(kids, dia.Unsigned64(dia.CodeCCTotalOctets, *g.TotalVolume))
	}
	if g.UplinkVolume != nil {
		kids = append(kids, dia.Unsigned64(dia.CodeCCInputOctets, *g.UplinkVolume))
	}
	if g.DownlinkVolume != nil {
		kids = append(kids, dia.Unsigned64(dia.CodeCCOutputOctets, *g.DownlinkVolume))
	}
	if s := g.serviceUnits(); s != nil {
		kids = append(kids, dia.Unsigned64(dia.CodeCCServiceSpecificUnits, *s))
	}
	a := dia.Group(dia.CodeGrantedServiceUnit, kids...)
	return &a
}

// msccAVP wraps children with the request MSCC's Service-Identifier and
// Rating-Group echoed (only those the request carried).
func msccAVP(m mscc, kids []dia.AVP) dia.AVP {
	var echo []dia.AVP
	if m.ServiceIdentifier != nil {
		echo = append(echo, dia.Unsigned32(dia.CodeServiceIdentifier, *m.ServiceIdentifier))
	}
	if m.RatingGroup != nil {
		echo = append(echo, dia.Unsigned32(dia.CodeRatingGroup, *m.RatingGroup))
	}
	return dia.Group(dia.CodeMultipleServicesCreditCtrl, append(kids, echo...)...)
}

// refusalMSCC is one MSCC per request MSCC carrying the refusal.
func refusalMSCC(cr *creditRequest, code uint32) []dia.AVP {
	var out []dia.AVP
	for _, m := range cr.MSCC {
		out = append(out, msccAVP(m, []dia.AVP{dia.Unsigned32(dia.CodeResultCode, code)}))
	}
	return out
}

// windowOf is the longest grant or validity time in an answer's MSCCs, in
// seconds (for session expiry).
func windowOf(mscc []dia.AVP) uint32 {
	var w uint32
	for _, m := range mscc {
		kids, _ := m.Grouped()
		for _, k := range kids {
			switch {
			case k.Is(dia.CodeValidityTime, 0):
				if v, err := k.Unsigned32(); err == nil && v > w {
					w = v
				}
			case k.Is(dia.CodeGrantedServiceUnit, 0):
				g, _ := k.Grouped()
				if t, ok := dia.Find(g, dia.CodeCCTime, 0); ok {
					if v, err := t.Unsigned32(); err == nil && v > w {
						w = v
					}
				}
			}
		}
	}
	return w
}
