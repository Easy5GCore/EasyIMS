package diameter

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// VendorApp is one Vendor-Specific-Application-Id entry.
type VendorApp struct {
	VendorID  uint32
	AuthAppID uint32 // 0: none
	AcctAppID uint32 // 0: none
}

// Identity is what a node announces in its CER or CEA.
type Identity struct {
	OriginHost  string
	OriginRealm string
	// HostIPAddresses are announced as Host-IP-Address; empty: the local
	// address of the connection.
	HostIPAddresses  []netip.Addr
	VendorID         uint32
	ProductName      string
	FirmwareRevision uint32
	OriginStateID    uint32
	SupportedVendors []uint32
	AuthAppIDs       []uint32
	AcctAppIDs       []uint32
	VendorApps       []VendorApp
}

// PeerInfo is what the other side announced in its CER or CEA.
type PeerInfo struct {
	OriginHost       string
	OriginRealm      string
	HostIPAddresses  []netip.Addr
	VendorID         uint32
	ProductName      string
	OriginStateID    uint32
	SupportedVendors []uint32
	AuthAppIDs       []uint32
	AcctAppIDs       []uint32
	VendorApps       []VendorApp
}

// Supports reports whether the peer announced the application (as an
// Auth/Acct-Application-Id, inside a Vendor-Specific-Application-Id, or
// as the relay application).
func (p PeerInfo) Supports(app uint32) bool {
	for _, a := range append(append([]uint32{}, p.AuthAppIDs...), p.AcctAppIDs...) {
		if a == app || a == AppRelay {
			return true
		}
	}
	for _, v := range p.VendorApps {
		if v.AuthAppID == app || v.AcctAppID == app {
			return true
		}
	}
	return false
}

// ParsePeerInfo reads the identity and capabilities from a CER or CEA.
func ParsePeerInfo(m *Message) PeerInfo {
	var p PeerInfo
	for _, a := range m.AVPs {
		if a.VendorID != 0 {
			continue
		}
		switch a.Code {
		case CodeOriginHost:
			p.OriginHost = a.String()
		case CodeOriginRealm:
			p.OriginRealm = a.String()
		case CodeHostIPAddress:
			if ip, err := a.Address(); err == nil {
				p.HostIPAddresses = append(p.HostIPAddresses, ip)
			}
		case CodeVendorID:
			p.VendorID, _ = a.Unsigned32()
		case CodeProductName:
			p.ProductName = a.String()
		case CodeOriginStateID:
			p.OriginStateID, _ = a.Unsigned32()
		case CodeSupportedVendorID:
			if v, err := a.Unsigned32(); err == nil {
				p.SupportedVendors = append(p.SupportedVendors, v)
			}
		case CodeAuthApplicationID:
			if v, err := a.Unsigned32(); err == nil {
				p.AuthAppIDs = append(p.AuthAppIDs, v)
			}
		case CodeAcctApplicationID:
			if v, err := a.Unsigned32(); err == nil {
				p.AcctAppIDs = append(p.AcctAppIDs, v)
			}
		case CodeVendorSpecificApplicationID:
			kids, err := a.Grouped()
			if err != nil {
				continue
			}
			var va VendorApp
			for _, k := range kids {
				v, err := k.Unsigned32()
				if err != nil {
					continue
				}
				switch k.Code {
				case CodeVendorID:
					va.VendorID = v
				case CodeAuthApplicationID:
					va.AuthAppID = v
				case CodeAcctApplicationID:
					va.AcctAppID = v
				}
			}
			p.VendorApps = append(p.VendorApps, va)
		}
	}
	return p
}

// capabilityAVPs are the AVPs a CER and a CEA share, after Origin-Host
// and Origin-Realm.
func (id Identity) capabilityAVPs(local net.Addr) []AVP {
	var avps []AVP
	ips := id.HostIPAddresses
	if len(ips) == 0 {
		if ta, ok := local.(*net.TCPAddr); ok {
			if ip, ok := netip.AddrFromSlice(ta.IP); ok {
				ips = []netip.Addr{ip.Unmap()}
			}
		}
	}
	for _, ip := range ips {
		avps = append(avps, Address(CodeHostIPAddress, ip))
	}
	avps = append(avps, Unsigned32(CodeVendorID, id.VendorID))
	avps = append(avps, UTF8String(CodeProductName, id.ProductName).Optional())
	if id.OriginStateID != 0 {
		avps = append(avps, Unsigned32(CodeOriginStateID, id.OriginStateID))
	}
	for _, v := range id.SupportedVendors {
		avps = append(avps, Unsigned32(CodeSupportedVendorID, v))
	}
	for _, a := range id.AuthAppIDs {
		avps = append(avps, Unsigned32(CodeAuthApplicationID, a))
	}
	for _, a := range id.AcctAppIDs {
		avps = append(avps, Unsigned32(CodeAcctApplicationID, a))
	}
	for _, va := range id.VendorApps {
		kids := []AVP{Unsigned32(CodeVendorID, va.VendorID)}
		if va.AuthAppID != 0 {
			kids = append(kids, Unsigned32(CodeAuthApplicationID, va.AuthAppID))
		}
		if va.AcctAppID != 0 {
			kids = append(kids, Unsigned32(CodeAcctApplicationID, va.AcctAppID))
		}
		avps = append(avps, Group(CodeVendorSpecificApplicationID, kids...))
	}
	if id.FirmwareRevision != 0 {
		avps = append(avps, Unsigned32(CodeFirmwareRevision, id.FirmwareRevision).Optional())
	}
	return avps
}

// BuildCER builds a Capabilities-Exchange-Request for id; local is the
// connection's local address (for Host-IP-Address when id has none).
func BuildCER(id Identity, local net.Addr) *Message {
	m := NewRequest(CmdCapabilitiesExchange, AppBase, false,
		UTF8String(CodeOriginHost, id.OriginHost),
		UTF8String(CodeOriginRealm, id.OriginRealm))
	m.AVPs = append(m.AVPs, id.capabilityAVPs(local)...)
	return m
}

// BuildCEA answers a CER. A failed exchange (resultCode other than 2001)
// carries errMsg as Error-Message when given.
func BuildCEA(cer *Message, id Identity, local net.Addr, resultCode uint32, errMsg string) *Message {
	m := NewAnswer(cer, resultCode)
	m.AVPs = append(m.AVPs,
		UTF8String(CodeOriginHost, id.OriginHost),
		UTF8String(CodeOriginRealm, id.OriginRealm))
	m.AVPs = append(m.AVPs, id.capabilityAVPs(local)...)
	if resultCode != ResultSuccess && errMsg != "" {
		m.AVPs = append(m.AVPs, UTF8String(CodeErrorMessage, errMsg).Optional())
	}
	return m
}

// CapabilitiesError is a CEA with a result other than DIAMETER_SUCCESS.
type CapabilitiesError struct {
	ResultCode   uint32
	ErrorMessage string
	Peer         PeerInfo
}

func (e *CapabilitiesError) Error() string {
	s := fmt.Sprintf("diameter: capabilities exchange refused by %q: %s", e.Peer.OriginHost, ResultName(e.ResultCode))
	if e.ErrorMessage != "" {
		s += " (" + e.ErrorMessage + ")"
	}
	return s
}

// ExchangeCapabilities sends a CER on conn and reads the CEA, within the
// context's deadline. It returns the CEA and what the peer announced; a
// refusal comes back as a *CapabilitiesError (with the CEA still
// returned). It neither closes conn nor starts a watchdog, so it can be
// used on its own for a probe.
func ExchangeCapabilities(ctx context.Context, conn net.Conn, id Identity, maxSize int) (*Message, PeerInfo, error) {
	ids := NewIDs()
	cer := BuildCER(id, conn.LocalAddr())
	cer.HopByHop, cer.EndToEnd = ids.HopByHop(), ids.EndToEnd()
	stop := deadlineFromContext(ctx, conn)
	defer stop()
	if err := WriteMessage(conn, cer); err != nil {
		return nil, PeerInfo{}, ctxErr(ctx, err)
	}
	for {
		m, err := ReadMessage(conn, maxSize)
		if err != nil {
			return nil, PeerInfo{}, ctxErr(ctx, err)
		}
		if m.IsRequest() || m.Code != CmdCapabilitiesExchange || m.HopByHop != cer.HopByHop {
			// Nothing else may arrive before the CEA; skip strays.
			continue
		}
		info := ParsePeerInfo(m)
		rc, ok := m.ResultCode()
		if !ok {
			return m, info, errors.New("diameter: CEA without Result-Code")
		}
		if rc != ResultSuccess {
			e := &CapabilitiesError{ResultCode: rc, Peer: info}
			if em, ok := m.Find(CodeErrorMessage, 0); ok {
				e.ErrorMessage = em.String()
			}
			return m, info, e
		}
		return m, info, nil
	}
}

// AcceptFunc decides about a peer's CER: it returns ResultSuccess to open
// the connection, or a result code (and an optional Error-Message) to
// refuse it, for example ResultUnknownPeer.
type AcceptFunc func(remote PeerInfo, cer *Message) (resultCode uint32, errMsg string)

// AcceptCapabilities reads the first message on conn, which must be a
// CER, asks check, and answers with a CEA. On success it returns what the
// peer announced; on refusal the CEA has been sent and the error says why
// (the caller closes conn).
func AcceptCapabilities(ctx context.Context, conn net.Conn, id Identity, maxSize int, check AcceptFunc) (PeerInfo, error) {
	stop := deadlineFromContext(ctx, conn)
	defer stop()
	m, err := ReadMessage(conn, maxSize)
	if err != nil {
		return PeerInfo{}, ctxErr(ctx, err)
	}
	if !m.IsRequest() || m.Code != CmdCapabilitiesExchange {
		return PeerInfo{}, fmt.Errorf("diameter: expected a CER, got %s", m.Name())
	}
	info := ParsePeerInfo(m)
	rc, msg := ResultSuccess, ""
	switch {
	case info.OriginHost == "" || info.OriginRealm == "":
		rc, msg = ResultMissingAVP, "Origin-Host and Origin-Realm are required"
	case check != nil:
		rc, msg = check(info, m)
	}
	if err := WriteMessage(conn, BuildCEA(m, id, conn.LocalAddr(), rc, msg)); err != nil {
		return info, ctxErr(ctx, err)
	}
	if rc != ResultSuccess {
		return info, &CapabilitiesError{ResultCode: rc, ErrorMessage: msg, Peer: info}
	}
	return info, nil
}

// EqualIdentity compares two DiameterIdentity values (case-insensitive,
// as they are FQDNs).
func EqualIdentity(a, b string) bool { return strings.EqualFold(a, b) }

// deadlineFromContext applies the context deadline to conn and returns a
// function that clears it again.
func deadlineFromContext(ctx context.Context, conn net.Conn) func() {
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Unix(1, 0))
		case <-done:
		}
	}()
	return func() {
		close(done)
		<-exited
		_ = conn.SetDeadline(time.Time{})
	}
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %v", ctx.Err(), err)
	}
	return err
}
