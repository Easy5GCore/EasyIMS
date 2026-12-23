package easydns

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// Lookup asks one DNS server (address, port 53 over UDP) a question and
// returns the answers as text: addresses for A and AAAA, "priority weight
// port target" for SRV.
type Lookup func(ctx context.Context, server, name, qtype string) ([]string, error)

// DirectLookup is the Go resolver pointed at one server on UDP 53.
func DirectLookup(ctx context.Context, server, name, qtype string) ([]string, error) {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 3 * time.Second}
		return d.DialContext(ctx, "udp", net.JoinHostPort(server, "53"))
	}}
	return resolveWith(ctx, r, name, qtype)
}

// SystemLookup uses the host's resolver (the drop-in decides who answers);
// the server argument is ignored.
func SystemLookup(ctx context.Context, _, name, qtype string) ([]string, error) {
	return resolveWith(ctx, net.DefaultResolver, name, qtype)
}

// LocalLookup asks the local BIND on 127.0.0.1.
func LocalLookup(ctx context.Context, _, name, qtype string) ([]string, error) {
	return DirectLookup(ctx, "127.0.0.1", name, qtype)
}

func resolveWith(ctx context.Context, r *net.Resolver, name, qtype string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	name = strings.TrimSuffix(name, ".")
	switch qtype {
	case "SRV":
		parts := strings.SplitN(name, ".", 3)
		if len(parts) != 3 || !strings.HasPrefix(parts[0], "_") || !strings.HasPrefix(parts[1], "_") {
			return nil, fmt.Errorf("%s is not a service name", name)
		}
		_, srv, err := r.LookupSRV(ctx, strings.TrimPrefix(parts[0], "_"), strings.TrimPrefix(parts[1], "_"), parts[2])
		if err != nil {
			return nil, err
		}
		var out []string
		for _, s := range srv {
			out = append(out, fmt.Sprintf("%d %d %d %s", s.Priority, s.Weight, s.Port, s.Target))
		}
		return out, nil
	default:
		network := "ip"
		switch qtype {
		case "A":
			network = "ip4"
		case "AAAA":
			network = "ip6"
		}
		ips, err := r.LookupIP(ctx, network, name)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, ip := range ips {
			out = append(out, ip.String())
		}
		return out, nil
	}
}
