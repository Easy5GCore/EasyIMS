// Package mm1 is easyims-mm1, the MMS phone gateway (MM1) of EasyIMS's MMS service
// (ADR-0030 decision 3). Phones send and fetch multimedia messages over
// HTTP on their data APN/DNN; easyims-mm1 owns that public listener and
// forwards to the MMSC (VectorCore MMSC) on loopback. On the way it
//
//   - deletes every sender identity header the client sent, then sets
//     X-MSISDN from the site's identity mode: a per-subscriber token in
//     the MMSC URL (/mms/<token>), the phone's static UE address, or a
//     header an enriching proxy or UPF set (trusted only from listed
//     addresses);
//   - refuses a message whose sender it can't identify, or that goes to a
//     number that is not a subscriber here, with an m-send-conf error;
//   - applies per-sender rate and size limits and a recipient limit;
//   - logs every request (never the token) and counts them for the
//     status page and Prometheus.
//
// EasyIMS renders the configuration into /etc/easyims-mm1/mm1.yaml.
package mm1

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/goccy/go-yaml"
)

// Identity modes.
const (
	ModeToken         = "token"
	ModeStaticIP      = "static_ip"
	ModeTrustedHeader = "trusted_header"
)

// Config is easyims-mm1's configuration file.
type Config struct {
	// Listen are the public MM1 addresses (host:port), facing the UEs.
	Listen []string `yaml:"listen"`
	// Upstream is the MMSC's MM1 listener on loopback.
	Upstream string `yaml:"upstream"`
	// Control is the loopback status and metrics listener (host:port).
	Control  string   `yaml:"control"`
	Identity Identity `yaml:"identity"`
	// Database is the "mms" MariaDB database with the phones table.
	Database  Database  `yaml:"database"`
	Numbering Numbering `yaml:"numbering"`
	Limits    Limits    `yaml:"limits"`
	Log       Log       `yaml:"log"`
}

// Identity is how the sender of a message is known.
type Identity struct {
	// Mode is token, static_ip or trusted_header.
	Mode string `yaml:"mode"`
	// TrustedProxies are the addresses or prefixes whose Header is kept
	// (trusted_header mode).
	TrustedProxies []string `yaml:"trusted_proxies"`
	// Header names the header that carries the sender's number in
	// trusted_header mode.
	Header string `yaml:"header"`
}

// Database is where the phones table is.
type Database struct {
	Address  string `yaml:"address"`
	Password string `yaml:"password"`
}

// Numbering turns the numbers phones write into international digits
// (the PSTN numbering plan, ADR-0025).
type Numbering struct {
	CountryCode    string `yaml:"country_code"`
	NationalLength int    `yaml:"national_length"`
	TrunkPrefix    string `yaml:"trunk_prefix"`
	IntlPrefix     string `yaml:"intl_prefix"`
}

// Limits are the per-sender limits.
type Limits struct {
	// MaxMessageBytes is the largest message a phone may send.
	MaxMessageBytes int64 `yaml:"max_message_bytes"`
	// MessagesPerHour is how many messages one sender may send in an hour.
	MessagesPerHour int `yaml:"messages_per_hour"`
	// MaxRecipients is the most recipients (To, Cc and Bcc) of a message.
	MaxRecipients int `yaml:"max_recipients"`
}

// Log is the log level.
type Log struct {
	Level string `yaml:"level"`
}

// IdentityHeaders are the sender headers removed from every request
// before the front sets its own X-MSISDN.
var IdentityHeaders = []string{"X-MSISDN", "X-WAP-Network-Client-MSISDN", "X-Nokia-MSISDN", "X-MDN", "X-Up-Calling-Line-ID",
	"X-WAP-Network-Client-IP", "X-Network-Info", "X-Wap-Msisdn", "X-Up-Subno"}

var headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// Parse reads and checks a configuration file.
func Parse(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.UnmarshalWithOptions(b, &c, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Defaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Defaults fills unset values.
func (c *Config) Defaults() {
	if c.Upstream == "" {
		c.Upstream = "http://127.0.0.1:18002"
	}
	if c.Control == "" {
		c.Control = "127.0.0.1:9168"
	}
	if c.Identity.Mode == "" {
		c.Identity.Mode = ModeToken
	}
	if c.Identity.Header == "" {
		c.Identity.Header = "X-MSISDN"
	}
	if c.Database.Address == "" {
		c.Database.Address = "127.0.0.1:3306"
	}
	if c.Limits.MaxMessageBytes == 0 {
		c.Limits.MaxMessageBytes = 1 << 20
	}
	if c.Limits.MessagesPerHour == 0 {
		c.Limits.MessagesPerHour = 60
	}
	if c.Limits.MaxRecipients == 0 {
		c.Limits.MaxRecipients = 20
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if len(c.Listen) == 0 {
		bad("listen: at least one address is needed")
	}
	for _, l := range c.Listen {
		if _, err := netip.ParseAddrPort(l); err != nil {
			bad("listen %q: %v", l, err)
		}
	}
	u, err := url.Parse(c.Upstream)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		bad("upstream %q must be an http:// URL", c.Upstream)
	} else if h, _, err := net.SplitHostPort(u.Host); err != nil || !isLoopback(h) {
		bad("upstream %q must be on loopback", c.Upstream)
	}
	if ap, err := netip.ParseAddrPort(c.Control); err != nil || !ap.Addr().IsLoopback() {
		bad("control %q must be a loopback host:port", c.Control)
	}
	switch c.Identity.Mode {
	case ModeToken, ModeStaticIP:
	case ModeTrustedHeader:
		if len(c.Identity.TrustedProxies) == 0 {
			bad("identity: trusted_header needs at least one trusted proxy")
		}
	default:
		bad("identity.mode %q must be token, static_ip or trusted_header", c.Identity.Mode)
	}
	for _, p := range c.Identity.TrustedProxies {
		if _, err := ParsePrefix(p); err != nil {
			bad("identity.trusted_proxies: %v", err)
		}
	}
	if !headerNameRe.MatchString(c.Identity.Header) {
		bad("identity.header %q is not a header name", c.Identity.Header)
	}
	if _, err := netip.ParseAddrPort(c.Database.Address); err != nil {
		bad("database.address %q: %v", c.Database.Address, err)
	}
	if c.Database.Password == "" {
		bad("database.password is missing")
	}
	n := c.Numbering
	if n.CountryCode == "" || Digits(n.CountryCode) != n.CountryCode {
		bad("numbering.country_code %q must be digits", n.CountryCode)
	}
	if n.NationalLength < 0 || n.NationalLength > 15 {
		bad("numbering.national_length must be 0–15")
	}
	if c.Limits.MaxMessageBytes < 1024 || c.Limits.MaxMessageBytes > 100<<20 {
		bad("limits.max_message_bytes must be 1 KiB–100 MiB")
	}
	if c.Limits.MessagesPerHour < 1 || c.Limits.MessagesPerHour > 100000 {
		bad("limits.messages_per_hour must be 1–100000")
	}
	if c.Limits.MaxRecipients < 1 || c.Limits.MaxRecipients > 100 {
		bad("limits.max_recipients must be 1–100")
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		bad("log.level %q must be debug, info, warn or error", c.Log.Level)
	}
	return errors.Join(errs...)
}

func isLoopback(h string) bool {
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

// ParsePrefix reads an address or a prefix ("10.0.0.1" or "10.0.0.0/24").
func ParsePrefix(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return p, fmt.Errorf("%q is not an address or prefix", s)
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an address or prefix", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// Normalise turns a number as a phone wrote it into international digits
// without "+", like ims.NumberingPlan.Normalise.
func (n Numbering) Normalise(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	intl := strings.HasPrefix(s, "+")
	d := Digits(s)
	switch {
	case intl:
		return d
	case n.IntlPrefix != "" && strings.HasPrefix(d, n.IntlPrefix) && len(d) > len(n.IntlPrefix)+6:
		return d[len(n.IntlPrefix):]
	case n.NationalLength > 0 && len(d) == n.NationalLength:
		return n.CountryCode + d
	case n.TrunkPrefix != "" && n.TrunkPrefix != n.CountryCode && strings.HasPrefix(d, n.TrunkPrefix) &&
		len(d) == len(n.TrunkPrefix)+n.NationalLength:
		return n.CountryCode + d[len(n.TrunkPrefix):]
	}
	return d
}

// Digits keeps the digits of s.
func Digits(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}
