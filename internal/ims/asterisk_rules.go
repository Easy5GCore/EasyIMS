package ims

import (
	"fmt"
	"sort"
	"strings"
)

// The dialplan pieces for ADR-0035: routing rules, least-cost order, PBX
// links and the failover subroutine. A site that uses none of them renders
// none of this, so its files are byte for byte what they were.

// rulesGlobals are the [globals] lines: subscriber short extensions in both
// directions and each rule's failover settings.
func rulesGlobals(p PSTN) string {
	var b strings.Builder
	exts := slicesClone(p.Extensions)
	sort.Slice(exts, func(i, j int) bool { return exts[i].Extension < exts[j].Extension })
	for _, e := range exts {
		fmt.Fprintf(&b, "EXT_%s=%s\n", e.Extension, e.MSISDN)
	}
	for _, e := range exts {
		fmt.Fprintf(&b, "PEXT_%s=%s\n", e.MSISDN, e.Extension)
	}
	for i, r := range p.Rules {
		if !r.Enabled || r.Action != "route" {
			continue
		}
		codes := make([]string, 0, len(r.Failover.SIPCodes))
		for _, c := range r.Failover.SIPCodes {
			codes = append(codes, fmt.Sprint(c))
		}
		fmt.Fprintf(&b, "FOC_%d=%s\nFOU_%d=%d\nFOL_%d=%d\n", i+1, strings.Join(codes, "|"), i+1, b2i(r.Failover.Unavailable), i+1, b2i(r.Failover.ChannelLimit))
	}
	return b.String()
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

// rulesHead is what the routes context checks first: PBX extension ranges,
// then each rule's conditions in order. A rule that matches jumps to its
// own extension; none matching falls through to the prefix routes.
func rulesHead(p PSTN) string {
	var b strings.Builder
	for _, c := range p.Carriers {
		if !c.Enabled || !c.isPBX() {
			continue
		}
		for _, e := range c.Extensions {
			fmt.Fprintf(&b, " same => n,GotoIf($[${REGEX(\"%s\" ${NUM})}]?pbx-%s,1)\n", extensionRegex(e), c.ID)
		}
	}
	var idx []int
	for i, r := range p.Rules {
		if r.Enabled {
			idx = append(idx, i)
		}
	}
	for k, i := range idx {
		r := p.Rules[i]
		next := "chkend"
		if k+1 < len(idx) {
			next = fmt.Sprintf("chk%d", idx[k+1]+1)
		}
		fmt.Fprintf(&b, " same => n(chk%d),GotoIf($[!${REGEX(\"%s\" ${NUM})}]?%s)\n", i+1, r.numberRegex(), next)
		if cr := p.callerRegex(r); cr != "" {
			fmt.Fprintf(&b, " same => n,GotoIf($[!${REGEX(\"%s\" ${MSISDN})}]?%s)\n", cr, next)
		}
		if r.Time.Active() {
			fmt.Fprintf(&b, " same => n,GotoIfTime(%s?tok%d:%s)\n same => n(tok%d),Goto(rul%d,1)\n", r.Time.gotoIfTime(), i+1, next, i+1, i+1)
		} else {
			fmt.Fprintf(&b, " same => n,Goto(rul%d,1)\n", i+1)
		}
	}
	if len(idx) > 0 {
		b.WriteString(" same => n(chkend),NoOp(No rule matched: the prefix routes)\n")
	}
	return b.String()
}

// carrierChain writes the Gosub calls for the carriers in order, with the
// failover check between them.
func carrierChain(b *strings.Builder, n int, order []Carrier) bool {
	tried := 0
	for _, c := range order {
		if tried > 0 {
			fmt.Fprintf(b, " same => n,Gosub(easyims-failover,s,1(%d))\n same => n,GotoIf($[\"${GOSUB_RETVAL}\" != \"1\"]?done)\n", n)
		}
		fmt.Fprintf(b, " same => n,Gosub(easyims-out-%s,s,1)\n", c.ID)
		tried++
	}
	return tried > 0
}

// rulesExtens are the rule extensions of the routes context, the PBX
// extension handlers and the failover subroutine.
func rulesExtens(p PSTN) string {
	var b strings.Builder
	for _, c := range p.Carriers {
		if !c.Enabled || !c.isPBX() {
			continue
		}
		fmt.Fprintf(&b, "exten => pbx-%[1]s,1,NoOp(PBX %[2]s: extension ${NUM} from ${MSISDN})\n same => n,Gosub(easyims-out-%[1]s,s,1)\n same => n,Hangup(${IF($[0${HANGUPCAUSE} > 0]?${HANGUPCAUSE}:34)})\n", c.ID, oneLine(c.Name))
	}
	for i, r := range p.Rules {
		if !r.Enabled {
			continue
		}
		n := i + 1
		fmt.Fprintf(&b, "exten => rul%d,1,NoOp(Rule %s)\n", n, oneLine(r.Name))
		if r.Action == "block" {
			fmt.Fprintf(&b, " same => n,Log(NOTICE,Rule %s blocks ${NUM} from ${MSISDN})\n same => n,Hangup(%d)\n", oneLine(r.Name), r.BlockCause)
			continue
		}
		if r.Order == "cost" {
			b.WriteString(" same => n,Set(RATENUM=${NUM})\n")
		}
		if r.StripDigits > 0 {
			fmt.Fprintf(&b, " same => n,Set(NUM=${NUM:%d})\n same => n,ExecIf($[\"${NUM}\" = \"\"]?Hangup(28))\n", r.StripDigits)
		}
		if r.Prepend != "" {
			fmt.Fprintf(&b, " same => n,Set(NUM=%s${NUM})\n", r.Prepend)
		}
		if r.SetCLI != "" {
			fmt.Fprintf(&b, " same => n,Set(CLI=%s)\n same => n,Set(CLISET=1)\n", r.SetCLI)
		}
		if r.Order == "cost" {
			prefixes, orders := p.rateBuckets(r)
			for k, pre := range prefixes {
				if pre == "" {
					fmt.Fprintf(&b, " same => n,Goto(rul%dc%d,1)\n", n, k+1)
					break
				}
				fmt.Fprintf(&b, " same => n,GotoIf($[${REGEX(\"^%s\" ${RATENUM})}]?rul%dc%d,1)\n", pre, n, k+1)
			}
			for k, order := range orders {
				fmt.Fprintf(&b, "exten => rul%dc%d,1,NoOp(Rule %s: carriers by cost for rate prefix \"%s\")\n", n, k+1, oneLine(r.Name), prefixes[k])
				if !carrierChain(&b, n, order) {
					b.WriteString(" same => n,Hangup(34)\n")
					continue
				}
				b.WriteString(" same => n(done),Hangup(${IF($[0${HANGUPCAUSE} > 0]?${HANGUPCAUSE}:34)})\n")
			}
			continue
		}
		if !carrierChain(&b, n, p.orderCarriers(r, "")) {
			fmt.Fprintf(&b, " same => n,Log(WARNING,Rule %s has no enabled carrier)\n same => n,Hangup(34)\n", oneLine(r.Name))
			continue
		}
		b.WriteString(" same => n(done),Hangup(${IF($[0${HANGUPCAUSE} > 0]?${HANGUPCAUSE}:34)})\n")
	}
	return b.String()
}

// failoverContext is the subroutine between two carriers of a rule: it
// returns 1 when the next carrier should be tried.
const failoverContext = `
; Between two carriers of a rule: return 1 to try the next one. ARG1 is the
; rule's number. LIMIT is set by a carrier subroutine that is at its channel
; limit. The SIP response of the failed carrier is the technology cause of
; its channel (the text "SIP 503 Service Unavailable").
[easyims-failover]
exten => s,1,GotoIf($["${LIMIT}" = "1"]?limit)
 same => n,GotoIf($["${FOU_${ARG1}}" = "1" & ("${DIALSTATUS}" = "CHANUNAVAIL" | "${DIALSTATUS}" = "CONGESTION")]?yes)
 same => n,GotoIf($["${FOC_${ARG1}}" = ""]?no)
 same => n,Set(K=${HANGUPCAUSE_KEYS()})
 same => n,GotoIf($["${K}" = ""]?no)
 same => n,Set(SC=${HANGUPCAUSE(${CUT(K,\,,1)},tech)})
 same => n,Log(NOTICE,Carrier answered ${SC} (dial status ${DIALSTATUS}): failover codes ${FOC_${ARG1}})
 same => n,GotoIf($["${SC}" != "" & ${REGEX("^SIP (${FOC_${ARG1}})( .*)?$" ${SC})} = 1]?yes)
 same => n(no),Return(0)
 same => n(yes),Return(1)
 same => n(limit),Return(${FOL_${ARG1}})
`

// carrierSubRules is the outbound subroutine of a carrier on a site that
// uses rules: like the original, and it marks a channel-limit refusal.
func carrierSubRules(n NumberingPlan, c Carrier) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n[easyims-out-%[1]s]\nexten => s,1,Set(GROUP(pstn)=%[1]s)\n same => n,Set(CDR(carrier)="+cdrCarrier(c)+")\n same => n,Set(LIMIT=0)\n", c.ID)
	if c.MaxChannels > 0 {
		fmt.Fprintf(&b, " same => n,GotoIf($[${GROUP_COUNT(%s@pstn)} > %d]?full)\n", c.ID, c.MaxChannels)
	}
	if c.isPBX() {
		// A PBX is sent the digits as they are (an extension), and sees the
		// subscriber's short extension as caller ID when it has one, unless
		// a rule set the caller ID.
		fmt.Fprintf(&b, ` same => n,Set(DN=%s${NUM})
 same => n,Set(CALLERID(num)=%s)
 same => n,ExecIf($["${CLISET}" = "" & "${PEXT_${MSISDN}}" != ""]?Set(CALLERID(num)=${PEXT_${MSISDN}}))
 same => n,Log(NOTICE,Calling PBX ${DN} on %s for ${MSISDN} as ${CALLERID(num)})
 same => n,Dial(PJSIP/${DN}@carrier-%s,180)
`, c.TechPrefix, formatExpr(n, "CLI", c.Egress), c.ID, c.ID)
	} else {
		fmt.Fprintf(&b, ` same => n,Set(DN=%s%s)
 same => n,Set(CALLERID(num)=%s)
 same => n,Log(NOTICE,Calling ${DN} on carrier %s for ${MSISDN} as ${CALLERID(num)})
 same => n,Dial(PJSIP/${DN}@carrier-%s,180)
`, c.TechPrefix, formatExpr(n, "NUM", c.Egress), formatExpr(n, "CLI", c.Egress), c.ID, c.ID)
	}
	fmt.Fprintf(&b, ` same => n,Return()
 same => n(full),Log(WARNING,Carrier %s is at its limit of %d calls)
 same => n,Set(LIMIT=1)
 same => n,Set(DIALSTATUS=CONGESTION)
 same => n,Return()
`, c.ID, c.MaxChannels)
	return b.String()
}

// pbxInbound is the context for calls from a PBX trunk: to a subscriber by
// MSISDN, DID or short extension, never to a carrier or back to a PBX. The
// caller keeps its extension as caller ID when it is in the PBX's range.
func pbxInbound(p PSTN, c Carrier) string {
	var alt []string
	for _, e := range c.Extensions {
		alt = append(alt, strings.TrimSuffix(strings.TrimPrefix(extensionRegex(e), "^"), "$"))
	}
	own := "^(" + strings.Join(alt, "|") + ")$"
	return fmt.Sprintf(`
; PBX %[2]s: calls reach subscribers only, by short extension, DID or MSISDN.
[from-carrier-%[1]s]
exten => _[+0-9].,1,Set(CARRIER=%[1]s)
 same => n,Set(CDR(carrier)=`+cdrCarrier(c)+`)
 same => n,Set(T=${EXT_${EXTEN}})
 same => n,GotoIf($["${T}" != ""]?go)
 same => n,Gosub(easyims-norm,s,1(${EXTEN}))
 same => n,Set(NUM=${GOSUB_RETVAL})
 same => n,GotoIf($[${REGEX("%[3]s" ${NUM})}]?loop)
 same => n,Set(T=${IF($["${DID_${NUM}}" != ""]?${DID_${NUM}}:${NUM})})
 same => n(go),GotoIf($[${REGEX("%[3]s" ${CALLERID(num)})}]?keep)
 same => n,Gosub(easyims-norm,s,1(${CALLERID(num)}))
 same => n,ExecIf($["${GOSUB_RETVAL}" != "" & "${FILTER(0123456789,${GOSUB_RETVAL})}" = "${GOSUB_RETVAL}"]?Set(CALLERID(num)=+${GOSUB_RETVAL}))
 same => n(keep),Log(NOTICE,Call from PBX %[1]s caller ${CALLERID(num)} to subscriber ${T})
 same => n,Dial(PJSIP/ims/sip:${T}@${DOMAIN},120)
 same => n,Hangup(${IF($[0${HANGUPCAUSE} > 0]?${HANGUPCAUSE}:34)})
 same => n(loop),Log(WARNING,PBX %[1]s called its own extension ${NUM}: refused)
 same => n,Hangup(1)
`, c.ID, oneLine(c.Name), own)
}

// cdrCarrier is what the gateway's CDR names the link: a PBX is "pbx:" and
// its id, so the call records can tell a PBX call from a carrier call
// (ADR-0036); a carrier is just its id.
func cdrCarrier(c Carrier) string {
	if c.isPBX() {
		return "pbx:" + c.ID
	}
	return c.ID
}
