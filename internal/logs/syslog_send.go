package logs

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Timeouts: nothing waits on a destination for long, and each destination
// is served by its own goroutine, so a dead one holds nothing else up.
const (
	dialTimeout  = 10 * time.Second
	writeTimeout = 20 * time.Second
	// streamChunk is the most bytes written in one go on a stream.
	streamChunk = 256 << 10
)

// SenderConfig is what a Sender needs to reach a destination.
type SenderConfig struct {
	Transport string
	Host      string
	Port      int
	// TLS applies to the "tls" transport.
	TLS *tls.Config
}

// HostAddr joins a host and a port (IPv6 literals get brackets).
func HostAddr(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}

// Sender delivers syslog messages to one destination over one transport,
// reconnecting as needed. It is used by one goroutine at a time.
type Sender struct {
	cfg  SenderConfig
	conn net.Conn
}

// NewSender returns a sender; it connects on the first Send.
func NewSender(cfg SenderConfig) *Sender { return &Sender{cfg: cfg} }

// Close drops the connection.
func (s *Sender) Close() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

func (s *Sender) dial(ctx context.Context) (net.Conn, error) {
	addr := HostAddr(s.cfg.Host, s.cfg.Port)
	d := net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	switch s.cfg.Transport {
	case TransportUDP:
		return d.DialContext(ctx, "udp", addr)
	case TransportTCP:
		return d.DialContext(ctx, "tcp", addr)
	case TransportTLS:
		td := tls.Dialer{NetDialer: &d, Config: s.cfg.TLS}
		return td.DialContext(ctx, "tcp", addr)
	}
	return nil, fmt.Errorf("unknown transport %q", s.cfg.Transport)
}

// stale reports whether a stream connection was closed by the peer since
// the last write: a closed socket is noticed here instead of by losing the
// next batch to it. A server never sends on a syslog stream, so any read
// result other than a timeout means the connection is no good.
func stale(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(time.Millisecond))
	var one [1]byte
	_, err := c.Read(one[:])
	_ = c.SetReadDeadline(time.Time{})
	var ne net.Error
	return !(errors.As(err, &ne) && ne.Timeout())
}

// Send writes the messages: one datagram each over UDP, octet-counted frames
// on a stream. On an error the connection is dropped and the next call
// starts a new one; some of the messages may already have arrived.
func (s *Sender) Send(ctx context.Context, msgs [][]byte) error {
	if len(msgs) == 0 {
		return nil
	}
	if s.conn != nil && s.cfg.Transport != TransportUDP && stale(s.conn) {
		s.Close()
	}
	if s.conn == nil {
		c, err := s.dial(ctx)
		if err != nil {
			return explainNet(err)
		}
		s.conn = c
	}
	deadline := time.Now().Add(writeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = s.conn.SetWriteDeadline(deadline)
	if err := s.write(msgs); err != nil {
		s.Close()
		return explainNet(err)
	}
	return nil
}

func (s *Sender) write(msgs [][]byte) error {
	if s.cfg.Transport == TransportUDP {
		for _, m := range msgs {
			if _, err := s.conn.Write(m); err != nil {
				return err
			}
		}
		return nil
	}
	var buf bytes.Buffer
	flush := func() error {
		if buf.Len() == 0 {
			return nil
		}
		_, err := s.conn.Write(buf.Bytes())
		buf.Reset()
		return err
	}
	for _, m := range msgs {
		Frame(&buf, m)
		if buf.Len() >= streamChunk {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// TLSMaterial is a destination's TLS settings with the PEM data loaded from
// the secret store.
type TLSMaterial struct {
	ServerName string
	Verify     bool
	CAPEM      string
	CertPEM    string
	KeyPEM     string
}

// TLSConfig builds the client configuration: TLS 1.2 or newer, the server's
// certificate verified against the CA bundle (or the system roots) and the
// server name, and an optional client certificate.
func TLSConfig(m TLSMaterial, host string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: m.ServerName}
	if cfg.ServerName == "" {
		cfg.ServerName = strings.Trim(host, "[]")
	}
	if !m.Verify {
		cfg.InsecureSkipVerify = true //nolint:gosec // the administrator turned verification off; the UI warns
	}
	if m.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(m.CAPEM)) {
			return nil, errors.New("the CA bundle holds no certificate")
		}
		cfg.RootCAs = pool
	}
	if m.CertPEM != "" || m.KeyPEM != "" {
		pair, err := tls.X509KeyPair([]byte(m.CertPEM), []byte(m.KeyPEM))
		if err != nil {
			return nil, fmt.Errorf("client certificate and key: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}

// explainNet turns a delivery error into a sentence an administrator can act on.
func explainNet(err error) error {
	if err == nil {
		return nil
	}
	var cv *tls.CertificateVerificationError
	switch {
	case errors.As(err, &cv):
		return fmt.Errorf("the server's certificate was not accepted (check the CA bundle and the server name): %w", err)
	case errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Errorf("timed out: %w", err)
	}
	return err
}
