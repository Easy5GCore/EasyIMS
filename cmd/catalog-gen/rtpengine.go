package main

import (
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"

	"github.com/paulmataruso/easyims/internal/catalog"
)

// rtpengine options that only make sense on the command line.
var rtpengineCLIOnly = map[string]bool{
	"help": true, "version": true, "codecs": true, "config-file": true, "config-section": true,
	"nftables-start": true, "nftables-stop": true, "nftables-status": true,
}

// rtpengineDocTypos maps misspelled option names in docs/rtpengine.md to the
// names the daemon accepts (checked against its option tables).
var rtpengineDocTypos = map[string]string{
	"log-facilty":      "log-facility",
	"log-facilty-cdr":  "log-facility-cdr",
	"log-facilty-rtcp": "log-facility-rtcp",
	"log-facilty-dtmf": "log-facility-dtmf",
}

func buildRtpengine(f *fetcher) (*catalog.DataFile, error) {
	files := []string{"docs/rtpengine.md", "daemon/main.c", "lib/auxlib.c", "daemon/private/loglevels.h"}
	src := map[string]string{}
	var sources []string
	for _, p := range files {
		b, err := f.get(rtpengineRaw + p)
		if err != nil {
			return nil, err
		}
		src[p] = string(b)
		sources = append(sources, rtpengineRaw+p)
	}
	opts := rtpengineOptionTable(src["daemon/main.c"] + "\n" + src["lib/auxlib.c"])
	subsystems := rtpengineSubsystems(src["daemon/private/loglevels.h"])
	entries := rtpengineDocs(src["docs/rtpengine.md"], opts, subsystems)
	documented := map[string]bool{}
	for _, e := range entries {
		documented[e.Name] = true
	}
	// Options the daemon accepts that the manual doesn't describe.
	names := make([]string, 0, len(opts))
	for n := range opts {
		names = append(names, n)
	}
	sort.Strings(names)
	undocumented := 0
	for _, n := range names {
		o := opts[n]
		if documented[n] || rtpengineCLIOnly[n] || strings.HasPrefix(n, "log-level-") {
			continue
		}
		e := rtpEntry(n)
		e.Type = o.typ
		e.Multi = o.multi
		e.Description = o.help + "."
		if o.arg != "" {
			e.Description += " Argument: " + o.arg + "."
		}
		e.Description += " (Not described in the rtpengine manual; text from the daemon's --help.)"
		e.Unit = rtpUnit(o.arg, o.help)
		e.URL = "https://github.com/sipwise/rtpengine/blob/" + rtpengineTag + "/" + o.file
		entries = append(entries, e)
		undocumented++
	}
	log.Printf("rtpengine: %d documented options, %d from the source only", len(entries)-undocumented, undocumented)
	return &catalog.DataFile{Project: "rtpengine", Version: strings.TrimPrefix(rtpengineTag, "mr"), Sources: sources, Entries: entries}, nil
}

type gOption struct {
	typ   string
	multi bool
	help  string
	arg   string
	file  string
}

var gOptRe = regexp.MustCompile(`\{\s*"([a-z0-9-]+)"\s*(?:#\s*\w+\s*)?,\s*(?:'.'|0)\s*,\s*[^,]+,\s*(G_OPTION_ARG_[A-Z0-9_]+)\s*,\s*[^,]+,\s*"((?:[^"\\]|\\.)*)"\s*,\s*(NULL|"(?:[^"\\]|\\.)*")\s*\}`)

// rtpengineOptionTable reads the GOptionEntry tables of the daemon.
func rtpengineOptionTable(c string) map[string]gOption {
	out := map[string]gOption{}
	for _, m := range gOptRe.FindAllStringSubmatch(c, -1) {
		o := gOption{help: m[3], arg: strings.Trim(m[4], `"`), file: "daemon/main.c"}
		if m[4] == "NULL" {
			o.arg = ""
		}
		switch m[2] {
		case "G_OPTION_ARG_NONE":
			o.typ = catalog.TypeBool
		case "G_OPTION_ARG_INT", "G_OPTION_ARG_INT64":
			o.typ = catalog.TypeInt
		case "G_OPTION_ARG_DOUBLE":
			o.typ = catalog.TypeFloat
		case "G_OPTION_ARG_STRING_ARRAY", "G_OPTION_ARG_FILENAME_ARRAY":
			o.typ, o.multi = catalog.TypeList, true
		default:
			o.typ = catalog.TypeString
		}
		if _, dup := out[m[1]]; !dup {
			out[m[1]] = o
		}
	}
	return out
}

var llRe = regexp.MustCompile(`ll\((\w+),\s*"([^"]*)"\)`)

func rtpengineSubsystems(h string) [][2]string {
	var out [][2]string
	for _, m := range llRe.FindAllStringSubmatch(h, -1) {
		out = append(out, [2]string{m[1], m[2]})
	}
	return out
}

func rtpEntry(name string) catalog.Entry {
	return catalog.Entry{
		Key: "ini:rtpengine." + name, Kind: "ini", Section: "rtpengine", Group: rtpGroup(name), Name: name,
		Impact: catalog.ImpactRestart, Source: "rtpengine " + strings.TrimPrefix(rtpengineTag, "mr") + " manual",
		Secret: secretName(name),
	}
}

// rtpGroup groups options by their leading word when several share it.
func rtpGroup(name string) string {
	groups := []struct{ prefix, group string }{
		{"log-", "Logging"}, {"dtmf-", "Logging"}, {"redis", "Redis"}, {"subscribe-keyspace", "Redis"}, {"active-switchover", "Redis"},
		{"mqtt-", "MQTT"}, {"homer", "Homer / HEP"}, {"graphite", "Graphite"}, {"nftables-", "Kernel forwarding"},
		{"iptables-", "Kernel forwarding"}, {"table", "Kernel forwarding"}, {"recording-", "Recording"}, {"record-", "Recording"},
		{"dtls-", "DTLS / SRTP"}, {"debug-srtp", "DTLS / SRTP"}, {"listen-", "Control interfaces"}, {"http", "Control interfaces"},
		{"https-", "Control interfaces"}, {"ng-client-", "Control interfaces"}, {"xmlrpc-", "Control interfaces"}, {"b2b-url", "Control interfaces"},
		{"control-", "Control interfaces"}, {"janus-", "Control interfaces"},
		{"moh-", "Media player"}, {"player-", "Media player"}, {"kernel-player", "Media player"}, {"preload-", "Media player"},
		{"media-files-", "Media player"}, {"db-media-", "Media player"}, {"db-cache-", "Media player"}, {"cache-media-", "Media player"},
		{"expiry-timer", "Media player"}, {"audio-", "Media player"}, {"mysql-", "Media player"},
		{"dtx-", "Transcoding"}, {"max-dtx", "Transcoding"}, {"amr-dtx", "Transcoding"}, {"evs-", "Transcoding"}, {"codec-", "Transcoding"},
		{"silence-detect", "Transcoding"}, {"cn-payload", "Transcoding"}, {"transcode-config", "Transcoding"},
		{"max-", "Limits"}, {"timeout", "Timeouts"}, {"silent-timeout", "Timeouts"}, {"final-timeout", "Timeouts"}, {"offer-timeout", "Timeouts"},
		{"delete-delay", "Timeouts"}, {"num-threads", "Threads"}, {"media-num-threads", "Threads"}, {"thread-stack", "Threads"},
		{"poller-", "Threads"}, {"io-uring", "Threads"}, {"scheduling", "Threads"}, {"priority", "Threads"}, {"idle-", "Threads"},
		{"socket-cpu-affinity", "Threads"}, {"timer-accuracy", "Threads"}, {"vsc-", "Voice service codes"},
		{"interface", "Interfaces and ports"}, {"port-", "Interfaces and ports"}, {"tos", "Interfaces and ports"},
		{"save-interface-ports", "Interfaces and ports"}, {"templates", "Signalling"}, {"sip-source", "Signalling"},
		{"endpoint-learning", "Signalling"}, {"reject-invalid-sdp", "Signalling"}, {"software-id", "Signalling"},
		{"mos", "Statistics"}, {"measure-rtp", "Statistics"}, {"rtcp-interval", "Statistics"},
		{"jitter-buffer", "Jitter buffer"}, {"jb-", "Jitter buffer"},
	}
	for _, g := range groups {
		if strings.HasPrefix(name, g.prefix) {
			return g.group
		}
	}
	return "General"
}

var (
	rtpOptLineRe = regexp.MustCompile(`^- __(?:-[A-Za-z]__, __)?\\-\\-?([a-z0-9][a-z0-9-]*)(.*)$`)
	rtpEnumRe    = regexp.MustCompile(`^=([A-Za-z0-9.,_]+)__((?:\\?\|__[A-Za-z0-9.,_]+__)+)`)
	rtpArgRe     = regexp.MustCompile(`^=__\*?([^*]*)\*?`)
	rtpDefRe     = regexp.MustCompile(`(?i)\b(?:defaults? to|the default (?:value )?is|default value is|default is|is the default|by default)\b`)
)

// rtpengineDocs parses the OPTIONS section of the manual.
func rtpengineDocs(md string, opts map[string]gOption, subsystems [][2]string) []catalog.Entry {
	lines := strings.Split(md, "\n")
	start, end := -1, len(lines)
	for i, l := range lines {
		if strings.HasPrefix(l, "## OPTIONS") {
			start = i
		} else if start >= 0 && strings.HasPrefix(l, "## ") {
			end = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	type head struct {
		name, rest string
		line       int
	}
	var out []catalog.Entry
	var heads []head
	var body []string
	flush := func() {
		if len(heads) == 0 {
			return
		}
		desc := rtpPlain(strings.Join(body, "\n"))
		for idx, h := range heads {
			name := h.name
			if fixed, ok := rtpengineDocTypos[name]; ok {
				name = fixed
			}
			if rtpengineCLIOnly[name] {
				continue
			}
			if name == "log-level-" {
				for _, ss := range subsystems {
					e := rtpEntry("log-level-" + ss[0])
					e.Type = catalog.TypeInt
					e.Values = []string{"0", "1", "2", "3", "4", "5", "6", "7"}
					e.Description = "Log level for: " + ss[1] + ".\n\n" + desc
					if ss[0] == "internals" {
						e.DefaultText = "disabled"
					} else {
						e.DefaultText = "the value of log-level"
					}
					e.URL = rtpURL(h.line)
					out = append(out, e)
				}
				continue
			}
			e := rtpEntry(name)
			e.URL = rtpURL(h.line)
			e.Description = desc
			arg := ""
			if m := rtpEnumRe.FindStringSubmatch(h.rest); m != nil {
				vals := []string{m[1]}
				for _, v := range strings.Split(m[2], "|") {
					v = strings.Trim(v, `_\`)
					if v != "" && v != "..." {
						vals = append(vals, v)
					}
				}
				e.Type, e.Values = catalog.TypeEnum, vals
				if strings.Contains(h.rest, "...") {
					e.Type, e.Values = catalog.TypeString, nil // open-ended (e.g. syslog facilities)
				}
			} else if m := rtpArgRe.FindStringSubmatch(h.rest); m != nil {
				arg = rtpPlain(m[1])
			}
			if o, ok := opts[name]; ok {
				if e.Type == "" {
					e.Type = o.typ
				}
				e.Multi = o.multi
				if arg == "" {
					arg = o.arg
				}
			}
			if e.Type == "" {
				if strings.Contains(h.rest, "=") {
					e.Type = catalog.TypeString
				} else {
					e.Type = catalog.TypeBool
				}
			}
			if e.Type == catalog.TypeString && (arg == "INT" || arg == "SECS" || arg == "SECONDS" || arg == "MILLISECONDS") {
				e.Type = catalog.TypeInt
			}
			if len(heads) == 1 || arg != "INT" {
				e.Unit = rtpUnit(arg, desc)
			}
			if d, text := rtpDefault(desc, idx, len(heads)); text != "" {
				e.Default, e.DefaultText = d, text
			}
			if e.Type == catalog.TypeBool && e.Default != "true" {
				e.Default = "false" // a flag that is absent is off
			}
			if e.Multi && !strings.Contains(desc, "semicolon") {
				e.Description += "\n\nIn the config file, give several values separated by semicolons."
			}
			out = append(out, e)
		}
		heads, body = nil, nil
	}
	for i := start + 1; i < end; i++ {
		l := lines[i]
		if m := rtpOptLineRe.FindStringSubmatch(l); m != nil {
			if len(body) > 0 && strings.TrimSpace(strings.Join(body, "")) != "" {
				flush()
			}
			name := m[1]
			rest := m[2]
			if strings.HasPrefix(rest, "__*") {
				// "--log-level-__*subsystem*=*INT*"
				heads = append(heads, head{name: name, rest: rest, line: i + 1})
				continue
			}
			heads = append(heads, head{name: name, rest: rest, line: i + 1})
			continue
		}
		if len(heads) > 0 {
			body = append(body, l)
		}
	}
	flush()
	return out
}

func rtpURL(line int) string {
	return fmt.Sprintf("https://github.com/sipwise/rtpengine/blob/%s/docs/rtpengine.md?plain=1#L%d", rtpengineTag, line)
}

var (
	rtpEscRe    = regexp.MustCompile(`\\([\\\-_*\[\]|.()#])`)
	rtpEmRe     = regexp.MustCompile(`__([^_]+?)__|\*([^*]+?)\*`)
	rtpLinkRe   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	rtpCodeRe   = regexp.MustCompile("`([^`]*)`")
	rtpBulletRe = regexp.MustCompile(`^\s*[-*] `)
)

// rtpPlain turns the manual's markdown into plain paragraphs.
func rtpPlain(s string) string {
	var paras []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			paras = append(paras, strings.Join(cur, " "))
			cur = nil
		}
	}
	inCode := false
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inCode = !inCode
			flush()
			continue
		}
		if inCode {
			paras = append(paras, "    "+t)
			continue
		}
		if t == "" {
			flush()
			continue
		}
		if rtpBulletRe.MatchString(t) {
			flush()
			t = "- " + strings.TrimSpace(t[2:])
		}
		cur = append(cur, t)
	}
	flush()
	for i, p := range paras {
		p = rtpLinkRe.ReplaceAllString(p, "$1")
		p = rtpCodeRe.ReplaceAllString(p, "$1")
		for j := 0; j < 2; j++ {
			p = rtpEmRe.ReplaceAllString(p, "$1$2")
		}
		p = rtpEscRe.ReplaceAllString(p, "$1")
		if !strings.HasPrefix(p, "    ") {
			p = collapse(p)
		}
		paras[i] = p
	}
	// Join code lines into blocks.
	var merged []string
	for _, p := range paras {
		if strings.HasPrefix(p, "    ") && len(merged) > 0 && strings.HasPrefix(merged[len(merged)-1], "    ") {
			merged[len(merged)-1] += "\n" + p
			continue
		}
		merged = append(merged, p)
	}
	return strings.Join(merged, "\n\n")
}

// rtpDefault finds the default in the description; idx/n select the value
// for headings that share one description ("Default to 30000 and 40000
// respectively").
func rtpDefault(desc string, idx, n int) (string, string) {
	if n > 1 {
		// "The timeout ... defaults to 50. The number of retries ... defaults to 5."
		if all := rtpDefRe.FindAllStringIndex(desc, -1); len(all) == n {
			text := sentence(strings.TrimSpace(desc[all[idx][1]:]))
			if v := defaultValue(text); v != "" {
				return v, text
			}
		}
	}
	for _, p := range strings.Split(desc, "\n\n") {
		loc := rtpDefRe.FindStringIndex(p)
		if loc == nil {
			continue
		}
		lead := strings.ToLower(p[loc[0]:loc[1]])
		if lead == "is the default" {
			// "X is the default": take the subject before it.
			before := strings.TrimSpace(p[:loc[0]])
			if i := strings.LastIndexAny(before, ".;:"); i >= 0 {
				before = strings.TrimSpace(before[i+1:])
			}
			if f := strings.Fields(before); len(f) > 0 && len(f) <= 2 {
				v := strings.Trim(f[len(f)-1], `"',()`)
				return v, v
			}
			continue
		}
		text := sentence(strings.TrimSpace(p[loc[1]:]))
		if text == "" || lead == "by default" {
			continue
		}
		if n > 1 && strings.Contains(text, "respectively") {
			vals := regexp.MustCompile(`-?\d+(?:\.\d+)?`).FindAllString(text, -1)
			if len(vals) == n {
				return vals[idx], vals[idx]
			}
		}
		v := defaultValue(text)
		if n > 1 && idx > 0 && v != "" && !strings.Contains(text, "respectively") {
			// A shared description's default usually applies to all.
			return v, text
		}
		if strings.EqualFold(v, "zero") || strings.HasPrefix(strings.ToLower(text), "zero") {
			v = "0"
		}
		return v, text
	}
	return "", ""
}

func rtpUnit(arg, desc string) string {
	switch strings.ToUpper(arg) {
	case "SECS", "SECONDS":
		return "s"
	case "MILLISECONDS":
		return "ms"
	}
	return unitOf("", desc)
}
