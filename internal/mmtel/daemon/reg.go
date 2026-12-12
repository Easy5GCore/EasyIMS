package daemon

import (
	"bufio"
	"bytes"
	"net/netip"
	"strconv"
	"strings"
)

// ParseEmbeddedRegister reads the UE's REGISTER that the S-CSCF puts in
// a third-party REGISTER's body (message/sip, iFC IncludeRegisterRequest,
// TS 24.229 §5.4.1.7): the first contact's address and the expiry
// (Expires header or the contact's expires parameter; 0 de-registers).
// ok is false when no contact address can be read.
func ParseEmbeddedRegister(body []byte) (addr netip.Addr, expires int, ok bool) {
	expires = -1
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 256*1024)
	first := true
	var contact string
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if first {
			first = false
			if !strings.HasPrefix(line, "REGISTER ") {
				return addr, 0, false
			}
			continue
		}
		if line == "" {
			break
		}
		name, val, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "contact", "m":
			if contact == "" {
				contact = strings.TrimSpace(val)
			}
		case "expires":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
				expires = n
			}
		}
	}
	return contactAddr(contact, expires)
}

// contactAddr reads the host address and expiry of a Contact value such
// as `<sip:001010000000001@10.45.0.2:5060;alias=…>;expires=600;+sip.instance=…`.
func contactAddr(contact string, expires int) (netip.Addr, int, bool) {
	var none netip.Addr
	if contact == "" || contact == "*" {
		return none, 0, false
	}
	uri, params := contact, ""
	if i := strings.IndexByte(contact, '<'); i >= 0 {
		if j := strings.IndexByte(contact[i:], '>'); j >= 0 {
			uri = contact[i+1 : i+j]
			params = contact[i+j+1:]
		}
	} else if i := strings.IndexByte(contact, ';'); i >= 0 {
		uri, params = contact[:i], contact[i:]
	}
	for _, p := range strings.Split(params, ";") {
		if k, v, f := strings.Cut(strings.TrimSpace(p), "="); f && strings.EqualFold(k, "expires") {
			if n, err := strconv.Atoi(v); err == nil {
				expires = n
			}
		}
	}
	if i := strings.IndexByte(uri, ':'); i >= 0 {
		uri = uri[i+1:]
	}
	if at := strings.LastIndexByte(uri, '@'); at >= 0 {
		uri = uri[at+1:]
	}
	if i := strings.IndexAny(uri, ";?>"); i >= 0 {
		uri = uri[:i]
	}
	host := uri
	if strings.HasPrefix(host, "[") {
		if j := strings.IndexByte(host, ']'); j > 0 {
			host = host[1:j]
		}
	} else if c := strings.LastIndexByte(host, ':'); c >= 0 && strings.Count(host, ":") == 1 {
		host = host[:c]
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return none, 0, false
	}
	if expires < 0 {
		expires = 3600
	}
	return a.Unmap(), expires, true
}
