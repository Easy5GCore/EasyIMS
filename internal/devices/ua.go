// Package devices names the phone behind a SIP registration: vendor, model
// and operating system, read from the User-Agent of its REGISTER, and keeps
// the last device seen for each subscriber identity so the GUI can show it
// when the phone is not registered.
//
// The model comes from the User-Agent only. A model database keyed by the
// IMEI's TAC is not included: no TAC list that may be bundled offline was
// verified, so a phone whose User-Agent names no model shows the User-Agent's
// own words. The TAC (from the Contact's +sip.instance) is kept beside the
// device and reported to a linked core, which learns TAC to model from it.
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
	// Device is Label without the OS: what every phone of this model is called.
	Device string `json:"device,omitempty" required:"false" doc:"Vendor and model without the OS; empty when nothing was recognised"`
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

// motorolaModel drops an OS word the model's second token may have caught.
func motorolaModel(g string) string {
	f := strings.Fields(g)
	if n := len(f); n > 1 && (strings.EqualFold(f[n-1], "android") || strings.EqualFold(f[n-1], "ios")) {
		f = f[:n-1]
	}
	return strings.Join(f, " ")
}

func lit(s string) func(string) string { return func(string) string { return s } }
func same(g string) string             { return g }

// lb is the start of a token: a word boundary where an underscore also
// counts as a separator (Google_Pixel7_Android 17). It consumes one character,
// so the patterns read their data from the groups only.
const lb = `(?:^|[^A-Za-z0-9])`

var (
	osAndroid   = regexp.MustCompile(`(?i)` + lb + `Android[ /_-]?(\d+(?:\.\d+)*)`)
	osIOS       = regexp.MustCompile(`(?i)` + lb + `iOS[ /_-]?(\d+(?:[._]\d+)*)`)
	samsungWord = regexp.MustCompile(`(?i)` + lb + `Samsung([^A-Za-z0-9]|$)`)
	samsungSM   = regexp.MustCompile(`(?i)` + lb + `(SM-[A-Z]\d{3,4}[A-Z0-9]{0,3})(?:[^A-Za-z0-9]|$)`)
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

// pixelRe reads "Pixel 8 Pro", "Pixel7", "Pixel_9_Pro_XL", "Pixel 7a", "Pixel Fold".
var pixelRe = regexp.MustCompile(`(?i)` + lb + `Pixel[ _-]?(\d+a?(?:[ _-]?(?:Pro(?:[ _-]?(?:XL|Fold))?|XL))?|Fold|Tablet)`)

// pixelModel spells the matched part the way Google does.
func pixelModel(g string) string {
	f := pixelTokens.FindAllString(strings.ToLower(g), -1)
	for i, w := range f {
		switch w {
		case "pro", "fold", "tablet":
			f[i] = strings.ToUpper(w[:1]) + w[1:]
		case "xl":
			f[i] = "XL"
		}
	}
	return "Pixel " + strings.Join(f, " ")
}

var pixelTokens = regexp.MustCompile(`\d+a?|pro|xl|fold|tablet`)

var rules = []rule{
	{pixelRe, "Google", pixelModel},
	{regexp.MustCompile(`(?i)` + lb + `iPad(\d+,\d+)?`), "Apple", func(g string) string {
		if g != "" {
			return "iPad (iPad" + g + ")"
		}
		return "iPad"
	}},
	{regexp.MustCompile(`(?i)` + lb + `iPhone(\d+,\d+)?`), "Apple", func(g string) string {
		if g != "" {
			return "iPhone (iPhone" + g + ")"
		}
		return "iPhone"
	}},
	{regexp.MustCompile(`(?i)` + lb + `motorola[ _-]?([A-Za-z0-9]+(?: [A-Za-z0-9]+)?)`), "Motorola", motorolaModel},
	{regexp.MustCompile(`(?i)` + lb + `OnePlus[ _-]?([A-Z0-9]{4,8})?`), "OnePlus", same},
	{regexp.MustCompile(`(?i)` + lb + `(?:Xiaomi|Redmi|POCO)[ _-]?([A-Za-z0-9-]*)`), "Xiaomi", same},
	{regexp.MustCompile(`(?i)` + lb + `(?:HUAWEI|HONOR)[ _-]?([A-Za-z0-9-]*)`), "Huawei", same},
	{regexp.MustCompile(`(?i)` + lb + `Xperia[ _-]?([A-Za-z0-9]*)`), "Sony", func(g string) string { return strings.TrimSpace("Xperia " + g) }},
	{regexp.MustCompile(`(?i)` + lb + `OPPO[ _-]?([A-Z0-9]*)`), "OPPO", same},
	{regexp.MustCompile(`(?i)` + lb + `vivo[ _-]?([A-Z0-9]*)`), "vivo", same},
	{regexp.MustCompile(`(?i)` + lb + `Nokia[ _-]?([A-Z0-9.]*)`), "Nokia", same},
	{regexp.MustCompile(`(?i)` + lb + `FRITZ!?Box[ _-]?([A-Za-z0-9]*)`), "AVM", func(g string) string { return strings.TrimSpace("FRITZ!Box " + g) }},
	{regexp.MustCompile(`(?i)` + lb + `EasyIMS-TestPhone`), "EasyIMS", lit("Test phone")},
	{regexp.MustCompile(`(?i)` + lb + `Linphone`), "Linphone", nil},
	{regexp.MustCompile(`(?i)` + lb + `Zoiper`), "Zoiper", nil},
	{regexp.MustCompile(`(?i)` + lb + `MicroSIP`), "MicroSIP", nil},
	{regexp.MustCompile(`(?i)` + lb + `sipp\b`), "SIPp", nil},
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
	} else if samsungWord.MatchString(ua) {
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
	// Apple's model names already carry the maker.
	if in.Vendor != "" && in.Vendor != "Apple" {
		parts = append(parts, in.Vendor)
	}
	if in.Model != "" {
		parts = append(parts, in.Model)
	}
	if len(parts) == 0 && in.Vendor != "" {
		parts = append(parts, in.Vendor)
	}
	label := strings.Join(parts, " ")
	if in.Recognised {
		in.Device = label
	}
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
