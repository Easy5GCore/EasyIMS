package corelink

import (
	"context"
	"encoding/json"
	"net/netip"
)

// The linked core serves NTP (chrony on its NTP service address); this
// host takes its time from it, preferred over its other sources, unless
// turned off on System > Time. The agent writes the link's own chrony
// source file, which the pair copies to the standby.

// coreNTPOffSetting turns the core's NTP off as this host's time source
// (app_settings, replicated: both nodes of a pair follow it).
const coreNTPOffSetting = "time.core_ntp_off"

// maxNTPServers caps the core's NTP addresses taken from its manifest.
const maxNTPServers = 4

// NTPServers keeps the valid, distinct IP addresses of a manifest's list,
// at most maxNTPServers; never nil.
func NTPServers(in []string) []string {
	out := []string{}
	for _, a := range in {
		ip, err := netip.ParseAddr(a)
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		v := ip.String()
		dup := false
		for _, o := range out {
			dup = dup || o == v
		}
		if !dup && len(out) < maxNTPServers {
			out = append(out, v)
		}
	}
	return out
}

// CoreNTPOff reports whether the core's NTP is turned off as this host's
// time source (default: on).
func (s *Service) CoreNTPOff(ctx context.Context) (bool, error) {
	raw, ok, err := s.setting(ctx, coreNTPOffSetting)
	if err != nil || !ok {
		return false, err
	}
	var off bool
	if json.Unmarshal([]byte(raw), &off) != nil {
		return false, nil
	}
	return off, nil
}

// SetCoreNTPOff turns the core's NTP off or back on and applies it now.
func (s *Service) SetCoreNTPOff(ctx context.Context, off bool) error {
	b, _ := json.Marshal(off)
	if err := s.put(ctx, coreNTPOffSetting, string(b)); err != nil {
		return err
	}
	return s.SyncTime(ctx)
}

// CoreTimeServers are the servers this host should take its time from:
// the core's, when linked and not turned off; empty otherwise.
func (s *Service) CoreTimeServers(ctx context.Context) ([]string, error) {
	l, err := s.Link(ctx)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return []string{}, nil
	}
	off, err := s.CoreNTPOff(ctx)
	if err != nil {
		return nil, err
	}
	if off {
		return []string{}, nil
	}
	return NTPServers(l.CoreNTP), nil
}

// SyncTime writes the core's servers as this host's preferred time sources
// (the agent leaves an unchanged file alone).
func (s *Service) SyncTime(ctx context.Context) error {
	if s.TimeFromCore == nil {
		return nil
	}
	servers, err := s.CoreTimeServers(ctx)
	if err != nil {
		return err
	}
	return s.TimeFromCore(ctx, servers)
}
