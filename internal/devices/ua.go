// Package devices names the phone behind a SIP registration: vendor, model
// and operating system, read from the User-Agent of its REGISTER, and keeps
// the last device seen for each subscriber identity so the GUI can show it
// when the phone is not registered.
//
// Only the User-Agent is used. A model database keyed by the IMEI's TAC (the
// +sip.instance of the Contact) is not included: no TAC list that may be
// bundled offline was verified, so a phone whose User-Agent names no model
// shows the User-Agent's own words.
package devices

import (
	"regexp"
	"strings"
)

// Info is what a User-Agent says about the device.
type Info struct {
	Vendor string `json:"vendor,omitempty" required:"false" doc:"The maker, or the app's name for a softphone; empty when not recognised"`
	Model  string `json:"model,omitempty" required:"false" doc:"The model (name and code when known); empty when the User-Agent names none"`
	OS     string `json:"os,omitempty" required:"false" doc:"The operating system and version when the User-Agent gives them"`
	Label  string `json:"label" doc:"Vendor, model and OS in one line; the (clipped) User-Agent when nothing was recognised"`
	// Recognised is true when a vendor or model was read from the User-Agent.
	Recognised bool `json:"recognised" doc:"True when a vendor or model was read from the User-Agent"`
}

type rule struct {
	re     *regexp.Regexp
	vendor string
	// model builds the model from the match (group 1 onwards); nil: none.
	model func(g string) string
}

func lit(s string) func(string) string { return func(string) string { return s } }
func same(g string) string             { return g }

var (
	osAndroid = regexp.MustCompile(`(?i)\bAndroid[ /_-]?(\d+(?:\.\d+)*)`)
	osIOS     = regexp.MustCompile(`(?i)\biOS[ /_-]?(\d+(?:[._]\d+)*)`)
	samsungSM = regexp.MustCompile(`(?i)\b(SM-[A-Z]\d{3,4}[A-Z0-9]{0,3})\b`)
)

// samsungNames maps the family part of a Samsung model code (SM-S921B ->
// "S921") to its marketing name. Only widely seen models are listed; others
// show the code.
var samsungNames = map[string]string{
	"S901": "Galaxy S22", "S906": "Galaxy S22+", "S908": "Galaxy S22 Ultra",
	"S911": "Galaxy S23", "S916": "Galaxy S23+", "S918": "Galaxy S23 Ultra", "S711": "Galaxy S23 FE",
	"S921": "Galaxy S24", "S926": "Galaxy S24+", "S928": "Galaxy S24 Ultra", "S721": "Galaxy S24 FE",
	"S931": "Galaxy S25", "S936": "Galaxy S25+", "S938": "Galaxy S25 Ultra",
	"G991": "Galaxy S21", "G996": "Galaxy S21+", "G998": "Galaxy S21 Ultra",
	"G973": "Galaxy S10", "G975": "Galaxy S10+", "G960": "Galaxy S9", "G965": "Galaxy S9+",
	"F711": "Galaxy Z Flip3", "F721": "Galaxy Z Flip4", "F731": "Galaxy Z Flip5", "F741": "Galaxy Z Flip6",
	"F926": "Galaxy Z Fold3", "F936": "Galaxy Z Fold4", "F946": "Galaxy Z Fold5", "F956": "Galaxy Z Fold6",
	"A546": "Galaxy A54", "A556": "Galaxy A55", "A536": "Galaxy A53", "A346": "Galaxy A34", "A356": "Galaxy A35",
	"A145": "Galaxy A14", "A155": "Galaxy A15", "A256": "Galaxy A25", "A526": "Galaxy A52", "A515": "Galaxy A51",
}

var rules = []rule{
	{regexp.MustCompile(`(?i)\bPixel[ _-]?(\d+(?:[ _-]?(?:Pro(?:[ _-]?XL|[ _-]?Fold)?|XL|a))?)`), "Google", func(g string) string {
		return "Pixel " + strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(g))
	}},
	{regexp.MustCompile(`(?i)\biPad(\d+,\d+)?`), "Apple", func(g string) string {
		if g != "" {
			return "iPad (iPad" + g + ")"
		}
		return "iPad"
	}},
	{regexp.MustCompile(`(?i)\biPhone(\d+,\d+)?`), "Apple", func(g string) string {
		if g != "" {
			return "iPhone (iPhone" + g + ")"
		}
		return "iPhone"
	}},
	{regexp.MustCompile(`(?i)\bmotorola[ _-]?([\w]+(?: [\w]+)?)`), "Motorola", same},
	{regexp.MustCompile(`(?i)\bOnePlus[ _-]?([A-Z0-9]{4,8})?`), "OnePlus", same},
	{regexp.MustCompile(`(?i)\b(?:Xiaomi|Redmi|POCO)[ _-]?([\w-]*)`), "Xiaomi", same},
	{regexp.MustCompile(`(?i)\b(?:HUAWEI|HONOR)[ _-]?([\w-]*)`), "Huawei", same},
	{regexp.MustCompile(`(?i)\bXperia[ _-]?([\w]*)`), "Sony", func(g string) string { return strings.TrimSpace("Xperia " + g) }},
	{regexp.MustCompile(`(?i)\bOPPO[ _-]?([A-Z0-9]*)`), "OPPO", same},
	{regexp.MustCompile(`(?i)\bvivo[ _-]?([A-Z0-9]*)`), "vivo", same},
	{regexp.MustCompile(`(?i)\bNokia[ _-]?([A-Z0-9.]*)`), "Nokia", same},
	{regexp.MustCompile(`(?i)\bFRITZ!?Box[ _-]?(\w*)`), "AVM", func(g string) string { return strings.TrimSpace("FRITZ!Box " + g) }},
	{regexp.MustCompile(`(?i)\bEasyIMS-TestPhone`), "EasyIMS", lit("Test phone")},
	{regexp.MustCompile(`(?i)\bLinphone`), "Linphone", nil},
	{regexp.MustCompile(`(?i)\bZoiper`), "Zoiper", nil},
	{regexp.MustCompile(`(?i)\bMicroSIP`), "MicroSIP", nil},
	{regexp.MustCompile(`(?i)\bsipp\b`), "SIPp", nil},
}

// Parse names the device behind a User-Agent. An empty User-Agent gives an
// empty Info (Label empty).
func Parse(ua string) Info {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return Info{}
	}
	var in Info
	if sm := samsungSM.FindStringSubmatch(ua); sm != nil {
		code := strings.ToUpper(sm[1])
		in.Vendor, in.Model = "Samsung", code
		if len(code) >= 7 {
			if n, ok := samsungNames[code[3:7]]; ok {
				in.Model = n + " (" + code + ")"
			}
		}
	} else if regexp.MustCompile(`(?i)\bSamsung\b`).MatchString(ua) {
		in.Vendor = "Samsung"
	} else {
		for _, r := range rules {
			m := r.re.FindStringSubmatch(ua)
			if m == nil {
				continue
			}
			in.Vendor = r.vendor
			if r.model != nil {
				g := ""
				if len(m) > 1 {
					g = m[1]
				}
				in.Model = strings.TrimSpace(r.model(g))
			}
			break
		}
	}
	if m := osAndroid.FindStringSubmatch(ua); m != nil {
		in.OS = "Android " + m[1]
	} else if m := osIOS.FindStringSubmatch(ua); m != nil {
		in.OS = "iOS " + strings.ReplaceAll(m[1], "_", ".")
	}
	in.Recognised = in.Vendor != "" || in.Model != ""
	if !in.Recognised && in.OS == "" {
		in.Label = clipLabel(ua)
		return in
	}
	var parts []string
	// Apple's and Google's model names already carry the maker.
	if in.Vendor != "" && in.Vendor != "Apple" && in.Vendor != "Google" {
		parts = append(parts, in.Vendor)
	}
	if in.Model != "" {
		parts = append(parts, in.Model)
	}
	if len(parts) == 0 && in.Vendor != "" {
		parts = append(parts, in.Vendor)
	}
	label := strings.Join(parts, " ")
	if in.OS != "" {
		if label != "" {
			label += " · "
		}
		label += in.OS
	}
	in.Label = label
	return in
}

func clipLabel(s string) string {
	if len(s) > 48 {
		return s[:48] + "…"
	}
	return s
}
