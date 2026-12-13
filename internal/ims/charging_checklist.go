package ims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Checklist states.
const (
	CheckOK      = "ok"      // verified
	CheckTodo    = "todo"    // verified missing: something to do
	CheckWarn    = "warn"    // works, with a caveat
	CheckManual  = "manual"  // EasyIMS can't verify it: check by hand
	CheckSkipped = "skipped" // doesn't apply to these settings
)

// ChargingCheck is one item of the Charging page's requirements checklist:
// what the charging system (and the packet core) need for EasyIMS's calls
// and SMS to be charged.
type ChargingCheck struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	State string `json:"state" enum:"ok,todo,warn,manual,skipped"`
	// Detail is what was found, in plain words.
	Detail string `json:"detail"`
	// Steps are what to do, in order, when the item isn't ok.
	Steps []string `json:"steps"`
}

// ChargingChecklist is the requirements checklist for the saved settings.
type ChargingChecklist struct {
	CheckedAt time.Time `json:"checked_at"`
	// SigScale says the checks read a SigScale OCS's REST API.
	SigScale bool            `json:"sigscale"`
	Items    []ChargingCheck `json:"items"`
}

// checklistMaxSubscribers bounds the subscribers looked up in the OCS.
const checklistMaxSubscribers = 50

// sigScale is a read-only client of SigScale OCS's REST API (TM Forum
// Open APIs). EasyIMS only reads: it never provisions the OCS.
type sigScale struct {
	base, user, pass string
	http             *http.Client
}

func (c sigScale) get(ctx context.Context, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("SigScale's API isn't answering: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return resp.StatusCode, errors.New("SigScale refused the API user name or password")
	case resp.StatusCode == http.StatusNotFound:
		return resp.StatusCode, nil
	case resp.StatusCode >= 300:
		return resp.StatusCode, fmt.Errorf("SigScale answered HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, fmt.Errorf("SigScale's answer is unreadable: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// sigScaleBucket is a balance bucket: remainedAmount.amount is a number
// or a string with a unit suffix ("300s", "5msg", "1000000b").
type sigScaleBucket struct {
	RemainedAmount struct {
		Units  string          `json:"units"`
		Amount json.RawMessage `json:"amount"`
	} `json:"remainedAmount"`
}

func (b sigScaleBucket) amount() float64 {
	raw := strings.Trim(string(b.RemainedAmount.Amount), `"`)
	for _, suf := range []string{"msg", "s", "b"} {
		raw = strings.TrimSuffix(raw, suf)
	}
	v, _ := strconv.ParseFloat(raw, 64)
	return v
}

// ChargingChecklistFor checks s's requirements. msisdns are the HSS
// subscribers' numbers; addrs are the host's addresses (the OCS must
// accept one of them when no source address is set); secret reads the
// SigScale API password.
func ChargingChecklistFor(ctx context.Context, s Site, msisdns, addrs []string, secret func(name string) (string, error)) *ChargingChecklist {
	s.Normalize()
	out := &ChargingChecklist{CheckedAt: time.Now().UTC(), Items: []ChargingCheck{}}
	add := func(c ChargingCheck) {
		if c.Steps == nil {
			c.Steps = []string{}
		}
		out.Items = append(out.Items, c)
	}
	c := s.Charging
	if !c.Enabled {
		add(ChargingCheck{Key: "enabled", Title: "Online charging is on", State: CheckTodo, Detail: "Online charging is off: calls and SMS aren't charged.",
			Steps: []string{"Turn on online charging, choose the charging server type and add the charging system, then deploy."}})
		return out
	}
	var problems []string
	for _, p := range s.Problems() {
		if strings.HasPrefix(p, "Charging: ") {
			problems = append(problems, strings.TrimPrefix(p, "Charging: "))
		}
	}
	if len(problems) > 0 {
		add(ChargingCheck{Key: "settings", Title: "Settings are complete", State: CheckTodo, Detail: strings.Join(problems, "; "),
			Steps: []string{"Fix the settings listed, then save."}})
	} else {
		add(ChargingCheck{Key: "settings", Title: "Settings are complete", State: CheckOK, Detail: "The charging settings are valid."})
	}

	var sc *sigScale
	if c.Mode == ChargingModeOCS && c.SigScale.URL != "" {
		pass := ""
		if c.SigScale.HasPassword && secret != nil {
			if v, err := secret(SigScaleSecret()); err == nil {
				pass = v
			}
		}
		sc = &sigScale{base: c.SigScale.URL, user: c.SigScale.Username, pass: pass, http: &http.Client{Timeout: 5 * time.Second}}
		out.SigScale = true
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// The Diameter client entry.
	src := s.ChargingSourceIP()
	if c.Mode == ChargingModeCHF {
		add(ChargingCheck{Key: "client", Title: "The CHF accepts EasyIMS", State: CheckManual,
			Detail: "EasyIMS's gateway (easyims-chfgw) calls the CHF over HTTP/2 as NF " + s.ChargingNFInstanceID() + "; the Status tab shows whether the CHF answers.",
			Steps: []string{"If the CHF admits only known NFs or uses OAuth2, register the gateway (NF instance " + s.ChargingNFInstanceID() + ") with the NRF or the CHF, and enter the token endpoint, client id and secret under OAuth2.",
				"With TLS, paste the CA that signed the CHF's certificate under CA certificate."}})
	} else {
		allow := src
		if allow == "" {
			allow = strings.Join(addrs, " or ")
		}
		cc := ChargingCheck{Key: "client", Title: "The OCS lists EasyIMS as a Diameter client", State: CheckManual,
			Detail: "The S-CSCF (scscf." + s.Domain + ") and the SMSC (smsc." + s.Domain + ") connect from " + orUnknownAddr(allow) + " over Diameter (Ro, application 4).",
			Steps: []string{"Add " + orUnknownAddr(allow) + " to the OCS's Diameter clients (SigScale: Clients → Add, protocol DIAMETER).",
				"Run Test connection: a refusal with 3010 means the address isn't listed yet."}}
		if src == "" {
			cc.Steps = append([]string{"Set the source address under OCS peers, so the OCS sees one known address."}, cc.Steps...)
		}
		if sc != nil {
			var clients []struct {
				ID       string `json:"id"`
				Protocol string `json:"protocol"`
			}
			if _, err := sc.get(ctx, "/ocs/v1/client", &clients); err != nil {
				cc.Detail += " Couldn't read SigScale's clients: " + err.Error()
			} else {
				var listed []string
				for _, cl := range clients {
					if strings.EqualFold(cl.Protocol, "diameter") {
						listed = append(listed, cl.ID)
					}
				}
				want := []string{src}
				if src == "" {
					want = addrs
				}
				found := ""
				for _, w := range want {
					if slices.Contains(listed, w) {
						found = w
					}
				}
				if found != "" {
					cc.State, cc.Detail = CheckOK, "SigScale lists "+found+" as a Diameter client."
					cc.Steps = []string{}
				} else {
					cc.State = CheckTodo
					cc.Detail = "SigScale's Diameter clients (" + orNone(listed) + ") don't include " + orUnknownAddr(allow) + "."
				}
			}
		}
		add(cc)
	}

	// Subscribers by identity, and their credit.
	sub := ChargingCheck{Key: "subscribers", Title: "The charging system knows each subscriber", State: CheckManual}
	bal := ChargingCheck{Key: "balance", Title: "Subscribers have a product with credit", State: CheckManual}
	switch c.Identity {
	case "sip":
		sub.Detail = "Subscribers are charged by SIP URI (sip:<number>@" + s.Domain + " or the IMPU the call carries)."
		sub.Steps = []string{"Create a service per subscriber keyed by its SIP URI in the charging system."}
	default:
		sub.Detail = "Subscribers are charged by MSISDN: plain digits, such as 15551230001 (END_USER_E164); an IMSI identity is sent as END_USER_IMSI."
		sub.Steps = []string{"Create a service per subscriber whose id is the MSISDN in digits (SigScale: sub_id_type [msisdn, imsi]; Services → Add, identity = MSISDN), linked to a product."}
	}
	bal.Detail = "Each subscriber's product needs balance in seconds or money for calls"
	if s.ChargingSMS() {
		bal.Detail += ", and messages or money for SMS"
	}
	bal.Detail += "."
	bal.Steps = []string{"Give each product a voice offer (seconds) and, for SMS, a message offer (SigScale: Offers, then Products → Add from the offer).", "Top up the balance (SigScale: Balance → Top-up)."}
	if c.Mode == ChargingModeCHF {
		sub.Detail += " The CHF identifies them by the subscriber id the gateway sends (msisdn-<digits> or imsi-<digits>)."
	}
	if sc != nil && c.Identity != "sip" {
		var nums []string
		for _, m := range msisdns {
			if d := strings.TrimPrefix(m, "+"); d != "" {
				nums = append(nums, d)
			}
		}
		slices.Sort(nums)
		nums = slices.Compact(nums)
		more := 0
		if len(nums) > checklistMaxSubscribers {
			more = len(nums) - checklistMaxSubscribers
			nums = nums[:checklistMaxSubscribers]
		}
		var missing, noCredit, withCredit []string
		var lookErr error
		for _, m := range nums {
			var svc struct {
				Product string `json:"product"`
				State   string `json:"state"`
				Enabled *bool  `json:"isServiceEnabled"`
			}
			code, err := sc.get(ctx, "/serviceInventoryManagement/v2/service/"+url.PathEscape(m), &svc)
			if err != nil {
				lookErr = err
				break
			}
			if code == http.StatusNotFound || svc.Product == "" {
				missing = append(missing, m)
				continue
			}
			var buckets []sigScaleBucket
			if _, err := sc.get(ctx, "/balanceManagement/v1/bucket?product.id="+url.QueryEscape(svc.Product), &buckets); err != nil {
				lookErr = err
				break
			}
			voice, msgs := 0.0, 0.0
			for _, b := range buckets {
				switch b.RemainedAmount.Units {
				case "seconds", "cents":
					voice += b.amount()
				case "messages":
					msgs += b.amount()
				}
				if b.RemainedAmount.Units == "cents" {
					msgs += b.amount()
				}
			}
			if voice <= 0 || (s.ChargingSMS() && msgs <= 0) {
				noCredit = append(noCredit, m)
			} else {
				withCredit = append(withCredit, m)
			}
		}
		switch {
		case lookErr != nil:
			sub.Detail += " Couldn't read SigScale's services: " + lookErr.Error()
		case len(nums) == 0:
			sub.State, sub.Detail = CheckTodo, "The HSS has no subscriber with an MSISDN: add MSISDNs, which the charging system identifies subscribers by."
		default:
			tail := ""
			if more > 0 {
				tail = fmt.Sprintf(" (the first %d of %d checked)", checklistMaxSubscribers, len(nums)+more)
			}
			if len(missing) == 0 {
				sub.State, sub.Detail, sub.Steps = CheckOK, fmt.Sprintf("SigScale has a service for each of the %d MSISDNs in the HSS%s.", len(nums), tail), []string{}
			} else {
				sub.State, sub.Detail = CheckTodo, fmt.Sprintf("SigScale has no service for %d of %d MSISDNs%s: %s.", len(missing), len(nums), tail, listSome(missing))
			}
			if len(noCredit) == 0 && len(withCredit) > 0 {
				bal.State, bal.Detail, bal.Steps = CheckOK, fmt.Sprintf("All %d subscribers with a service have credit.", len(withCredit)), []string{}
			} else if len(noCredit) > 0 {
				bal.State, bal.Detail = CheckTodo, fmt.Sprintf("%d subscribers have no credit left%s: %s. Their calls get the out-of-credit announcement.", len(noCredit), smsWord(s), listSome(noCredit))
			}
		}
	}
	add(sub)
	add(bal)

	// Exemptions and the rating of dialled numbers.
	add(ChargingCheck{Key: "rating", Title: "The charging system rates the numbers subscribers dial", State: CheckManual,
		Detail: "The CCR carries the dialled number, normalised to E.164 digits, as Called-Party-Address and Application-Provided-Called-Party-Address; emergency numbers and the emergency routing test (999) are never charged" + exemptNote(s) + ".",
		Steps:  []string{"Price calls by destination prefix in the charging system's offers, or one price for all calls."}})

	// Data charging in the packet core (ADR-0031 C9).
	add(ChargingCheck{Key: "gy", Title: "Data charging in Open5GS (Gy) leaves the IMS APN alone", State: CheckManual,
		Detail: "EasyIMS doesn't read or change Open5GS. If the SMF charges data over Gy (smf.yaml ctf.enabled, and a ConnectPeer to the OCS in the SMF's freeDiameter configuration), it charges the IMS APN too, and a subscriber out of data credit loses IMS, emergency calls included.",
		Steps: []string{"Leave Gy off (ctf.enabled: no) if only voice and SMS are charged.",
			"If data is charged: run a second SMF with Gy off for the ims APN, or use an OCS that rates by APN and never refuses the ims APN."}})
	return out
}

func orUnknownAddr(a string) string {
	if a == "" {
		return "this host's address"
	}
	return a
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

func listSome(l []string) string {
	if len(l) > 10 {
		return strings.Join(l[:10], ", ") + fmt.Sprintf(" and %d more", len(l)-10)
	}
	return strings.Join(l, ", ")
}

func smsWord(s Site) string {
	if s.ChargingSMS() {
		return " for calls or SMS"
	}
	return ""
}

func exemptNote(s Site) string {
	if s.Charging.Scope.ExemptShortCodes && s.PSTN.Enabled {
		return ", nor are the PSTN gateway's short codes"
	}
	return ""
}

// ChargingChecklist checks the saved (draft) settings' requirements.
func (p *Provisioner) ChargingChecklist(ctx context.Context, msisdns, addrs []string) (*ChargingChecklist, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	get := func(name string) (string, error) {
		if p.secrets == nil {
			return "", errors.New("no secret store")
		}
		return p.secrets.Get(ctx, name)
	}
	return ChargingChecklistFor(ctx, st.Site, msisdns, addrs, get), nil
}
